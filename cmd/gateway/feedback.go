package main

import (
	"context"
	"github.com/RinoPaw/Reinor/internal/capability"
	"github.com/RinoPaw/Reinor/internal/operation"
	"github.com/RinoPaw/Reinor/internal/ui"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func registerUI(m *mcp.Server, h *hub, reg *operation.Registry) {
	spec := func(name, req string) operation.Spec {
		return operation.Spec{Name: name, Effect: operation.Action, Version: "4", Requires: []string{"online", "permanent", req}}
	}
	operation.Register(reg, m, spec("screen.capture", "screen.capture"), &mcp.Tool{Name: "screen_capture", Description: "Capture an authorized Android or desktop screen as JPEG."},
		func(ctx context.Context, _ *mcp.CallToolRequest, args ui.Capture) (*mcp.CallToolResult, any, error) {
			return h.interact(ctx, (ui.Observe{Capture: args}).Command("capture")), nil, nil
		})
	operation.Register(reg, m, spec("ui.observe", capability.UI), &mcp.Tool{Name: "ui_observe", Description: "Read Android or owner-enabled Windows foreground tree, package, window_id and state. Optional screenshot. Pass since=state to suppress repeated trees. Wait locally with wait_ms, wait_text or wait_id. Use package and read_ref with offset/limit for exact text segments. May disclose personal content."},
		func(ctx context.Context, _ *mcp.CallToolRequest, args ui.Observe) (*mcp.CallToolResult, any, error) {
			return h.interact(ctx, args.Command("observe")), nil, nil
		})
	operation.Register(reg, m, spec("ui.act", capability.UI), &mcp.Tool{Name: "ui_act", Description: "Run 1..4 foreground steps against a fresh ui.observe state. Wait for changed, stable UI in the same window. Multi-step plans require unique selectors and explicit intermediate conditions. Use ref for a node, wait_gone with wait_text/id for page transitions, screenshot for the last step. Inspect completed and status. Optional wait_region for a single tap returns a full screenshot. Inspect it even on timeout. Windows supports tap, input and key. Use window.manage for scroll, double and right clicks. Never replay blindly."},
		func(ctx context.Context, _ *mcp.CallToolRequest, args ui.Flow) (*mcp.CallToolResult, any, error) {
			return h.interact(ctx, ui.Command{Request: ui.Request{Device: args.Device}, Op: "act", Plan: &args}), nil, nil
		})
}
