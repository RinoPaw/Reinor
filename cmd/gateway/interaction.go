package main

import (
	"bytes"
	"context"
	"encoding/json"
	"image/png"
	"log"

	"github.com/RinoPaw/Reinor/internal/browser"
	"github.com/RinoPaw/Reinor/internal/operation"
	"github.com/RinoPaw/Reinor/internal/ui"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func (h *hub) interaction(ctx context.Context, id, feature, op string, v any) *mcp.CallToolResult {
	r, e := h.managed(ctx, id, feature, v)
	if e != nil {
		return operationFailure(e)
	}
	var obj map[string]any
	if json.Unmarshal(r.Stdout, &obj) != nil || obj == nil {
		return result(map[string]string{"error": "invalid interaction result"}, true)
	}
	ok := obj["error"] == nil
	log.Printf("interaction device=%s feature=%s action=%.32q success=%t", id, feature, op, ok)
	out := result(obj, !ok)
	if ok && feature == ui.WindowFeature && op == "capture" {
		cfg, err := png.DecodeConfig(bytes.NewReader(r.Data))
		if err != nil || r.MIMEType != "image/png" || obj["width"] != float64(cfg.Width) || obj["height"] != float64(cfg.Height) {
			return result(map[string]string{"error": "INVALID_WINDOW_CAPTURE"}, true)
		}
		out.Content = append(out.Content, &mcp.ImageContent{MIMEType: r.MIMEType, Data: r.Data})
	}
	if ok && feature == ui.WindowFeature {
		switch op {
		case "scroll", "right_click", "double_click":
			if obj["action_accepted"] != true || obj["matched"] != true {
				return operation.Report(out, operation.Unknown, "accepted_unconfirmed", "")
			}
		case "activate":
			if obj["active"] != true {
				return operation.Report(out, operation.Unknown, "focus_unconfirmed", "")
			}
		}
	}
	if ok && feature == browser.Feature && obj["status"] == nil && (op == "click" || op == "fill" || op == "close") {
		return operation.Report(out, operation.Unknown, "missing_evidence", "")
	}
	return interactionReceipt(out, obj)
}
func interactionReceipt(out *mcp.CallToolResult, obj map[string]any) *mcp.CallToolResult {
	if obj["action_accepted"] == true && obj["matched"] != true {
		return operation.Report(out, operation.Unknown, "accepted_unconfirmed", "")
	}
	reason, _ := obj["error"].(string)
	if obj["duplicate"] == true {
		reason, _ = obj["status"].(string)
	}
	switch reason {
	case "STALE_STATE", "REQUEST_CONFLICT", "WINDOW_MISMATCH", "TAB_UNAVAILABLE", "ORIGIN_DENIED", "SELECT_TAB_FIRST", "LOGIN_HANDOFF_REQUIRED", "MISSING_SELECTOR", "TARGET_NOT_UNIQUE_OR_VISIBLE", "MODAL_BLOCKED", "PRIVATE_FIELD", "LOW_DISK_SPACE", "REQUEST_ID_REQUIRED":
		out.IsError = true
		return operation.Report(out, operation.Rejected, "precondition", "")
	}
	if out.IsError {
		return out
	}
	switch obj["status"] {
	case "download_started":
		out.StructuredContent = operation.Receipt{State: operation.Accepted, Evidence: "download_started", Recovery: "browser.downloads"}
		return out
	case "unconfirmed", "unknown":
		return operation.Report(out, operation.Unknown, "unverified_action", "")
	case "external_handoff", "origin_denied":
		return operation.Report(out, operation.Rejected, "not_activated", "")
	case "changed", "verified", "closed", "done", nil:
		if obj["duplicate"] == true {
			return operation.Report(out, operation.Succeeded, "provider_receipt", "")
		}
	default:
		out.IsError = true
		return operation.Report(out, operation.Unknown, "provider_error", "")
	}
	return out
}

func registerInteraction(m *mcp.Server, h *hub, reg *operation.Registry) {

	const point = "window_id pid state x y"
	for _, a := range []struct {
		op, fields, required, output, description string
		write                                     bool
	}{
		{"list", "window_id package", "", "windows", "List interactive windows.", false},
		{"wait", "window_id package wait_ms", "", "windows", "Wait for a matching window.", false},
		{"activate", "window_id pid package", "window_id pid", "foreground_window", "Activate and verify focus.", true},
		{"capture", "window_id pid package crop", "window_id pid", "window_png", "Capture PNG, optional physical crop.", false},
		{"scroll", point + " delta package wait_ms", point + " delta", "observation", "Scroll by signed wheel detents.", true},
		{"double_click", point + " package wait_ms", point, "observation", "Double click at physical coordinates.", true},
		{"right_click", point + " package wait_ms", point, "observation", "Right click at physical coordinates.", true},
	} {
		policy := interactionPolicy("", "")
		if a.write {
			policy = interactionPolicy(operation.GatewayKey, "ui.observe")
			if a.op == "activate" {
				policy.Recovery = "window.list"
			}
		}
		spec := operation.Spec{Name: "window." + a.op, Version: "1", Effect: operation.Action, Requires: []string{"online", "permanent", ui.WindowFeature}, Fields: "device_id " + a.fields, Required: "device_id " + a.required, Output: windowResponse(a.output), Execution: policy}
		operation.Register(reg, m, spec, &mcp.Tool{Name: "window_" + a.op, Description: a.description + " Windows only. For pointer actions use fresh ui.observe state, physical x,y and verify matched. Escape stops."}, func(ctx context.Context, _ *mcp.CallToolRequest, q ui.WindowRequest) (*mcp.CallToolResult, any, error) {
			q.Op = a.op
			return h.interaction(ctx, q.Device, ui.WindowFeature, q.Op, q), nil, nil
		})
	}
	const target = "tab state request_id"
	for _, a := range []struct{ op, fields, required, output, description, recover string }{
		{"open", "url request_id", "url request_id", "page", "Open an allowed URL.", "browser.tabs"},
		{"tabs", "", "", "tabs", "List tabs.", ""},
		{"select", "tab request_id", "tab request_id", "page", "Select an existing tab.", "browser.tabs"},
		{"observe", "tab", "tab", "page", "Observe the selected tab.", ""},
		{"click", target + " selector text role", target, "page_or_handoff", "Click a unique visible target with fresh state. Verify downloads separately.", "browser.observe"},
		{"fill", target + " selector text role value", target + " value", "verified_value", "Fill a non-private input with fresh state.", "browser.observe"},
		{"wait", "tab selector text role", "tab", "page", "Wait for a visible target.", ""},
		{"downloads", "", "", "downloads", "Inspect download progress and verified files.", ""},
		{"close", target, target, "closed_tab", "Close the selected tab using fresh state.", "browser.tabs"},
	} {
		policy := interactionPolicy("", a.recover)
		if a.recover != "" {
			policy.Dedup = "provider_request_id"
		}
		spec := operation.Spec{Name: "browser." + a.op, Version: "1", Effect: operation.Action, Requires: []string{"online", "permanent", browser.Feature}, Fields: "device_id " + a.fields, Required: "device_id " + a.required, Execution: policy, Output: browserResponse(a.output, a.op, a.recover != "")}
		operation.Register(reg, m, spec, &mcp.Tool{Name: "browser_" + a.op, Description: a.description + " Isolated Chromium only. Use stable request_id for writes. Select by role/text or CSS. No password entry."}, func(ctx context.Context, _ *mcp.CallToolRequest, q browser.Request) (*mcp.CallToolResult, any, error) {
			q.Op = a.op
			return h.interaction(ctx, q.Device, browser.Feature, q.Op, q), nil, nil
		})
	}
}
