package main

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/RinoPaw/Reinor/internal/capability"
	"github.com/RinoPaw/Reinor/internal/operation"
	"github.com/RinoPaw/Reinor/internal/upgrade"
	"github.com/RinoPaw/Reinor/internal/wire"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"net/http"
	"strings"
	"time"
)

func (h *hub) managed(ctx context.Context, id, feature string, v any) (wire.Envelope, error) {
	h.mu.Lock()
	a := h.agents[id]
	ok := false
	if a != nil && !a.revoked && a.temporaryID == "" {
		st, found := capability.Find(a.capabilities, feature)
		ok = found && st.Available
	}
	h.mu.Unlock()
	if !ok {
		return wire.Envelope{}, errors.New("permanent online device with " + feature + " required")
	}
	b, e := json.Marshal(v)
	if e != nil || len(b) > 32768 {
		return wire.Envelope{}, errors.New("invalid managed request")
	}
	r, e := h.dispatchTarget(ctx, id, wire.Envelope{Type: "managed", Feature: feature, Data: b}, 20*time.Second, a, nil, nil, nil)
	if e == nil && r.Error != "" {
		e = errors.New(r.Error)
	}
	if e == nil && !json.Valid(r.Stdout) {
		e = errors.New("invalid device response")
	}
	return r, e
}
func (h *hub) upgrade(ctx context.Context, j upgrade.Job) (any, error) {
	if j.Device != "" {
		r, e := h.managed(ctx, j.Device, upgrade.Feature, j)
		if e != nil {
			return nil, e
		}
		return json.RawMessage(r.Stdout), nil
	}
	if !upgrade.Enabled() {
		return nil, errors.New("Gateway supervisor not configured")
	}
	if j.Action == "apply" {
		if !j.Confirm {
			return nil, errors.New("explicit confirmation required")
		}
		c, e := upgrade.Policy(upgrade.Dir())
		if e != nil {
			return nil, e
		}
		for _, id := range c.Required {
			r, e := h.managed(ctx, id, upgrade.Feature, upgrade.Job{Action: "status", Request: upgrade.Request{Device: id}})
			var s upgrade.State
			if e != nil || json.Unmarshal(r.Stdout, &s) != nil || s.ID != j.ID || (s.Phase != "staged" && s.Phase != "committed") {
				return nil, errors.New("required device not staged: " + id)
			}
		}
	}
	return upgrade.Submit(j)
}
func registerUpgrade(m *mcp.Server, h *hub, reg *operation.Registry) {
	for _, name := range []string{"plan", "stage", "apply", "status", "rollback"} {
		action := name
		effect := operation.Action
		if action == "status" {
			effect = operation.Read
		}
		operation.Register(reg, m, operation.Spec{Name: "update." + action, Effect: effect, Version: "1"}, &mcp.Tool{Name: "update_" + action, Description: "Supervised signed release " + action + ". Specify device_id for an Agent, omit it for Gateway. Poll status after a queued operation. Apply and rollback require explicit owner confirmation and interrupt connections."}, func(ctx context.Context, _ *mcp.CallToolRequest, q upgrade.Request) (*mcp.CallToolResult, any, error) {
			v, e := h.upgrade(ctx, upgrade.Job{Action: action, Request: q})
			if e != nil {
				return result(map[string]string{"error": e.Error()}, true), nil, nil
			}
			return result(v, false), nil, nil
		})
	}
}
func (h *hub) gatewayReady(addr string) {
	c, e := upgrade.Policy(upgrade.Dir())
	if e != nil || c.Role != "gateway" {
		return
	}
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	client := &http.Client{Timeout: time.Second, Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for i := 0; i < 85; i++ {
		time.Sleep(time.Second)
		r, e := client.Get("http://" + addr + "/healthz")
		if e != nil {
			continue
		}
		r.Body.Close()
		if r.StatusCode != 200 {
			continue
		}
		h.mu.Lock()
		ok := true
		for _, id := range c.Required {
			a := h.agents[id]
			if a == nil || a.revoked || a.temporaryID != "" || a.heartbeatFailed {
				ok = false
				break
			}
		}
		h.mu.Unlock()
		if ok {
			upgrade.Ready()
			return
		}
	}
}
