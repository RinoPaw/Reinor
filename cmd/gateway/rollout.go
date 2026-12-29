package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/RinoPaw/Reinor/internal/execution"
	"github.com/RinoPaw/Reinor/internal/operation"
	"github.com/RinoPaw/Reinor/internal/upgrade"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type campaign struct {
	Release string    `json:"release"`
	Devices []string  `json:"devices"`
	Phase   string    `json:"phase"`
	Current string    `json:"device_id,omitempty"`
	Message string    `json:"message,omitempty"`
	Started time.Time `json:"started"`
}
type coordinator struct {
	sync.Mutex
	path     string
	dispatch func(context.Context, upgrade.Job) (any, error)
	running  bool
}

func (c *coordinator) load() (campaign, error) {
	var s campaign
	b, e := os.ReadFile(filepath.Join(c.path, "rollout.json"))
	if os.IsNotExist(e) {
		return s, nil
	}
	if e != nil || json.Unmarshal(b, &s) != nil {
		return s, errors.New("invalid rollout record")
	}
	return s, nil
}
func (c *coordinator) resume(q upgrade.Request) (campaign, error) {
	c.Lock()
	defer c.Unlock()
	if !upgrade.Enabled() {
		return campaign{}, errors.New("Gateway supervisor required")
	}
	s, e := c.load()
	if e != nil {
		return s, e
	}
	if q.Device != "" {
		return s, errors.New("fleet uses required_devices from local policy")
	}
	if !q.Confirm {
		return s, nil
	}
	if c.running {
		if s.Release != q.ID {
			return s, errors.New("rollout busy")
		}
		return s, nil
	}
	if !upgrade.ValidRelease(q.ID) {
		return s, errors.New("invalid release")
	}
	if s.Release != q.ID {
		if s.Phase != "" && s.Phase != "committed" && s.Phase != "stopped" && s.Phase != "rolled_back" {
			return s, errors.New("another rollout in progress")
		}
		policy, e := upgrade.Policy(c.path)
		if e != nil {
			return s, e
		}
		s = campaign{Release: q.ID, Devices: policy.Required, Phase: "planning", Started: time.Now().UTC()}
		if e = upgrade.Write(c.path, "rollout.json", s); e != nil {
			return s, e
		}
	} else if s.Phase == "committed" || s.Phase == "rolled_back" || s.Phase == "stopped" {
		return s, nil
	}
	c.running = true
	go func() { defer func() { c.Lock(); c.running = false; c.Unlock() }(); c.run(s) }()
	return s, nil
}
func (c *coordinator) run(s campaign) {
	// Resume strictly from the journal and remote states. Never replay a
	// dispatched action just because the response was lost.
	save := func(phase, id, msg string) bool {
		s.Phase, s.Current, s.Message = phase, id, msg
		return upgrade.Write(c.path, "rollout.json", s) == nil
	}
	if s.Phase == "switching_gateway" {
		for i := 0; i < 120; i++ {
			g, e := upgrade.Load(c.path)
			if e == nil && g.ID == s.Release {
				switch g.Phase {
				case "committed", "rolled_back":
					save(g.Phase, "", g.Reason)
					return
				case "failed":
					save("stopped", "", g.Reason)
					return
				}
			}
			time.Sleep(time.Second)
		}
		save("stopped", "", "Gateway status unknown, inspect update.inspect")
		return
	}
	if time.Since(s.Started) > execution.Campaign {
		save("stopped", "", "time budget exceeded")
		return
	}
	ctx, cancel := context.WithDeadline(context.Background(), s.Started.Add(execution.Campaign))
	defer cancel()
	all := append(append([]string{}, s.Devices...), "")
	for _, op := range []string{"plan", "stage", "apply"} {
		for _, id := range all {
			if !save(op, id, "") {
				return
			}
			j := upgrade.Job{Action: "status", Request: upgrade.Request{ID: s.Release, Device: id, Confirm: true}}
			sent := false
			until := time.Now().Add(210 * time.Second)
			for {
				if ctx.Err() != nil || time.Now().After(until) {
					save("stopped", id, "timed out, check individual update.inspect")
					return
				}
				got, err := c.dispatch(ctx, j)
				if err != nil {
					time.Sleep(time.Second)
					continue
				}
				b, _ := json.Marshal(got)
				var st upgrade.State
				if json.Unmarshal(b, &st) != nil {
					save("stopped", id, "invalid status")
					return
				}
				if st.ID == s.Release {
					if st.Phase == "failed" || st.Phase == "rolled_back" {
						save("stopped", id, st.Reason)
						return
					}
					if st.Phase == "committed" || op != "apply" && st.Phase == "staged" || op == "plan" && (st.Phase == "planned" || st.Phase == "downloading") {
						break
					}
				}
				if st.ID == s.Release && (st.Phase == "downloading" || st.Phase == "activating" || st.Phase == "verifying" || st.Phase == "rolling_back") {
					time.Sleep(time.Second)
					continue
				}
				if !sent {
					if op == "apply" && id == "" && !save("switching_gateway", "", "") {
						return
					}
					act := j
					act.Action = op
					_, err = c.dispatch(ctx, act)
					if err != nil {
						save("stopped", id, "dispatch failed or outcome unknown, inspect update.inspect")
						return
					}
					sent = true
				}
				time.Sleep(time.Second)
			}
		}
	}
	save("committed", "", "")
}
func registerRollout(m *mcp.Server, h *hub, reg *operation.Registry) {
	c := &coordinator{path: upgrade.Dir(), dispatch: h.upgrade}
	if upgrade.Enabled() {
		if s, e := c.load(); e == nil && s.Release != "" {
			_, _ = c.resume(upgrade.Request{ID: s.Release, Confirm: true})
		}
	}
	operation.Register(reg, m, operation.Spec{Name: "update.rollout", Output: operation.JSON[campaign]("campaign_phase").WithError("ROLLED_BACK", "Check rollout progress and active versions."), Execution: operation.Policy{WorkMS: execution.Campaign.Milliseconds(), Dedup: "release", Recovery: "update.rollout"}, Effect: operation.Action, Version: "1"}, &mcp.Tool{Name: "update_rollout", Description: "Show fleet rollout progress. With confirm=true, explicitly authorize staging all required Agents and Gateway, applying Agents one at a time and Gateway last. May interrupt services."}, func(_ context.Context, _ *mcp.CallToolRequest, q upgrade.Request) (*mcp.CallToolResult, any, error) {
		s, e := c.resume(q)
		if e != nil {
			return result(map[string]string{"error": e.Error()}, true), nil, nil
		}
		if s.Phase == "rolled_back" {
			return operation.Report(result(s, false), operation.Failed, "rolled_back", ""), nil, nil
		}
		return phaseResult(s, s.Phase), nil, nil
	})
}
