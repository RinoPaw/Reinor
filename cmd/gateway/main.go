package main

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/RinoPaw/Reinor/internal/capability"
	"github.com/RinoPaw/Reinor/internal/dispatch"
	"github.com/RinoPaw/Reinor/internal/events"
	"github.com/RinoPaw/Reinor/internal/execution"
	"github.com/RinoPaw/Reinor/internal/fileops"
	"github.com/RinoPaw/Reinor/internal/oauthlocal"
	"github.com/RinoPaw/Reinor/internal/operation"
	"github.com/RinoPaw/Reinor/internal/task"
	"github.com/RinoPaw/Reinor/internal/ui"
	"github.com/RinoPaw/Reinor/internal/wire"
	"github.com/coder/websocket"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var validDeviceID = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,64}$`)

func loadSecret(env string) string {
	path := os.Getenv(env)
	if path == "" {
		log.Fatalf("%s required", env)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		log.Fatalf("read %s: %v", env, err)
	}
	token := strings.TrimSpace(string(data))
	if len(token) < 32 {
		log.Fatalf("%s requires at least 32 characters", env)
	}
	return token
}
func bearer(r *http.Request, token string) bool {
	got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	return len(got) == len(token) && subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
}

type agent struct {
	id, os             string
	conn               *websocket.Conn
	writeMu            sync.Mutex
	pool               *dispatch.Pool
	done               chan struct{}
	connected          time.Time
	temporaryID        string
	temporaryExpiresAt time.Time
	revoked            bool // protected by hub.mu

	// Guarded by hub.mu; snapshot availability is from last observation.
	capabilities    []capability.Status
	capObserved     time.Time
	fileTransfer    bool
	heartbeatFailed bool
	closeReason     string // read loop only, consumed by deferred remove
}

func (a *agent) send(ctx context.Context, frame wire.Envelope) error {
	b, err := wire.Marshal(frame)
	if err != nil {
		return err
	}
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	return a.conn.Write(ctx, websocket.MessageBinary, b)
}
func (a *agent) cancelCommand(id string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return a.send(ctx, wire.Envelope{Type: "cancel_task", TaskID: id})
}

type pending struct {
	agent    *agent
	ch       chan wire.Envelope
	progress chan wire.Envelope
}
type hub struct {
	inventory *inventory
	mu        sync.Mutex
	agents    map[string]*agent
	pending   map[string]pending
	known     map[string]string
	stats     map[string]*connectionStats
	// onEvent receives gateway-observed facts for MCP Events delivery.
	// It must never block on the network or call back into the hub.
	onEvent func(events.Event)
	// unhealthyNotified debounces service.unhealthy per device.
	unhealthyNotified map[string]time.Time
}

func newHub() *hub {
	return &hub{stats: make(map[string]*connectionStats), agents: make(map[string]*agent), pending: make(map[string]pending), known: make(map[string]string), unhealthyNotified: make(map[string]time.Time)}
}

// publish emits one event to the MCP Events dispatcher, if wired.
func (h *hub) publish(ev events.Event) {
	if h.onEvent != nil {
		h.onEvent(ev)
	}
}

func newEvent(name string, data map[string]any) (events.Event, bool) {
	ev, err := events.NewEvent(name, data)
	if err != nil {
		log.Printf("events: cannot build %s: %v", name, err)
		return events.Event{}, false
	}
	return ev, true
}
func (h *hub) register(a *agent) {
	h.mu.Lock()
	old := h.agents[a.id]
	if h.stats == nil {
		h.stats = make(map[string]*connectionStats)
	}
	s := h.stats[a.id]
	if s == nil {
		s = &connectionStats{}
		h.stats[a.id] = s
	} else if s.registered {
		s.reconnects++
	}
	s.registered = true
	if old != nil {
		s.disconnected = time.Now().UTC()
		s.cause = "session_replaced"
	}
	prevSeen := s.seen
	s.rtt = 0
	s.seen = time.Now().UTC()
	h.agents[a.id] = a
	h.known[a.id] = a.os
	if a.temporaryID == "" {
		h.remember(a.id, a.os)
		e := event{Device: a.id, Kind: "online"}
		if old != nil {
			e.Kind, e.Reason = "session_replaced", s.cause
		} else if !s.disconnected.IsZero() && !s.seen.Before(s.disconnected) {
			// A gateway restart after a successful reconnect is not another outage.
			if prevSeen.Before(s.disconnected) || prevSeen.Equal(s.disconnected) {
				ms := s.seen.Sub(s.disconnected).Milliseconds()
				e.Kind, e.Reason, e.DowntimeMS = "reconnected", s.cause, &ms
			}
		}
		h.recordEvent(e)
		h.persist()
	}
	h.mu.Unlock()
	if old != nil {
		_ = old.conn.Close(websocket.StatusPolicyViolation, "device reconnected")
	}
	log.Printf("agent online id=%s os=%s", a.id, a.os)
	if ev, ok := newEvent(events.DeviceOnline, map[string]any{"device_id": a.id, "os": a.os}); ok {
		h.publish(ev)
	}
}
func (h *hub) remove(a *agent) {
	close(a.done)
	h.mu.Lock()
	removed := false
	reason := ""
	if h.agents[a.id] == a {
		removed = true
		delete(h.agents, a.id)
		reason = a.closeReason
		if reason == "" {
			reason = "transport_closed"
		}
		if s := h.stats[a.id]; s != nil {
			s.disconnected = time.Now().UTC()
			s.cause = reason
			if a.heartbeatFailed {
				s.cause = "heartbeat_failed"
				reason = s.cause
			}
		}
		if a.temporaryID == "" {
			h.recordEvent(event{Device: a.id, Kind: "offline", Reason: reason})
		}
	}
	if a.temporaryID != "" && h.agents[a.id] == nil {
		delete(h.known, a.id)
	}
	h.persist()
	for id, p := range h.pending {
		if p.agent == a {
			select {
			case p.ch <- wire.Envelope{Type: "result", TaskID: id, Error: "connection lost; execution status unknown"}:
			default:
			}
		}
	}
	h.mu.Unlock()
	log.Printf("agent disconnected id=%s", a.id)
	if removed {
		if ev, ok := newEvent(events.DeviceOffline, map[string]any{"device_id": a.id, "reason": reason}); ok {
			h.publish(ev)
		}
	}
}

// dropTemporary stops an approved guest session without affecting long-lived devices.
func (h *hub) dropTemporary(requestID string) {
	h.mu.Lock()
	var victims []*agent
	for id, a := range h.agents {
		if a.temporaryID == requestID {
			a.revoked = true
			delete(h.agents, id)
			victims = append(victims, a)
		}
	}
	h.mu.Unlock()
	for _, a := range victims {
		_ = a.conn.CloseNow() // drop transport immediately; Close handshake can wait 5 seconds
	}
}

func (h *hub) list() []map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	arr := make([]map[string]any, 0, len(h.known))
	for id, osName := range h.known {
		item := map[string]any{"device_id": id, "os": osName, "online": false}
		if a := h.agents[id]; a != nil {
			item["online"] = true
			item["command_slots"] = a.pool.Slots()
			item["connected_at"] = a.connected.UTC().Format(time.RFC3339)
			if a.temporaryID != "" {
				item["temporary_request_id"] = a.temporaryID
				item["expires_at"] = a.temporaryExpiresAt.UTC().Format(time.RFC3339)
			}
			putCapabilities(item, a.capabilities)
			item["capabilities_observed_at"] = a.capObserved.UTC().Format(time.RFC3339Nano)
			item["file_transfer"] = a.fileTransfer
		}
		for k, v := range h.healthLocked(id) {
			if _, exists := item[k]; !exists {
				item[k] = v
			}
		}
		arr = append(arr, item)
	}
	sortDevices(arr)
	return arr
}
func (h *hub) completed(a *agent, v wire.Envelope) {
	h.mu.Lock()
	if s := h.stats[a.id]; s != nil && h.agents[a.id] == a {
		s.seen = time.Now().UTC()
	}
	p, ok := h.pending[v.TaskID]
	h.mu.Unlock()
	if ok && p.agent == a {
		if v.Type == "task_progress" {
			if p.progress != nil {
				select {
				case p.progress <- v:
				default:
				}
			}
			return
		}
		select {
		case p.ch <- v:
		default:
		}
	}
}

type operationError struct {
	Code    string
	Message string
}

func (e *operationError) Error() string { return e.Message }

func (h *hub) deviceCapabilities(ctx context.Context, deviceID string) ([]capability.Status, time.Time, error) {
	h.mu.Lock()
	target := h.agents[deviceID]
	h.mu.Unlock()
	reply, err := h.dispatch(ctx, deviceID, wire.Envelope{Type: "get_capabilities"}, 5*time.Second)
	if err != nil {
		return nil, time.Time{}, err
	}
	if reply.Error != "" {
		return nil, time.Time{}, errors.New(reply.Error)
	}
	if reply.Type != "capabilities_result" {
		return nil, time.Time{}, fmt.Errorf("unexpected capabilities response: %q", reply.Type)
	}
	statuses, err := capability.Decode(reply.Capabilities)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("invalid Agent capabilities: %w", err)
	}
	observed := time.Now().UTC()
	h.mu.Lock()
	if target == nil || h.agents[deviceID] != target {
		h.mu.Unlock()
		return nil, time.Time{}, errors.New("device reconnected during capability probe")
	}
	statuses = ui.MergeMeasurements(statuses, target.capabilities)
	target.capabilities = statuses
	target.capObserved = observed
	h.mu.Unlock()
	return statuses, observed, nil
}

func (h *hub) execute(ctx context.Context, deviceID, cmd string, timeout time.Duration) (wire.Envelope, error) {
	if err := wire.ValidateCommand(cmd); err != nil {
		return wire.Envelope{}, err
	}
	return h.dispatch(ctx, deviceID, wire.Envelope{Type: "execute", Command: cmd}, timeout)
}

func (h *hub) capture(ctx context.Context, deviceID string, maxWidth, quality uint32, timeout time.Duration, expected *agent) (wire.Envelope, error) {
	if maxWidth != 0 && (maxWidth < 320 || maxWidth > 3840) {
		return wire.Envelope{}, errors.New("max_width must be between 320 and 3840")
	}
	if quality != 0 && (quality < 35 || quality > 90) {
		return wire.Envelope{}, errors.New("quality must be between 35 and 90")
	}
	return h.dispatchTarget(ctx, deviceID, wire.Envelope{Type: "capture_screen", Width: maxWidth, Quality: quality}, timeout, expected, nil, nil, nil)
}

func (h *hub) dispatch(ctx context.Context, deviceID string, request wire.Envelope, timeout time.Duration) (wire.Envelope, error) {
	return h.dispatchTarget(ctx, deviceID, request, timeout, nil, nil, nil, nil)
}
func (h *hub) dispatchTarget(ctx context.Context, deviceID string, request wire.Envelope, timeout time.Duration, expected *agent, cancelTask <-chan struct{}, onDispatch func() error, onProgress func(wire.Envelope)) (out wire.Envelope, dispatchErr error) {
	if !validDeviceID.MatchString(deviceID) {
		return wire.Envelope{}, errors.New("invalid device_id")
	}
	file := strings.HasPrefix(request.Type, "file_")
	maxTimeout := execution.Dispatch
	if request.Type == "execute_task" {
		maxTimeout = execution.TaskMax
	} else if request.Type == fileops.Fetch {
		maxTimeout = fileops.FetchTimeout + execution.ReplyGrace
	} else if file {
		maxTimeout = execution.File
	}
	if timeout <= 0 || timeout > maxTimeout {
		timeout = execution.Dispatch
	}
	h.mu.Lock()
	a := h.agents[deviceID]
	var capStatus capability.Status
	var hasCap bool
	required := ""
	switch request.Type {
	case fileops.Batch:
		required = capability.FileBatch
	case fileops.Fetch:
		required = capability.FileFetch
	}
	if a != nil {
		if required != "" {
			capStatus, hasCap = capability.Find(a.capabilities, required)
		} else if request.Type == "capture_screen" {
			capStatus, hasCap = capability.Find(a.capabilities, capability.DesktopCapture)
		}
	}
	h.mu.Unlock()
	if a == nil {
		return wire.Envelope{}, &operationError{"DEVICE_OFFLINE", "device offline"}
	}
	if expected != nil && a != expected {
		return wire.Envelope{}, errors.New("device connection changed before dispatch")
	}
	h.mu.Lock()
	disallowed := a.revoked || (a.temporaryID != "" && !time.Now().Before(a.temporaryExpiresAt))
	h.mu.Unlock()
	if disallowed {
		return wire.Envelope{}, errors.New("temporary session ended")
	}
	if request.Type == "capture_screen" && (!hasCap || !capStatus.Supported) {
		code := capability.Unsupported
		if hasCap && capStatus.Reason != "" {
			code = capStatus.Reason
		}
		return wire.Envelope{}, &operationError{Code: code, Message: "desktop capture unavailable on device"}
	}
	if required != "" {
		if a.temporaryID != "" {
			return wire.Envelope{}, errors.New("permanent device required")
		}
		if !hasCap || !capStatus.Supported || !capStatus.Available {
			return wire.Envelope{}, &operationError{"PROVIDER_UNAVAILABLE", fmt.Sprintf("%s unavailable; update the Agent", required)}
		}
	} else if file && !a.fileTransfer {
		return wire.Envelope{}, &operationError{"PROVIDER_UNAVAILABLE", "agent has no file-v1 capability; update the agent first"}
	}
	id := request.TaskID
	if id == "" {
		var err error
		id, err = newRequestID()
		if err != nil {
			return wire.Envelope{}, err
		}
	}
	ctx, stop := dispatchContext(ctx)
	defer stop()
	release, err := a.pool.Wait(ctx, request.Type, cancelTask, a.done)
	if err != nil {
		return wire.Envelope{}, err
	}
	response := make(chan wire.Envelope, 1)
	var progress chan wire.Envelope
	if onProgress != nil {
		progress = make(chan wire.Envelope, 1)
	}
	// Do not move queued work to a replacement connection, or dispatch on
	// a session that expired or was revoked while we were waiting.
	h.mu.Lock()
	if h.agents[deviceID] != a || a.revoked || (a.temporaryID != "" && !time.Now().Before(a.temporaryExpiresAt)) {
		h.mu.Unlock()
		release()
		return wire.Envelope{}, dispatch.ErrDisconnected
	}
	if _, exists := h.pending[id]; exists {
		h.mu.Unlock()
		release()
		return wire.Envelope{}, errors.New("duplicate pending task ID")
	}
	h.pending[id] = pending{agent: a, ch: response, progress: progress}
	h.mu.Unlock()
	cleanup := func() {
		h.mu.Lock()
		delete(h.pending, id)
		h.mu.Unlock()
		release()
	}
	detached := false
	defer func() {
		if !detached {
			cleanup()
		}
	}()
	if onDispatch != nil {
		if err := onDispatch(); err != nil {
			return wire.Envelope{}, err
		}
	}
	select {
	case <-ctx.Done():
		return wire.Envelope{}, ctx.Err()
	case <-cancelTask:
		return wire.Envelope{}, dispatch.ErrCancelled
	case <-a.done:
		return wire.Envelope{}, dispatch.ErrDisconnected
	default:
	}
	request.TaskID = id
	wait := timeout
	if !file {
		request.TimeoutMS = uint32(timeout.Milliseconds())
		wait += execution.ReplyGrace // allow the Agent to report its own deadline
	}
	// Cancelling a WebSocket write would close the shared connection. Once
	// committed to sending, use an independent deadline and cancel by ID.
	writeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	if request.Type == "execute" || request.Type == "execute_task" {
		defer func() { h.commandResult(deviceID, dispatchErr == nil && out.Error == "" && out.ExitCode == 0) }()
	}
	operation.Dispatched(ctx)
	err = a.send(writeCtx, request)
	cancel()
	if err != nil {
		return wire.Envelope{}, fmt.Errorf("dispatch failed; status unknown: %w", err)
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	cancelSent := false
	abandon := func() {
		// Keep the slot until the Agent confirms completion or disconnects.
		// The number of drainers is bounded by the negotiated slot count.
		detached = true
		go func() {
			defer cleanup()
			if !cancelSent && (request.Type == "execute" || request.Type == "execute_task" || request.Type == "ui_request" || request.Type == "managed" || required != "") {
				if err := a.cancelCommand(id); err != nil {
					log.Printf("cancel delivery failed device=%s task=%s: %v", deviceID, id, err)
				}
			}
			select {
			case <-response:
			case <-a.done:
			}
		}()
	}
	for {
		select {
		case r := <-response:
			if progress != nil {
				select {
				case v := <-progress:
					onProgress(v)
				default:
				}
			}
			return r, nil
		case v := <-progress:
			onProgress(v)
		case <-cancelTask:
			cancelTask = nil
			cancelSent = true
			if err := a.cancelCommand(id); err != nil {
				abandon()
				return wire.Envelope{}, fmt.Errorf("cancel delivery failed; execution status unknown: %w", err)
			}
		case <-timer.C:
			abandon()
			if file {
				return wire.Envelope{}, errors.New("file operation timed out; status unknown")
			}
			return wire.Envelope{}, errors.New("execution timed out; status unknown")
		case <-ctx.Done():
			abandon()
			return wire.Envelope{}, fmt.Errorf("request canceled; execution status unknown: %w", ctx.Err())
		}
	}
}
func (h *hub) serveAgent(w http.ResponseWriter, r *http.Request, token string, joins *joinStore) {
	if r.Header.Get("Authorization") == "Bearer join-request" {
		h.serveJoin(w, r, joins)
		return
	}
	legacy := bearer(r, token)
	incoming := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	ticketMode := strings.HasPrefix(incoming, "join_secret_")
	if !legacy && !ticketMode {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		log.Printf("ws accept: %v", err)
		return
	}
	c.SetReadLimit(wire.MaxFrame)
	ctx := r.Context()
	helloCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	typ, data, err := c.Read(helloCtx)
	cancel()
	if err != nil || typ != websocket.MessageBinary {
		_ = c.Close(websocket.StatusPolicyViolation, "hello required")
		return
	}
	hello, err := wire.Unmarshal(data)
	if err != nil || hello.Type != "hello" || !validDeviceID.MatchString(hello.DeviceID) {
		_ = c.Close(websocket.StatusPolicyViolation, "invalid hello")
		return
	}
	if hello.CommandSlots == 0 || hello.CommandSlots > dispatch.MaxSlots {
		_ = c.Close(websocket.StatusPolicyViolation, "invalid command slots; upgrade Reinor Agent")
		return
	}
	// Capability validation must precede consuming a one-use temporary ticket.

	statuses, err := capability.Decode(hello.Capabilities)
	if err != nil {
		_ = c.Close(websocket.StatusPolicyViolation, "invalid capability announcement")
		return
	}
	var authorization joinRecord
	if !legacy {
		if joins == nil {
			_ = c.Close(websocket.StatusPolicyViolation, "device not approved")
			return
		}
		authorization, err = joins.claim(hello.DeviceID, incoming)
		if err != nil {
			_ = c.Close(websocket.StatusPolicyViolation, "device not approved")
			return
		}
	}
	now := time.Now()
	a := &agent{pool: dispatch.New(int(hello.CommandSlots)), done: make(chan struct{}), id: hello.DeviceID, os: hello.OS, conn: c, connected: now, capabilities: statuses, capObserved: now, fileTransfer: hello.Feature == "file-v1"}
	if authorization.Mode == "temporary" {
		a.temporaryID = authorization.ID
		a.temporaryExpiresAt = authorization.ExpiresAt
	}
	h.register(a)
	if _, managed := capability.Find(statuses, "update.signed.v1"); managed {
		ack, stop := context.WithTimeout(ctx, 3*time.Second)
		_ = a.send(ack, wire.Envelope{Type: "registered"})
		stop()
	}
	defer func() { h.remove(a); _ = c.CloseNow() }()
	if a.temporaryID != "" {
		timer := time.AfterFunc(time.Until(a.temporaryExpiresAt), func() { h.dropTemporary(a.temporaryID) })
		defer timer.Stop()
	}
	go func() {
		tick := time.NewTicker(20 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				pctx, stop := context.WithTimeout(ctx, 10*time.Second)
				start := time.Now()
				err := c.Ping(pctx)
				h.heartbeat(a, time.Since(start), err)
				stop()
				if err != nil {
					_ = c.CloseNow()
					return
				}
			}
		}
	}()
	for {
		typ, data, err = c.Read(ctx)
		if err != nil {
			// Record only fixed classes. A close frame's free text is client data.
			switch websocket.CloseStatus(err) {
			case websocket.StatusNormalClosure:
				a.closeReason = "peer_closed"
			case websocket.StatusGoingAway:
				a.closeReason = "peer_going_away"
			case websocket.StatusServiceRestart:
				a.closeReason = "peer_restart"
			}
			return
		}
		if typ != websocket.MessageBinary {
			continue
		}
		frame, err := wire.Unmarshal(data)
		if err != nil {
			a.closeReason = "invalid_frame"
			return
		}
		if frame.Type == "result" || frame.Type == "capture_result" || frame.Type == "capabilities_result" || frame.Type == "file_result" || frame.Type == "task_progress" {
			h.completed(a, frame)
		}
	}
}

type noArgs struct{}
type execArgs struct {
	DeviceID string `json:"device_id" jsonschema:"Device ID from device.list"`
	Command  string `json:"command" jsonschema:"Native shell command, at most 65536 UTF-8 bytes after optional standard Base64 decoding"`
	Base64   bool   `json:"base64,omitempty" jsonschema:"Decode the command as standard RFC 4648 Base64 UTF-8 before execution; defaults to false, does not change privileges"`
}

// decodeExecuteCommand operates before dispatch, so both input forms share
// the same decoded command limit and Agent execution semantics.
func decodeExecuteCommand(args execArgs) (string, error) {
	command := args.Command
	if args.Base64 {
		if len(command) == 0 || len(command) > base64.StdEncoding.EncodedLen(wire.MaxCommandBytes) {
			return "", errors.New("invalid Base64 command length")
		}
		decoded, err := base64.StdEncoding.Strict().DecodeString(command)
		if err != nil {
			return "", errors.New("invalid Base64 command")
		}
		command = string(decoded)
	}
	if err := wire.ValidateCommand(command); err != nil {
		return "", err
	}
	return command, nil
}

type deviceArgs struct {
	DeviceID string `json:"device_id" jsonschema:"Device ID from device.list"`
}

func operationFailure(err error) *mcp.CallToolResult {
	fields := map[string]string{"error": err.Error()}
	var problem *operationError
	if errors.As(err, &problem) {
		fields["code"] = problem.Code
	}
	return result(fields, true)
}

func result(content any, isError bool) *mcp.CallToolResult {
	b, _ := json.Marshal(content)
	return &mcp.CallToolResult{IsError: isError, Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}
}
func registerExecuteTool(m *mcp.Server, h *hub, reg *operation.Registry) {
	operation.Register(reg, m, operation.Spec{Name: "process.execute", Output: commandResponse(), Execution: dispatchPolicy(execution.Dispatch, operation.GatewayKey, "execution.inspect"), Effect: operation.Action, Version: "2", Requires: []string{"online"}}, &mcp.Tool{Name: "process_execute", Description: "Run a native OS shell command (PowerShell on Windows, /bin/sh on Linux) on an online device. May change files or system state. Limit 65536 UTF-8 bytes after optional standard Base64 decoding. Use file.write_batch for file contents."}, func(ctx context.Context, req *mcp.CallToolRequest, args execArgs) (*mcp.CallToolResult, any, error) {
		command, err := decodeExecuteCommand(args)
		if err != nil {
			return operationFailure(err), nil, nil
		}
		r, err := h.execute(ctx, args.DeviceID, command, execution.Dispatch)
		if err != nil {
			return operationFailure(err), nil, nil
		}
		res := result(commandResult{r.TaskID, args.DeviceID, r.ExitCode, string(r.Stdout), string(r.Stderr), r.Error}, r.Error != "")
		if r.Error == "execution deadline exceeded" {
			operation.Report(res, operation.Failed, "deadline_exceeded", "")
		} else if r.Error == "" && r.ExitCode != 0 {
			operation.Report(res, operation.Failed, "nonzero_exit", "")
		}
		return res, nil, nil
	})
}

// An MCP-only installation can leave file transfers disabled. Neither
// listener uses request headers to select the primary issuer.
func primaryOrigin(public, mcp string) (string, error) {
	if mcp == "" {
		mcp = public
	}
	if err := oauthlocal.ValidateOrigin(mcp); err != nil {
		return "", err
	}
	return mcp, nil
}

func main() {
	public := os.Getenv("REINOR_PUBLIC_ORIGIN")
	origin, err := primaryOrigin(public, os.Getenv("REINOR_MCP_ORIGIN"))
	if err != nil {
		log.Fatalf("configure REINOR_PUBLIC_ORIGIN or REINOR_MCP_ORIGIN: %v", err)
	}
	agentToken := loadSecret("REINOR_AGENT_TOKEN_FILE")
	controlToken := loadSecret("REINOR_CONTROL_TOKEN_FILE")
	h := newHub()
	m := mcp.NewServer(&mcp.Implementation{Name: "reinor", Version: "0.1.0"}, &mcp.ServerOptions{
		Capabilities: &mcp.ServerCapabilities{
			Logging: &mcp.LoggingCapabilities{},
		},
	})
	mode := os.Getenv("REINOR_MCP_MODE")
	if mode == "" {
		mode = "dual"
	}
	if mode != "dual" && mode != "dynamic" {
		log.Fatal("invalid REINOR_MCP_MODE")
	}
	reg := operation.New(mode == "dual", h.operationAvailability)
	registerDeviceTools(m, h, reg)
	registerExecuteTool(m, h, reg)
	registerUI(m, h, reg)
	registerHealth(m, h, reg)
	registerUpgrade(m, h, reg)
	registerInteraction(m, h, reg)
	joinDB := os.Getenv("REINOR_JOIN_DB")
	if joinDB == "" {
		log.Fatal("REINOR_JOIN_DB required: specify the existing registry path or a new private registry for a fresh install")
	}
	if err := reg.EnableJournal(m, joinDB+".executions"); err != nil {
		log.Fatalf("open execution journal: %v", err)
	}
	eventsStore, err := events.Open(joinDB + ".events")
	if err != nil {
		log.Fatalf("open events store: %v", err)
	}
	eventsDispatcher := events.NewDispatcher(eventsStore)
	eventsDispatcher.DeviceKnown = func(id string) bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		_, ok := h.known[id]
		return ok
	}
	h.onEvent = func(ev events.Event) { eventsDispatcher.Publish(context.Background(), ev) }
	registerEventMethods(m, eventsDispatcher)
	registerEventOperations(m, reg, eventsDispatcher)
	handler := newMCPHandler(m)
	joins, err := newJoinStore(joinDB)
	if err != nil {
		log.Fatalf("open join registry: %v", err)
	}
	login, err := oauthlocal.NewPrimary(controlToken, filepath.Join(filepath.Dir(joinDB), "oauth-clients.json"), origin)
	if err != nil {
		log.Fatalf("open local OAuth: %v", err)
	}
	if e := h.loadInventory(joinDB+".devices", joins); e != nil {
		log.Fatal(e)
	}
	go h.checkpoint()
	registerInventory(m, h, reg)
	registerRollout(m, h, reg)
	issuers := oauthlocal.Authorities{origin: login}
	eventsDispatcher.Authorized = issuers.Active
	registerJoinTools(m, joins, h, reg)
	registerFileTools(m, h, reg)
	tasks, err := task.Open(joinDB + ".tasks")
	if err != nil {
		log.Fatalf("open task store: %v", err)
	}
	registerTaskTools(m, h, tasks, reg)
	mux := http.NewServeMux()
	if err := installV2(m, h, mux, public, joinDB+".transfers", reg); err != nil {
		log.Fatalf("initialize file v2: %v", err)
	}
	// Only /mcp is exposed externally. It accepts OAuth access tokens and
	// preserves the existing owner bearer token for legacy local integrations.
	reg.Install(m)
	login.InstallRoutes(mux)
	for _, path := range []string{"GET /devices", "GET /devices.json"} {
		mux.Handle(path, login.Protect(http.HandlerFunc(h.dashboard)))
	}
	mux.Handle("/mcp", login.Protect(handler))
	joinRoutes(mux, joins)
	mux.HandleFunc("/agent/ws", func(w http.ResponseWriter, r *http.Request) { h.serveAgent(w, r, agentToken, joins) })
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			http.Error(w, "method not allowed", 405)
			return
		}
		_, _ = w.Write([]byte("ok\n"))
	})
	listen := os.Getenv("REINOR_LISTEN_ADDR")
	if listen == "" {
		listen = "127.0.0.1:18889"
	}
	server := &http.Server{Addr: listen, Handler: mux, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 90 * time.Second}
	entries, err := parseAlternateEntries(os.Getenv("REINOR_MCP_ALT_ENTRIES"), listen, origin)
	if err != nil {
		log.Fatalf("invalid alternate MCP entries: %v", err)
	}
	alternates, err := alternateMCPServers(entries, controlToken, filepath.Dir(joinDB), m, mux, public != "", issuers)
	if err != nil {
		log.Fatalf("initialize alternate MCP entries: %v", err)
	}
	servers := append([]*http.Server{server}, alternates...)
	tunnel, err := parseTunnelEntry(os.Getenv("REINOR_OPENAI_TUNNEL"), listen, entries, origin)
	if err != nil {
		log.Printf("OpenAI tunnel disabled: %v", err)
	}
	if tunnel != nil {
		tunnelServer, err := tunnelMCPServer(*tunnel, controlToken, filepath.Dir(joinDB), m, mux, public != "", issuers)
		if err != nil {
			log.Printf("OpenAI tunnel unavailable: %v", err)
		} else {
			servers = append(servers, tunnelServer)
			log.Printf("reinor gateway listening %s; alternate MCP listeners=%d; openai tunnel listener=%s", listen, len(alternates), tunnel.Listen)
		}
	} else {
		log.Printf("reinor gateway listening %s; alternate MCP listeners=%d", listen, len(alternates))
	}
	go h.gatewayReady(listen)
	log.Fatal(serveMCPListeners(servers))
}

func registerDeviceTools(m *mcp.Server, h *hub, reg *operation.Registry) {
	operation.Register(reg, m, operation.Spec{Name: "device.list", Output: deviceResponse("inventory"), Effect: operation.Read, Version: "4"}, &mcp.Tool{Name: "list_devices", Description: "List known online and offline devices, display names, last seen and 24h command success."}, func(ctx context.Context, req *mcp.CallToolRequest, args noArgs) (*mcp.CallToolResult, any, error) {
		return result(h.list(), false), nil, nil
	})
	operation.Register(reg, m, operation.Spec{Name: "device.capabilities", Output: deviceResponse("providers"), Execution: dispatchPolicy(5*time.Second, "", ""), Effect: operation.Read, Version: "2", Requires: []string{"online"}}, &mcp.Tool{Name: "get_device_capabilities", Description: "Probe device capabilities now; support and availability are separate and can change after login."}, func(ctx context.Context, req *mcp.CallToolRequest, args deviceArgs) (*mcp.CallToolResult, any, error) {
		caps, observed, err := h.deviceCapabilities(ctx, args.DeviceID)
		if err != nil {
			return operationFailure(err), nil, nil
		}
		out := map[string]any{"device_id": args.DeviceID, "observed_at": observed.Format(time.RFC3339Nano)}
		putCapabilities(out, caps)
		out["providers"] = reg.Providers(args.DeviceID)
		return result(out, false), nil, nil
	})
}
