package main

import (
	"context"
	"time"

	"github.com/RinoPaw/Reinor/internal/capability"
	"github.com/RinoPaw/Reinor/internal/operation"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// hub.mu protects samples. Times are measured at the gateway, independent of
// the agent's local wall clock or timezone.
type connectionStats struct {
	seen, disconnected time.Time
	cause              string
	reconnects         uint64
	rtt                time.Duration
}

func (h *hub) heartbeat(a *agent, elapsed time.Duration, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.agents[a.id] != a {
		return
	}
	if err != nil {
		a.heartbeatFailed = true
		return
	}
	s := h.stats[a.id]
	s.seen = time.Now().UTC()
	s.rtt = elapsed
}
func (h *hub) health(id string) map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.healthLocked(id)
}
func (h *hub) healthLocked(id string) map[string]any {
	s := h.stats[id]
	if s == nil {
		return nil
	}
	a := h.agents[id]
	m := map[string]any{"device_id": id, "online": a != nil, "state": "offline", "last_seen": s.seen, "reconnects_since_gateway_start": s.reconnects}
	if s.seen.IsZero() {
		m["last_seen"] = nil
	}
	h.metrics(id, m)
	if !s.disconnected.IsZero() {
		m["last_disconnect"] = s.disconnected
		m["last_disconnect_reason"] = s.cause
	}
	if a != nil {
		m["state"] = "online"
		if time.Since(s.seen) > 30*time.Second || a.heartbeatFailed {
			m["state"] = "stale"
		}
		if s.rtt > 0 {
			m["heartbeat_rtt_ms"] = float64(s.rtt.Microseconds()) / 1000
		}
		m["connected_at"] = a.connected
		m["capabilities"] = append([]capability.Status(nil), a.capabilities...)
		active := 0
		for _, v := range h.pending {
			if v.agent == a {
				active++
			}
		}
		m["in_flight"] = active
	}
	return m
}
func registerHealth(m *mcp.Server, h *hub, reg *operation.Registry) {
	operation.Register(reg, m, operation.Spec{Name: "device.inspect", Output: deviceResponse("health").WithError("DEVICE_NOT_FOUND", "Check device.list."), Effect: operation.Read, Version: "2"}, &mcp.Tool{Name: "device_inspect", Description: "Gateway-observed session state, heartbeat RTT, last disconnect, reconnect count, active requests and advertised capabilities."}, func(_ context.Context, _ *mcp.CallToolRequest, args deviceArgs) (*mcp.CallToolResult, any, error) {
		v := h.health(args.DeviceID)
		if v == nil {
			return result(map[string]string{"code": "DEVICE_NOT_FOUND", "error": "unknown device"}, true), nil, nil
		}
		return result(v, false), nil, nil
	})
}
