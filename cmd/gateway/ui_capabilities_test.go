package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/RinoPaw/Reinor/internal/capability"
	"github.com/RinoPaw/Reinor/internal/dispatch"
	"github.com/RinoPaw/Reinor/internal/operation"
	"github.com/RinoPaw/Reinor/internal/ui"
	"github.com/RinoPaw/Reinor/internal/wire"
	"github.com/coder/websocket"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestUIProtocolRouting(t *testing.T) {
	h := newHub()
	reg := operation.New(false, h.operationAvailability)
	registerUI(nil, h, reg)
	ready := func(id string) capability.Status { return capability.Status{ID: id, Supported: true, Available: true} }
	for _, id := range []string{"ui.v1", "ui.v2", capability.UI} {
		a := &agent{id: id, os: "android", pool: dispatch.New(1), capabilities: []capability.Status{ready(id), ready("ui.capture"), ready("ui.visual.v1")}}
		h.register(a)
		want := id == capability.UI
		for _, name := range []string{"screen.capture", "ui.observe", "ui.batch"} {
			d := reg.Discover(operation.DiscoverArgs{Operation: name, DeviceID: id})[0]
			if (d.Provider == operation.Ready) != want || !want && (!strings.Contains(d.Reason, "UI_PROTOCOL_MISMATCH") || !strings.Contains(d.Reason, id)) {
				t.Fatal(d)
			}
		}
		if !want {
			res := h.interact(context.Background(), ui.Command{Op: "capture", Request: ui.Request{Device: id}})
			var p uiProblem
			if !res.IsError || json.Unmarshal([]byte(res.Content[0].(*mcp.TextContent).Text), &p) != nil || p.Code != "UI_PROTOCOL_MISMATCH" || p.Required != capability.UI || p.Hint == "" || len(p.Advertised) != 1 || p.Advertised[0] != id {
				t.Fatal(p)
			}
		}
	}
	if items := h.list(); len(items) != 3 {
		t.Fatal(items)
	} else {
		for _, item := range items {
			current := item["device_id"] == capability.UI
			if item["capabilities"].([]capability.Status)[1].Available != current || !current && !item["advertised_capabilities"].([]capability.Status)[1].Available {
				t.Fatal(item)
			}
		}
	}
	caps := []capability.Status{ready(capability.DesktopCapture)}
	if desktop, p := uiRoute(caps, true); !desktop || p != nil {
		t.Fatal(p)
	}
	if _, p := uiRoute(caps, false); p == nil || p.Code != "UI_UNSUPPORTED" {
		t.Fatal(p)
	}
	if _, p := uiRoute([]capability.Status{{ID: capability.UI, Supported: true, Reason: "SHELL_UID_REQUIRED"}}, true); p == nil || p.Code != "SHELL_UID_REQUIRED" {
		t.Fatal(p)
	}
}

func TestUIEvidenceOnSameConnection(t *testing.T) {
	h := newHub()
	inject := capability.Status{ID: "ui.inject", Supported: true, Available: true, Evidence: "estimate", Backend: "UiAutomation.injectInputEvent"}
	caps := []capability.Status{{ID: capability.UI, Supported: true, Available: true}, inject, {ID: "ui.observe", Supported: true, Available: true}}
	conn, ctx := testDeviceSocket(t, h, "phone", "android", caps)
	reg := operation.New(false, h.operationAvailability)
	registerUI(nil, h, reg)
	w, x := 1, 23
	flow := ui.Flow{Device: "phone", Package: "app", Window: &w, State: strings.Repeat("a", 64), Steps: []ui.Step{{Op: "tap", X: &x, Y: &x}}}
	for _, denied := range []bool{true, false} {
		response := make(chan *mcp.CallToolResult, 1)
		go func() {
			response <- h.interact(ctx, ui.Command{Op: "act", Request: ui.Request{Device: "phone"}, Plan: &flow})
		}()
		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		req, err := wire.Unmarshal(data)
		if err != nil || req.Type != "ui_request" {
			t.Fatal(req, err)
		}
		st := inject
		st.Evidence = "observed"
		st.VerifiedAt = "2026-01-01T00:00:02Z"
		out := `{"completed":1,"status":"completed"}`
		if denied {
			st.Available = false
			st.Reason = "INJECTION_DENIED"
			st.VerifiedAt = "2026-01-01T00:00:01Z"
			out = `{"completed":0,"status":"unknown","error":"INJECTION_DENIED"}`
		}
		payload, _ := capability.Encode([]capability.Status{st})
		reply, _ := wire.Marshal(wire.Envelope{TaskID: req.TaskID, Type: "result", Stdout: []byte(out), Capabilities: payload})
		if err := conn.Write(ctx, websocket.MessageBinary, reply); err != nil {
			t.Fatal(err)
		}
		if (<-response).IsError != denied {
			t.Fatal("unexpected action result")
		}
		saved := h.list()[0]["capabilities"].([]capability.Status)
		if saved[1] != st || !saved[2].Available {
			t.Fatal(saved)
		}
		d := reg.Discover(operation.DiscoverArgs{Operation: "ui.batch", DeviceID: "phone"})[0]
		details, _ := json.Marshal(d.Details)
		if d.Provider != operation.Ready || strings.Contains(string(details), "INJECTION_DENIED") != denied {
			t.Fatal(d)
		}
	}
}
