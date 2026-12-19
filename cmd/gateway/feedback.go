package main

import (
	"context"
	"encoding/json"
	"time"

	"github.com/RinoPaw/Reinor/internal/capability"
	"github.com/RinoPaw/Reinor/internal/operation"
	"github.com/RinoPaw/Reinor/internal/ui"
	"github.com/RinoPaw/Reinor/internal/wire"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func registerFeedback(m *mcp.Server, h *hub, reg *operation.Registry) {
	spec := func(name string) operation.Spec {
		return operation.Spec{Name: name, Effect: operation.Action, Version: "1", Requires: []string{"online", "permanent", ui.Feedback}}
	}
	operation.Register(reg, m, spec("ui.watch"), &mcp.Tool{Name: "ui_watch", Description: "Observe the current Android UI tree and state. Pass since=state to suppress identical trees. Optional wait_ms waits locally for change. May disclose personal content."},
		func(ctx context.Context, _ *mcp.CallToolRequest, w ui.Watch) (*mcp.CallToolResult, any, error) {
			return h.feedback(ctx, w.Device, struct {
				ui.Watch
				Op string `json:"op"`
			}{w, "watch"}, w.Validate()), nil, nil
		})
	operation.Register(reg, m, spec("ui.flow"), &mcp.Tool{Name: "ui_flow", Description: "Run 1..4 guarded Android selector actions in the same window. Requires state from ui.watch. Confirm each step locally by waiting for a changed tree and expected target. Inspect completed and status before continuing. Never automatically retry."},
		func(ctx context.Context, _ *mcp.CallToolRequest, f ui.Flow) (*mcp.CallToolResult, any, error) {
			return h.feedback(ctx, f.Device, struct {
				ui.Flow
				Op string `json:"op"`
			}{f, "flow"}, f.Validate()), nil, nil
		})
}

func (h *hub) feedback(ctx context.Context, id string, cmd any, invalid error) *mcp.CallToolResult {
	fail := func(msg string) *mcp.CallToolResult { return result(map[string]string{"error": msg}, true) }
	if invalid != nil {
		return fail(invalid.Error())
	}
	data, err := json.Marshal(cmd)
	if err != nil || len(data) > 32768 {
		return fail("UI request too large")
	}
	h.mu.Lock()
	a := h.agents[id]
	if a == nil || a.revoked || a.temporaryID != "" {
		h.mu.Unlock()
		return fail("online permanent device required")
	}
	feature, _ := capability.Find(a.capabilities, ui.Feedback)
	h.mu.Unlock()
	if !feature.Available {
		return fail("ui.feedback.v1 unavailable, check Android Agent and UI configuration")
	}
	r, err := h.dispatchTarget(ctx, id, wire.Envelope{Type: "ui_request", Data: data}, 20*time.Second, a, nil, nil, nil)
	if err != nil {
		return fail(err.Error() + ". Observe before retrying. Execution may be partial.")
	}
	if r.Error != "" {
		return fail(r.Error)
	}
	var meta map[string]any
	if r.Type != "result" || json.Unmarshal(r.Stdout, &meta) != nil || meta == nil {
		return fail("invalid UI feedback, observe before retrying")
	}
	meta["device_id"] = id
	return result(meta, meta["error"] != nil)
}
