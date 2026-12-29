package main

import (
	"context"
	"encoding/json"
	"log"

	"github.com/RinoPaw/Reinor/internal/capability"
	"github.com/RinoPaw/Reinor/internal/execution"
	"github.com/RinoPaw/Reinor/internal/operation"
	"github.com/RinoPaw/Reinor/internal/ui"
	"github.com/RinoPaw/Reinor/internal/wire"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func (h *hub) interact(ctx context.Context, c ui.Command) (out *mcp.CallToolResult) {
	fail := func(msg string) *mcp.CallToolResult { return result(map[string]string{"error": msg}, true) }
	if err := c.Validate(); err != nil {
		return fail(err.Error())
	}
	h.mu.Lock()
	a := h.agents[c.Device]
	if a == nil || a.revoked {
		h.mu.Unlock()
		return result(&uiProblem{Code: "DEVICE_OFFLINE", Message: "device offline"}, true)
	}
	desktop, p := uiRoute(a.capabilities, c.Op == "capture" && c.Package == "")
	if a.temporaryID != "" && !desktop {
		h.mu.Unlock()
		return fail("online permanent device required")
	}
	if p != nil {
		h.mu.Unlock()
		return result(map[string]any{"device_id": c.Device, "code": p.Code, "error": p.Message, "required": p.Required, "advertised": p.Advertised, "hint": p.Hint}, true)
	}
	visual := c.Op == "act" && c.Plan.WaitRegion != nil
	planImage := c.Op == "act" && c.Plan.Screenshot
	if visual {
		supported, ok := capability.Find(a.capabilities, ui.VisualFeedback)
		if !ok || !supported.Available {
			h.mu.Unlock()
			return fail("ui.visual.v1 unavailable; check the interactive session and Agent capabilities before tapping")
		}
	}
	h.mu.Unlock()
	data, err := json.Marshal(c)
	if err != nil || len(data) > 32768 {
		return fail("UI request too large")
	}
	var r wire.Envelope
	if desktop {
		r, err = h.capture(ctx, c.Device, uint32(c.MaxWidth), uint32(c.Quality), execution.Dispatch, a)
	} else {
		r, err = h.dispatchTarget(ctx, c.Device, wire.Envelope{Type: "ui_request", Data: data}, execution.Dispatch, a, nil, nil, nil)
	}
	if err != nil {
		if c.Op == "act" {
			return fail(err.Error() + ". Outcome uncertain. Observe before continuing.")
		}
		return fail(err.Error())
	}
	if !desktop && r.Type == "result" && len(r.Capabilities) > 0 {
		h.updateUIEvidence(a, r.Capabilities)
	}
	if r.Error != "" {
		if desktop {
			return result(map[string]string{"device_id": c.Device, "error": r.Error, "code": r.ErrorCode}, true)
		}
		return fail(r.Error)
	}
	var meta map[string]any
	if desktop {
		if r.Type != "capture_result" {
			return fail("invalid desktop capture response")
		}
		meta = map[string]any{"width": r.Width, "height": r.Height, "origin_x": r.OriginX, "origin_y": r.OriginY, "physical_width": r.PhysicalWidth, "physical_height": r.PhysicalHeight}
	} else if r.Type != "result" || json.Unmarshal(r.Stdout, &meta) != nil || meta == nil {
		return fail("invalid UI response")
	}
	meta["device_id"] = c.Device
	if c.Op == "act" {
		defer func() {
			switch meta["status"] {
			case "completed":
				if n, _ := meta["completed"].(float64); !out.IsError && n == float64(len(c.Plan.Steps)) {
					operation.Report(out, operation.Succeeded, "steps_verified", "")
				} else {
					operation.Report(out, operation.Unknown, "unverified_steps", "")
				}
			case "region_changed":
				operation.Report(out, operation.Unknown, "inspect_image", "")
			case "accepted_unconfirmed":
				operation.Report(out, operation.Unknown, "accepted_unconfirmed", "")
			case "stopped":
				if n, _ := meta["completed"].(float64); n > 0 {
					operation.Report(out, operation.Failed, "partial_steps", "")
				} else {
					operation.Report(out, operation.Rejected, "precondition", "")
				}
			default:
				operation.Report(out, operation.Unknown, "unverified_steps", "")
			}
		}()
	}
	failed := meta["error"] != nil
	log.Printf("ui device=%s op=%s failed=%t", c.Device, c.Op, failed)
	if failed && !((visual || planImage) && len(r.Data) > 0 && meta["status"] == "accepted_unconfirmed") {
		return result(meta, true)
	}
	if len(r.Data) > 0 && (c.Op == "capture" || c.Screenshot || visual || planImage) {
		if r.MIMEType != "image/jpeg" || len(r.Data) < 2 || r.Data[0] != 255 || r.Data[1] != 216 {
			meta["screenshot_error"] = "INVALID_SCREENSHOT"
			if !failed {
				meta["error"] = "invalid screenshot"
			}
			return result(meta, true)
		}
		meta["mime_type"] = r.MIMEType
		res := result(meta, failed)
		res.Content = append(res.Content, &mcp.ImageContent{MIMEType: r.MIMEType, Data: r.Data})
		return res
	}
	if planImage && len(r.Data) == 0 {
		meta["error"] = "MISSING_SCREENSHOT"
		return result(meta, true)
	}
	if visual && len(r.Data) == 0 {
		meta["error"] = "missing visual feedback; observe before continuing"
		return result(meta, true)
	}
	if c.Op == "capture" || c.Screenshot {
		return fail("missing screenshot")
	}
	return result(meta, false)
}
