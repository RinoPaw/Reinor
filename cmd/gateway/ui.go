package main

import (
	"context"
	"encoding/json"
	"github.com/RinoPaw/Reinor/internal/capability"
	"github.com/RinoPaw/Reinor/internal/ui"
	"github.com/RinoPaw/Reinor/internal/wire"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"time"
)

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
	visual := c.Op == "act" && c.Plan.WaitRegion != nil
	if visual {
		supported, ok := capability.Find(a.capabilities, ui.VisualFeedback)
		if !ok || !supported.Available {
			h.mu.Unlock()
			return fail("ui.visual.v1 unavailable; update Android Agent before tapping")
		}
	}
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
		if c.Op == "act" {
			return fail(err.Error() + ". Outcome uncertain. Observe before continuing.")
		}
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
	failed := meta["error"] != nil
	if failed && !(visual && len(r.Data) > 0 && meta["status"] == "accepted_unconfirmed") {
		return result(meta, true)
	}
	if len(r.Data) > 0 && (c.Op == "capture" || c.Screenshot || visual) {
		if r.MIMEType != "image/jpeg" || len(r.Data) < 2 || r.Data[0] != 255 || r.Data[1] != 216 {
			return fail("invalid screenshot")
		}
		meta["mime_type"] = r.MIMEType
		res := result(meta, failed)
		res.Content = append(res.Content, &mcp.ImageContent{MIMEType: r.MIMEType, Data: r.Data})
		return res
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
