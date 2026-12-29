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
		requires := []string{"online", "permanent", req}
		if name == "screen.capture" {
			requires = []string{"online", req}
		}
		p := interactionPolicy("", "")
		output := "jpeg"
		if name == "ui.observe" {
			output = "observation"
		} else if name != "screen.capture" {
			output = "step_report"
			p = interactionPolicy(operation.GatewayKey, "ui.observe")
		}
		return operation.Spec{Name: name, Execution: p, Output: uiResponse(output), Effect: operation.Action, Version: "4", Requires: requires}
	}
	operation.Register(reg, m, spec("screen.capture", "screen.capture"), &mcp.Tool{Name: "screen_capture", Description: "Capture an authorized Android or desktop screen as JPEG."},
		func(ctx context.Context, _ *mcp.CallToolRequest, args ui.Capture) (*mcp.CallToolResult, any, error) {
			return h.interact(ctx, (ui.Observe{Capture: args}).Command("capture")), nil, nil
		})
	operation.Register(reg, m, spec("ui.observe", capability.UI), &mcp.Tool{Name: "ui_observe", Description: "Read Android or owner-enabled Windows foreground tree, package, window_id and state. Optional screenshot. Pass since=state to suppress repeated trees. Wait locally with wait_ms, wait_text or wait_id. Use package and read_ref with offset/limit for exact text segments. May disclose personal content."},
		func(ctx context.Context, _ *mcp.CallToolRequest, args ui.Observe) (*mcp.CallToolResult, any, error) {
			return h.interact(ctx, args.Command("observe")), nil, nil
		})
	operation.Register(reg, m, spec("ui.batch", capability.UI), &mcp.Tool{Name: "ui_batch", Description: "Run 1..4 foreground steps against a fresh ui.observe state. Wait for changed, stable UI in the same window. Multi-step plans require unique selectors and explicit intermediate conditions. Use ref for a node, wait_gone with wait_text/id for page transitions, screenshot for the last step. Inspect completed and status. Optional wait_region for a single tap returns a full screenshot. Inspect it even on timeout. Windows supports tap, input and key. Use window.scroll, window.double_click or window.right_click on Windows. Never replay blindly."},
		func(ctx context.Context, _ *mcp.CallToolRequest, args ui.Flow) (*mcp.CallToolResult, any, error) {
			return h.interact(ctx, ui.Command{Request: ui.Request{Device: args.Device}, Op: "act", Plan: &args}), nil, nil
		})

	const required = "device_id package window_id state"
	const common = required + " wait_ms wait_text wait_id wait_gone screenshot "
	const target = "ref class editable focused dynamic_ref text resource_id "
	for _, leaf := range []struct{ name, op, fields, required, description string }{
		{"click", "tap", target + "x y wait_region", "", "Click a node or physical point. With wait_region inspect the returned JPEG."},
		{"input", "input", target + "value", "value", "Set text on a uniquely selected node."},
		{"key", "key", "key", "key", "Send HOME, BACK or ENTER."},
		{"swipe", "swipe", "x y to_x to_y duration_ms", "x y to_x to_y", "Swipe between physical points."},
	} {
		d := spec("ui."+leaf.name, capability.UI)
		d.Fields = common + leaf.fields
		d.Required = required + " " + leaf.required
		if leaf.op == "swipe" {
			d.Requires = append(d.Requires, "ui.inject")
		}
		operation.Register(reg, m, d, &mcp.Tool{Name: "ui_" + leaf.name, Description: leaf.description + " Requires fresh ui.observe state. Inspect completed and status before continuing."}, func(ctx context.Context, _ *mcp.CallToolRequest, q singleStep) (*mcp.CallToolResult, any, error) {
			q.Step.Op = leaf.op
			f := ui.Flow{Device: q.Device, Package: q.Package, State: q.State, Window: q.Window, WaitRegion: q.WaitRegion, Screenshot: q.Screenshot, Steps: []ui.Step{q.Step}}
			return h.interact(ctx, ui.Command{Request: ui.Request{Device: q.Device}, Op: "act", Plan: &f}), nil, nil
		})
	}
}

type singleStep struct {
	ui.Step
	Device     string     `json:"device_id"`
	Package    string     `json:"package"`
	Window     *int       `json:"window_id"`
	State      string     `json:"state"`
	WaitRegion *ui.Region `json:"wait_region,omitempty"`
	Screenshot bool       `json:"screenshot,omitempty"`
}
