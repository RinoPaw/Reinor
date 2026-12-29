package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/RinoPaw/Reinor/internal/browser"
	"github.com/RinoPaw/Reinor/internal/capability"
	"github.com/RinoPaw/Reinor/internal/operation"
	"github.com/RinoPaw/Reinor/internal/task"
	"github.com/RinoPaw/Reinor/internal/ui"
	"github.com/RinoPaw/Reinor/internal/wire"
	"github.com/coder/websocket"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestLeafProjection(t *testing.T) {
	h := newHub()
	r := operation.New(false, h.operationAvailability)
	registerUI(nil, h, r)
	registerInteraction(nil, h, r)
	registerExecuteTool(nil, h, r)
	registerUpgrade(nil, h, r)
	if err := r.EnableJournal(nil, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	for _, removed := range []string{"browser.control", "window.manage", "ui.act", "desktop.capture", "command.execute"} {
		if len(r.Discover(operation.DiscoverArgs{Operation: removed})) != 0 {
			t.Fatal("retired operation registered", removed)
		}
	}
	for _, tc := range []struct{ op, want, absent string }{
		{"window.scroll", "x y state pid window_id delta request_id", "op crop"},
		{"window.capture", "pid crop", "state request_id op"},
		{"browser.fill", "value tab state request_id", "url op"},
		{"browser.tabs", "device_id", "url state tab request_id op"},
		{"browser.click", "selector tab role request_id", "value url op"},
		{"ui.click", "window_id package ref state wait_region request_id", "steps op key value"},
		{"ui.input", "window_id value state request_id", "wait_region op x"},
		{"ui.batch", "steps state request_id", "op"},
	} {
		d := r.Discover(operation.DiscoverArgs{Operation: tc.op})[0]
		if d.Output == "" || d.Execution == nil || d.Execution.DispatchMS <= 0 {
			t.Fatal(d)
		}
		for _, k := range strings.Fields(tc.want) {
			if d.InputSchema.Properties[k] == nil {
				t.Fatal(tc.op, "missing", k)
			}
		}
		for _, k := range strings.Fields(tc.absent) {
			if d.InputSchema.Properties[k] != nil {
				t.Fatal(tc.op, "unexpected", k)
			}
		}
	}
	ready := func(id string) capability.Status { return capability.Status{ID: id, Supported: true, Available: true} }
	a := &agent{capabilities: []capability.Status{ready(capability.UI), ready(ui.WindowFeature), ready(browser.Feature), ready(capability.DesktopCapture)}, capObserved: time.Now()}
	before := r.Providers("fixture")
	h.agents["fixture"] = a
	after := r.Providers("fixture")
	if before["ui.observe"] != operation.Unverified || after["ui.observe"] != operation.Ready || after["ui.swipe"] != operation.Unsupported || after["browser.fill"] != operation.Ready {
		t.Fatal(before, after)
	}
	h.stats["fixture"] = &connectionStats{seen: time.Now().Add(-time.Minute)}
	if r.Providers("fixture")["process.execute"] != operation.Unverified {
		t.Fatal("stale heartbeat marked ready")
	}
	h.stats["fixture"].seen = time.Now()
	d := r.Discover(operation.DiscoverArgs{DeviceID: "fixture", Operation: "screen.capture"})[0]
	a.capabilities[3].Available = false
	a.capabilities[3].Reason = capability.DesktopLocked
	locked := r.Discover(operation.DiscoverArgs{DeviceID: "fixture", Operation: "screen.capture"})[0]
	if d.Revision != locked.Revision || locked.Provider != operation.Unavailable || !strings.Contains(locked.Reason, capability.DesktopLocked) {
		t.Fatal(locked)
	}
	a.capObserved = time.Now().Add(-2 * providerLifetime)
	if got := r.Providers("fixture"); got["screen.capture"] != operation.Unverified || got["browser.open"] != operation.Unverified || got["process.execute"] != operation.Ready {
		t.Fatal(got)
	}
}

func TestDomainEvidence(t *testing.T) {
	for _, tc := range []struct {
		result *mcp.CallToolResult
		state  operation.State
		reason string
	}{
		{taskResult(task.Record{Status: task.Pending}), operation.Accepted, "pending"},
		{taskResult(task.Record{Status: task.Cancelled}), operation.Cancelled, "cancelled"},
		{taskResult(task.Record{Status: task.Running, CancelRequested: true}), operation.Running, "running"},
		{taskResult(task.Record{Status: task.Unknown}), operation.Unknown, "unknown"},
		{transferResult(v2Record{Status: "staged"}), operation.Running, "staged"},
		{transferResult(v2Record{Status: "completed"}), operation.Succeeded, "completed"},
		{transferResult(v2Record{Status: "unknown"}), operation.Unknown, "unknown"},
		{updateResult("apply", map[string]string{"queued": "apply"}), operation.Accepted, "queued"},
		{updateResult("apply", json.RawMessage(`{"phase":"rolled_back"}`)), operation.Failed, "rolled_back"},
		{updateResult("rollback", json.RawMessage(`{"phase":"rolled_back"}`)), operation.Succeeded, "rolled_back"},
		{interactionReceipt(result(nil, false), map[string]any{"status": "download_started"}), operation.Accepted, "download_started"},
		{interactionReceipt(result(nil, false), map[string]any{"action_accepted": true, "matched": false}), operation.Unknown, "accepted_unconfirmed"},
		{interactionReceipt(result(nil, true), map[string]any{"error": "STALE_STATE"}), operation.Rejected, "precondition"},
	} {
		rec, ok := tc.result.StructuredContent.(operation.Receipt)
		if !ok || rec.State != tc.state || rec.Evidence != tc.reason {
			t.Fatalf("expected %s %s, got %+v", tc.state, tc.reason, rec)
		}
		if rec.Evidence == "download_started" && rec.Recovery != "browser.downloads" {
			t.Fatal(rec)
		}
	}
}

// Exercise the public MCP input and result envelopes against a disposable
// Agent socket. Each leaf must select exactly its own wire operation.
func TestCapabilityTransport(t *testing.T) {
	h := newHub()
	var caps []capability.Status
	for _, id := range []string{capability.UI, ui.WindowFeature, capability.DesktopCapture, browser.Feature} {
		caps = append(caps, capability.Status{ID: id, Supported: true, Available: true})
	}
	conn, ctx := testDeviceSocket(t, h, "fixture", "windows", caps)
	m := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	reg := operation.New(true, h.operationAvailability)
	if err := reg.EnableJournal(m, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	registerUI(m, h, reg)
	registerInteraction(m, h, reg)
	reg.Install(m)
	st, ct := mcp.NewInMemoryTransports()
	ss, err := m.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	type object = map[string]any
	state := strings.Repeat("a", 64)
	click := object{"device_id": "fixture", "state": state, "window_id": 2, "package": "fixture", "x": 20, "y": 20, "request_id": "fixture-request-0001"}
	for _, tc := range []struct {
		name, wireType, op, stdout, want string
		args                             object
	}{
		{"ui.click", "ui_request", "tap", `{"status":"accepted_unconfirmed","error":"WAIT_TIMEOUT","completed":0}`, "unknown", click},
		{"ui.batch", "ui_request", "tap", `{"status":"stopped","completed":1,"error":"STALE_STATE"}`, "failed", object{"device_id": "fixture", "state": state, "window_id": 2, "package": "fixture", "steps": []object{{"op": "tap", "text": "first", "wait_text": "next"}, {"op": "tap", "text": "next"}}}},
		{"window.scroll", "managed", "scroll", `{"window_id":2,"package":"fixture","state":"after","action_accepted":true,"matched":true}`, "succeeded", object{"device_id": "fixture", "state": state, "pid": 45, "window_id": 2, "x": 20, "y": 20, "delta": 1}},
		{"browser.click", "managed", "click", `{"status":"download_started","tab":"tab-1","state":"after","elements":[]}`, "accepted", object{"device_id": "fixture", "tab": "tab-1", "request_id": "click-001", "state": state, "text": "download"}},
		{"screen.capture", "capture_screen", "", "", "succeeded", object{"device_id": "fixture"}},
	} {
		d := reg.Discover(operation.DiscoverArgs{Operation: tc.name})[0]
		done := make(chan *mcp.CallToolResult, 1)
		go func() {
			res, e := cs.CallTool(ctx, &mcp.CallToolParams{Name: "invoke", Arguments: object{"operation": tc.name, "revision": d.Revision, "arguments": tc.args}})
			if e != nil {
				t.Error(e)
			}
			done <- res
		}()
		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatal(tc.name, err)
		}
		q, err := wire.Unmarshal(data)
		if err != nil || q.Type != tc.wireType {
			t.Fatal(tc.name, q, err)
		}
		resp := wire.Envelope{Type: "result", TaskID: q.TaskID, Stdout: []byte(tc.stdout)}
		switch q.Type {
		case "capture_screen":
			resp.Type = "capture_result"
			resp.MIMEType = "image/jpeg"
			resp.Data = []byte{255, 216, 255, 217}
			resp.Width, resp.Height, resp.PhysicalWidth, resp.PhysicalHeight = 80, 60, 800, 600
		case "ui_request":
			var c ui.Command
			if json.Unmarshal(q.Data, &c) != nil || c.Plan == nil || len(c.Plan.Steps) == 0 || c.Plan.Steps[0].Op != tc.op || c.Plan.State != state {
				t.Fatal(tc.name, string(q.Data))
			}
		default:
			var v object
			if json.Unmarshal(q.Data, &v) != nil || v["op"] != tc.op {
				t.Fatal(tc.name, string(q.Data))
			}
		}
		b, err := wire.Marshal(resp)
		if err != nil {
			t.Fatal(err)
		}
		if err = conn.Write(ctx, websocket.MessageBinary, b); err != nil {
			t.Fatal(err)
		}
		res := <-done
		if res == nil {
			t.Fatal(tc.name)
		}
		content, ok := res.StructuredContent.(object)
		receipt, has := content["execution"].(object)
		if !ok || !has || receipt["state"] != tc.want || receipt["operation"] != tc.name {
			t.Fatal(tc.name, res)
		}
		if code := map[string]string{"ui.click": "WAIT_TIMEOUT", "ui.batch": "STALE_STATE"}[tc.name]; code != "" && receipt["error_code"] != code {
			t.Fatal(tc.name, receipt)
		}
		if tc.name == "screen.capture" && len(res.Content) != 2 {
			t.Fatal("lost JPEG")
		}
		if tc.name == "ui.click" {
			duplicate, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "ui_click", Arguments: click})
			if err != nil || duplicate.StructuredContent.(object)["duplicate"] != true {
				t.Fatal(duplicate, err)
			}
		}
	}
}
