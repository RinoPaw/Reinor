package main

import (
	"context"
	"encoding/json"
	"github.com/RinoPaw/Reinor/internal/capability"
	"github.com/RinoPaw/Reinor/internal/operation"
	"github.com/RinoPaw/Reinor/internal/ui"
	"github.com/RinoPaw/Reinor/internal/wire"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"strings"
	"time"
)

func registerUI(m *mcp.Server, h *hub, reg *operation.Registry) {
	registerFeedback(m, h, reg)
	for name, description := range map[string]string{
		"screen.capture": "Capture owner-authorized screen as JPEG on Android or desktop. Optional max_width (320..3840) and quality (35..90).",
		"ui.observe":     "Inspect visible foreground nodes, physical bounds, package, window_id and state on feedback-capable devices. Optional screenshot=true or expected package. May disclose personal content.",
		"ui.tap":         "Tap a unique clickable text/resource_id or physical x,y. Never retry blindly.",
		"ui.input":       "Replace text in a unique editable field matched by text/resource_id with value. No passwords.",
		"ui.swipe":       "Swipe from physical x,y to to_x,to_y with optional duration_ms (50..2000).",
		"ui.key":         "Press key BACK, HOME or ENTER.",
		"ui.wait":        "Wait on device for wait_text and/or wait_id in expected package, wait_ms up to 10000.",
	} {
		op := strings.Split(name, ".")[1]
		req := capability.UI
		if op == "capture" {
			req = "screen.capture"
		} else if op != "observe" && op != "wait" {
			description += " Requires package and window_id from ui.observe. Optional wait_text/wait_id and wait_ms wait locally after the action."
		}
		operation.Register(reg, m, operation.Spec{Name: name, Effect: operation.Action, Version: "1", Requires: []string{"online", "permanent", req}}, &mcp.Tool{Name: strings.ReplaceAll(name, ".", "_"), Description: description}, func(ctx context.Context, _ *mcp.CallToolRequest, args ui.Request) (*mcp.CallToolResult, any, error) {
			return h.interact(ctx, ui.Command{Request: args, Op: op}), nil, nil
		})
	}
}
func (h *hub) interact(ctx context.Context, c ui.Command) *mcp.CallToolResult {
	fail := func(msg string) *mcp.CallToolResult { return result(map[string]string{"error": msg}, true) }
	if err := c.Validate(); err != nil {
		return fail(err.Error())
	}
	h.mu.Lock()
	a := h.agents[c.Device]
	if a == nil || a.revoked || a.temporaryID != "" {
		h.mu.Unlock()
		return fail("online permanent device required")
	}
	status, _ := capability.Find(a.capabilities, capability.UI)
	desktop, _ := capability.Find(a.capabilities, capability.DesktopCapture)
	h.mu.Unlock()
	data, err := json.Marshal(c)
	if err != nil || len(data) > 32768 {
		return fail("UI request too large")
	}
	f := wire.Envelope{Type: "ui_request", Data: data}
	if !status.Available {
		if c.Op != "capture" || !desktop.Available || c.Package != "" {
			return fail("UI unavailable on device: " + status.Reason)
		}
		f = wire.Envelope{Type: "capture_screen", Width: uint32(c.MaxWidth), Quality: uint32(c.Quality)}
	}
	r, err := h.dispatchTarget(ctx, c.Device, f, 20*time.Second, a, nil, nil, nil)
	if err != nil {
		return fail(err.Error())
	}
	if r.Error != "" {
		return fail(r.Error)
	}
	var meta map[string]any
	if f.Type == "capture_screen" {
		meta = map[string]any{"width": r.Width, "height": r.Height, "origin_x": r.OriginX, "origin_y": r.OriginY, "physical_width": r.PhysicalWidth, "physical_height": r.PhysicalHeight}
	} else if r.Type != "result" || json.Unmarshal(r.Stdout, &meta) != nil || meta == nil {
		return fail("invalid UI response")
	}
	meta["device_id"] = c.Device
	if meta["error"] != nil {
		return result(meta, true)
	}
	if len(r.Data) > 0 && (c.Op == "capture" || c.Screenshot) {
		if r.MIMEType != "image/jpeg" || len(r.Data) < 2 || r.Data[0] != 255 || r.Data[1] != 216 {
			return fail("invalid screenshot")
		}
		meta["mime_type"] = r.MIMEType
		res := result(meta, false)
		res.Content = append(res.Content, &mcp.ImageContent{MIMEType: r.MIMEType, Data: r.Data})
		return res
	}
	if c.Op == "capture" || c.Screenshot {
		return fail("missing screenshot")
	}
	return result(meta, false)
}
