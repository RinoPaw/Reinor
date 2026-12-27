package main

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/RinoPaw/Reinor/internal/browser"
	"github.com/RinoPaw/Reinor/internal/operation"
	"github.com/RinoPaw/Reinor/internal/ui"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"image/png"
	"log"
)

func (h *hub) interaction(ctx context.Context, id, feature, op string, v any) *mcp.CallToolResult {
	r, e := h.managed(ctx, id, feature, v)
	if e != nil {
		return result(map[string]string{"error": e.Error()}, true)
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
	return out
}
func registerInteraction(m *mcp.Server, h *hub, reg *operation.Registry) {
	spec := func(name, id string) operation.Spec {
		return operation.Spec{Name: name, Version: "1", Effect: operation.Action, Requires: []string{"online", "permanent", id}}
	}
	operation.Register(reg, m, spec("window.manage", ui.WindowFeature), &mcp.Tool{Name: "window_manage", Description: "Owner-authorized Windows list/wait/activate/PNG capture and scoped scroll, double_click or right_click. Use PID and window_id. Pointer actions require a fresh ui.observe state and physical x,y. Inspect action_accepted and matched. Hold Escape to stop."}, func(ctx context.Context, _ *mcp.CallToolRequest, q ui.WindowRequest) (*mcp.CallToolResult, any, error) {
		return h.interaction(ctx, q.Device, ui.WindowFeature, q.Op, q), nil, nil
	})
	operation.Register(reg, m, spec("browser.control", browser.Feature), &mcp.Tool{Name: "browser_control", Description: "Control isolated Chromium on locally allowed origins. Open a URL, observe/select a tab, then click or fill using fresh state. Use stable request_id for writes. Inspect downloads to verify files. No personal profile or password entry."}, func(ctx context.Context, _ *mcp.CallToolRequest, q browser.Request) (*mcp.CallToolResult, any, error) {
		return h.interaction(ctx, q.Device, browser.Feature, q.Op, q), nil, nil
	})
}
