package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/RinoPaw/Reinor/internal/capability"
	"github.com/RinoPaw/Reinor/internal/execution"
	"github.com/RinoPaw/Reinor/internal/operation"
	"github.com/RinoPaw/Reinor/internal/upgrade"
	"github.com/RinoPaw/Reinor/internal/wire"
	"github.com/modelcontextprotocol/go-sdk/mcp"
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
		return wire.Envelope{}, &operationError{"PROVIDER_UNAVAILABLE", "permanent online device with " + feature + " required"}
	}
	b, e := json.Marshal(v)
	if e != nil || len(b) > 32768 {
		return wire.Envelope{}, errors.New("invalid managed request")
	}
	r, e := h.dispatchTarget(ctx, id, wire.Envelope{Type: "managed", Feature: feature, Data: b}, execution.Dispatch, a, nil, nil, nil)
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
		leaf := name
		effect := operation.Action
		if action == "status" {
			effect = operation.Read
			leaf = "inspect"
		}
		policy := interactionPolicy("", "update.inspect")
		if action != "status" {
			policy.Dedup = "release_action"
		}
		operation.Register(reg, m, operation.Spec{Name: "update." + leaf, Requires: []string{"online", "permanent", upgrade.Feature}, Output: releaseResponse(action), Execution: policy, Effect: effect, Version: "1"}, &mcp.Tool{Name: "update_" + leaf, Description: "Supervised signed release " + action + ". Specify device_id for an Agent, omit it for Gateway. Poll status after a queued operation. Apply and rollback require explicit owner confirmation and interrupt connections."}, func(ctx context.Context, _ *mcp.CallToolRequest, q upgrade.Request) (*mcp.CallToolResult, any, error) {
			v, e := h.upgrade(ctx, upgrade.Job{Action: action, Request: q})
			if e != nil {
				return operationFailure(e), nil, nil
			}
			return updateResult(action, v), nil, nil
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

// Both the local supervisor and an Agent return a typed state or queue
// acknowledgement. Inspect the same fields before building the MCP result.
func updateResult(action string, value any) *mcp.CallToolResult {
	var v struct {
		Phase  string `json:"phase"`
		Queued string `json:"queued"`
	}
	b, err := json.Marshal(value)
	if err != nil || json.Unmarshal(b, &v) != nil || v.Phase == "" && v.Queued == "" {
		return operation.Report(result(map[string]string{"error": "invalid supervisor response"}, true), operation.Unknown, "invalid_response", "")
	}
	if v.Queued != "" {
		return operation.Report(result(value, false), operation.Accepted, "queued", "")
	}
	if v.Phase == "rolled_back" && action == "apply" {
		return operation.Report(result(value, false), operation.Failed, "rolled_back", "")
	}
	return phaseResult(value, v.Phase)
}
func phaseResult(value any, phase string) *mcp.CallToolResult {
	state := operation.Unknown
	switch phase {
	case "":
		phase = "idle"
		state = operation.Succeeded
	case "idle", "planned", "staged", "committed", "rolled_back":
		state = operation.Succeeded
	case "failed":
		state = operation.Failed
	case "planning", "downloading", "activating", "verifying", "rolling_back", "plan", "stage", "apply", "switching_gateway":
		state = operation.Running
	}
	return operation.Report(result(value, false), state, phase, "")
}
