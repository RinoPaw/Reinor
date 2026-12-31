package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"time"

	"github.com/RinoPaw/Reinor/internal/capability"
	"github.com/RinoPaw/Reinor/internal/dispatch"
	"github.com/RinoPaw/Reinor/internal/events"
	"github.com/RinoPaw/Reinor/internal/execution"
	"github.com/RinoPaw/Reinor/internal/operation"
	"github.com/RinoPaw/Reinor/internal/task"
	"github.com/RinoPaw/Reinor/internal/wire"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type submitTaskArgs struct {
	execArgs
	WaitMS         int    `json:"wait_ms,omitempty" jsonschema:"Wait up to 0-5000 ms for completion (default 0). A wait timeout returns current state without cancelling the task."`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty" jsonschema:"Execution deadline in seconds (1-3600; default 300)"`
	IdempotencyKey string `json:"idempotency_key,omitempty" jsonschema:"Client-generated unique random key (16-128 bytes), reused only for retries of the same request"`
}
type taskIDArgs struct {
	TaskID string `json:"task_id"`
}
type inspectTaskArgs struct {
	TaskID string `json:"task_id"`
	WaitMS int    `json:"wait_ms,omitempty" jsonschema:"Wait up to 0-5000 ms for completion (default 0). A wait timeout returns current state without cancelling the task."`
}

type taskOutputArgs struct {
	TaskID string `json:"task_id"`
	Stream string `json:"stream" jsonschema:"stdout or stderr"`
	Offset int    `json:"offset,omitempty" jsonschema:"Byte offset in the retained stream"`
	Limit  int    `json:"limit,omitempty" jsonschema:"Maximum bytes per page (1-65536; default 32768)"`
}

type taskOutputPage struct {
	DataBase64     string      `json:"data_base64"`
	NextOffset     int         `json:"next_offset"`
	RetainedBytes  int         `json:"retained_bytes"`
	EOF            bool        `json:"eof"`
	MayBeTruncated bool        `json:"may_be_truncated"`
	Status         task.Status `json:"status"`
}

func readTaskOutput(r task.Record, args taskOutputArgs) (taskOutputPage, error) {
	var data string
	switch args.Stream {
	case "stdout":
		data = r.Stdout
	case "stderr":
		data = r.Stderr
	default:
		return taskOutputPage{}, errors.New("stream must be stdout or stderr")
	}
	if args.Limit == 0 {
		args.Limit = 32768
	}
	if args.Offset < 0 || args.Offset > len(data) || args.Limit < 1 || args.Limit > 65536 {
		return taskOutputPage{}, errors.New("invalid output offset or limit")
	}
	end := min(args.Offset+args.Limit, len(data))
	return taskOutputPage{
		DataBase64:    base64.StdEncoding.EncodeToString([]byte(data[args.Offset:end])),
		NextOffset:    end,
		RetainedBytes: len(data),
		EOF:           end == len(data) && !r.Status.Active(),
		// Persisted results may predate the current output limit.
		MayBeTruncated: len(data) == 65536 || len(data) >= wire.MaxTaskOutput,
		Status:         r.Status,
	}, nil
}

type listTaskArgs struct {
	DeviceID string `json:"device_id,omitempty"`
	Limit    int    `json:"limit,omitempty" jsonschema:"Number of recent tasks (1-100; default 20)"`
}

// A deterministic identifier makes concurrent/restarted retries converge on the
// same durable record. The request fingerprint is keyed by the client key so
// the command itself is not persisted.
func taskRetryIdentity(device, command string, seconds int, key string) (string, string, error) {
	if key == "" {
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			return "", "", err
		}
		return hex.EncodeToString(id[:]), "", nil
	}
	if len(key) < 16 || len(key) > 128 {
		return "", "", errors.New("idempotency_key must be 16-128 bytes")
	}
	id := sha256.Sum256([]byte("reinor-task-v1\x00" + device + "\x00" + key))
	payload, err := json.Marshal([]any{device, command, seconds})
	if err != nil {
		return "", "", err
	}
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write(payload)
	return hex.EncodeToString(id[:16]), hex.EncodeToString(mac.Sum(nil)), nil
}

func matchingTask(s *task.Store, id, fingerprint string) (task.Record, bool, error) {
	r, ok := s.Get(id)
	if !ok {
		return task.Record{}, false, nil
	}
	if fingerprint == "" || !hmac.Equal([]byte(r.RequestFingerprint), []byte(fingerprint)) {
		return task.Record{}, true, errors.New("idempotency key already used for a different request")
	}
	return r, true, nil
}

func submitTask(h *hub, s *task.Store, args submitTaskArgs) (task.Record, error) {
	cmd, err := decodeExecuteCommand(args.execArgs)
	if err != nil {
		return task.Record{}, err
	}
	if !validDeviceID.MatchString(args.DeviceID) {
		return task.Record{}, errors.New("invalid device_id")
	}
	seconds := args.TimeoutSeconds
	if seconds == 0 {
		seconds = int(execution.TaskDefault / time.Second)
	}
	if seconds < 1 || seconds > int(execution.TaskMax/time.Second) {
		return task.Record{}, errors.New("timeout_seconds must be 1-3600")
	}
	id, fingerprint, err := taskRetryIdentity(args.DeviceID, cmd, seconds, args.IdempotencyKey)
	if err != nil {
		return task.Record{}, err
	}
	if fingerprint != "" {
		if r, found, err := matchingTask(s, id, fingerprint); found {
			return r, err
		}
	}
	h.mu.Lock()
	a := h.agents[args.DeviceID]
	supported := false
	if a != nil {
		c, ok := capability.Find(a.capabilities, capability.AsyncTask)
		supported = ok && c.Supported && c.Available && !a.revoked && (a.temporaryID == "" || time.Now().Before(a.temporaryExpiresAt))
	}
	h.mu.Unlock()
	if a == nil {
		return task.Record{}, &operationError{"DEVICE_OFFLINE", "device offline"}
	}
	if !supported {
		return task.Record{}, &operationError{"PROVIDER_UNAVAILABLE", "device does not support asynchronous tasks or its session ended"}
	}
	r := task.Record{ID: id, DeviceID: args.DeviceID, TimeoutSeconds: seconds, RequestFingerprint: fingerprint}
	if err = s.Begin(r); err != nil {
		// Another simultaneous submission may have persisted the same task.
		if fingerprint != "" {
			if existing, found, retryErr := matchingTask(s, id, fingerprint); found {
				return existing, retryErr
			}
		}
		return task.Record{}, err
	}
	r, _ = s.Get(r.ID)
	go runTask(h, s, a, r, cmd)
	return r, nil
}
func runTask(h *hub, s *task.Store, a *agent, r task.Record, cmd string) {
	update := func(status task.Status, exit *int32, out, stderr, message string) {
		if err := s.Update(r.ID, status, exit, out, stderr, message); err != nil {
			log.Printf("persist task %s: %v", r.ID, err)
			return
		}
		h.emitTaskTerminal(r, status, exit)
	}
	dispatched := false
	onDispatch := func() error {
		if err := s.Update(r.ID, task.Dispatched, nil, "", "", ""); err != nil {
			return err
		}
		dispatched = true
		return nil
	}
	request := wire.Envelope{Type: "execute_task", Command: cmd, TaskID: r.ID}
	if h.canLookup(a) {
		request.Feature = "receipt-v1"
		request.TransferID = receiptKey(r)
	}
	reply, err := h.dispatchTarget(context.Background(), r.DeviceID, request, time.Duration(r.TimeoutSeconds)*time.Second, a, s.CancelSignal(r.ID), onDispatch, func(v wire.Envelope) {
		if err := s.UpdateProgress(r.ID, string(v.Stdout), string(v.Stderr)); err != nil {
			log.Printf("persist task progress %s: %v", r.ID, err)
		}
	})
	if errors.Is(err, dispatch.ErrCancelled) {
		update(task.Cancelled, nil, "", "", err.Error())
		return
	}
	if err != nil {
		if !dispatched || errors.Is(err, dispatch.ErrDisconnected) {
			update(task.Failed, nil, "", "", err.Error())
			return
		}
		update(task.Unknown, nil, "", "", err.Error())
		return
	}
	if reply.Error == "connection lost; execution status unknown" {
		update(task.Unknown, nil, "", "", reply.Error)
		return
	}
	if reply.Type != "result" {
		update(task.Unknown, nil, "", "", "unexpected task response")
		return
	}
	status := finalStatus(reply)
	update(status, &reply.ExitCode, string(reply.Stdout), string(reply.Stderr), reply.Error)
}

// emitTaskTerminal publishes task.completed or task.failed for a terminal
// task. Unknown outcomes are not published: the outcome is genuinely
// unknown, not a failure.
func (h *hub) emitTaskTerminal(r task.Record, status task.Status, exitCode *int32) {
	data := map[string]any{"task_id": r.ID, "device_id": r.DeviceID, "status": string(status)}
	var name string
	switch status {
	case task.Succeeded:
		name = events.TaskCompleted
		if exitCode != nil {
			data["exit_code"] = *exitCode
		}
	case task.Failed, task.Cancelled, task.TimedOut:
		name = events.TaskFailed
	default:
		return
	}
	if ev, ok := newEvent(name, data); ok {
		h.publish(ev)
	}
}

func finalStatus(reply wire.Envelope) task.Status {
	status := task.Succeeded
	if reply.Error == "task cancelled" {
		status = task.Cancelled
	} else if reply.Error == "execution deadline exceeded" {
		status = task.TimedOut
	} else if reply.Error != "" || reply.ExitCode != 0 {
		status = task.Failed
	}
	return status
}
func receiptKey(r task.Record) string { return r.ID + "-" + r.CreatedAt.UTC().Format(time.RFC3339Nano) }
func (h *hub) canLookup(a *agent) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if a == nil || a.temporaryID != "" || a.revoked {
		return false
	}
	v, _ := capability.Find(a.capabilities, capability.Receipt)
	return v.Available
}
func (h *hub) reconcile(ctx context.Context, s *task.Store, r task.Record) task.Record {
	if r.Status != task.Unknown || time.Since(r.UpdatedAt) > 15*time.Minute {
		return r
	}
	h.mu.Lock()
	a := h.agents[r.DeviceID]
	h.mu.Unlock()
	if !h.canLookup(a) {
		return r
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	q := wire.Envelope{Type: "task_lookup", Command: r.ID, TransferID: receiptKey(r)}
	v, err := h.dispatchTarget(ctx, r.DeviceID, q, 3*time.Second, a, nil, nil, nil)
	if err == nil && v.Type == "result" && v.Feature == "receipt-v1" && v.TransferID == q.TransferID {
		if err = s.Reconcile(r, finalStatus(v), v.ExitCode, string(v.Stdout), string(v.Stderr), v.Error); err != nil {
			log.Printf("receipt rejected for task %s: %v", r.ID, err)
		} else {
			h.emitTaskTerminal(r, finalStatus(v), &v.ExitCode)
		}
		if updated, ok := s.Get(r.ID); ok {
			return updated
		}
	}
	return r
}

// Never tie the worker lifetime to an observer or to its response deadline.
func taskSnapshot(ctx context.Context, s *task.Store, r task.Record, waitMS int) task.Record {
	if waitMS > 0 && r.Status.Active() {
		request, stop := dispatchContext(ctx)
		defer stop()
		wait, cancel := context.WithTimeout(request, time.Duration(waitMS)*time.Millisecond)
		defer cancel()
		if current, ok := s.WaitFinal(wait, r.ID); ok {
			r = current
		}
	}
	// Initial responses and retries have the same preview limit as inspect.
	// Retained bytes are available separately via task.output.
	r.Stdout = r.Stdout[:min(len(r.Stdout), 65536)]
	r.Stderr = r.Stderr[:min(len(r.Stderr), 65536)]
	return r
}

func registerTaskTools(m *mcp.Server, h *hub, s *task.Store, reg *operation.Registry) {
	operation.Register(reg, m, operation.Spec{Name: "task.output", Output: operation.JSON[taskOutputPage]("output_page").WithError("TASK_NOT_FOUND", "Check task.list."), Effect: operation.Read, Version: "1"}, &mcp.Tool{Name: "get_task_output", Description: "Read bounded pages of retained task output as Base64; offsets refer to bytes of retained text."}, func(_ context.Context, _ *mcp.CallToolRequest, args taskOutputArgs) (*mcp.CallToolResult, any, error) {
		r, ok := s.Get(args.TaskID)
		if !ok {
			return result(map[string]string{"code": "TASK_NOT_FOUND", "error": "task not found"}, true), nil, nil
		}
		page, err := readTaskOutput(r, args)
		if err != nil {
			return operationFailure(err), nil, nil
		}
		return result(page, false), nil, nil
	})
	operation.Register(reg, m, operation.Spec{Name: "task.cancel", Output: taskResponse(), Execution: operation.Policy{Recovery: "task.inspect"}, Effect: operation.Action, Version: "1"}, &mcp.Tool{Name: "cancel_task", Description: "Request cancellation of an active task. Returns current state; cancellation is confirmed only by task.inspect. Independently spawned descendants may survive."}, func(_ context.Context, _ *mcp.CallToolRequest, args taskIDArgs) (*mcp.CallToolResult, any, error) {
		r, err := s.RequestCancel(args.TaskID)
		if err != nil {
			return operationFailure(err), nil, nil
		}
		return taskResult(r), nil, nil
	})
	operation.Register(reg, m, operation.Spec{Name: "task.submit", Output: taskResponse(), Execution: operation.Policy{WorkMS: execution.TaskDefault.Milliseconds(), MaxWorkMS: execution.TaskMax.Milliseconds(), QueueMS: dispatch.QueueWait.Milliseconds(), Dedup: "idempotency_key", Recovery: "task.inspect"}, Effect: operation.Action, Version: "2", Requires: []string{"online", capability.AsyncTask}}, &mcp.Tool{Name: "submit_task", Description: "Start a command and return a persistent task ID. Optional wait_ms waits briefly for completion without cancelling the task. Limit 65536 UTF-8 bytes after decoding. Does not retry after disconnect. Runs with the Agent account's privileges."}, func(ctx context.Context, _ *mcp.CallToolRequest, args submitTaskArgs) (*mcp.CallToolResult, any, error) {
		if args.WaitMS < 0 || args.WaitMS > 5000 {
			return operationFailure(&operationError{"INVALID_ARGUMENTS", "wait_ms must be 0-5000"}), nil, nil
		}
		r, err := submitTask(h, s, args)
		if err != nil {
			return operationFailure(err), nil, nil
		}
		return taskResult(taskSnapshot(ctx, s, r, args.WaitMS)), nil, nil
	})
	operation.Register(reg, m, operation.Spec{Name: "task.inspect", Output: taskResponse().WithError("TASK_NOT_FOUND", "Check task.list."), Execution: operation.Policy{Recovery: "task.inspect"}, Effect: operation.Read, Version: "1"}, &mcp.Tool{Name: "task_inspect", Description: "Get status and bounded stdout/stderr by task ID. Optional wait_ms waits briefly for completion, then returns the latest snapshot."}, func(ctx context.Context, _ *mcp.CallToolRequest, args inspectTaskArgs) (*mcp.CallToolResult, any, error) {
		if args.WaitMS < 0 || args.WaitMS > 5000 {
			return operationFailure(&operationError{"INVALID_ARGUMENTS", "wait_ms must be 0-5000"}), nil, nil
		}
		r, ok := s.Get(args.TaskID)
		if !ok {
			return result(map[string]string{"code": "TASK_NOT_FOUND", "error": "task not found"}, true), nil, nil
		}
		r = h.reconcile(ctx, s, r)
		return taskResult(taskSnapshot(ctx, s, r, args.WaitMS)), nil, nil
	})
	operation.Register(reg, m, operation.Spec{Name: "task.list", Output: operation.JSON[[]task.Record]("tasks"), Effect: operation.Read, Version: "1"}, &mcp.Tool{Name: "list_tasks", Description: "List recent task metadata, optionally filtered by device."}, func(_ context.Context, _ *mcp.CallToolRequest, args listTaskArgs) (*mcp.CallToolResult, any, error) {
		if args.Limit == 0 {
			args.Limit = 20
		}
		if args.Limit < 1 || args.Limit > 100 {
			return result(map[string]string{"error": "limit must be 1-100"}, true), nil, nil
		}
		return result(s.List(args.DeviceID, args.Limit), false), nil, nil
	})
}

func taskResult(r task.Record) *mcp.CallToolResult {
	state := operation.Unknown
	switch r.Status {
	case task.Pending, task.Dispatched:
		state = operation.Accepted
	case task.Running:
		state = operation.Running
	case task.Succeeded:
		state = operation.Succeeded
	case task.Failed, task.TimedOut:
		state = operation.Failed
	case task.Cancelled:
		state = operation.Cancelled
	}
	return operation.Report(result(r, false), state, string(r.Status), r.ID)
}
