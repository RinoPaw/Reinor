package ui

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"
)

// A watch is read-only. A flow is a small, prevalidated plan, never a script.
type Watch struct {
	Device  string `json:"device_id"`
	Package string `json:"package,omitempty"`
	Since   string `json:"since,omitempty" jsonschema:"State returned by the last observation. Omit for a full initial tree."`
	WaitMS  int    `json:"wait_ms,omitempty" jsonschema:"Wait for a changed tree for up to 10000 ms. Default is immediate."`
}

type Step struct {
	Op       string  `json:"op" jsonschema:"tap or input using an exact unique selector"`
	Text     string  `json:"text,omitempty"`
	Resource string  `json:"resource_id,omitempty"`
	Value    *string `json:"value,omitempty"`
	WaitText string  `json:"wait_text,omitempty" jsonschema:"Expected visible label after this action"`
	WaitID   string  `json:"wait_id,omitempty"`
	WaitMS   int     `json:"wait_ms,omitempty" jsonschema:"Default 2000 ms. Total budget 10000 ms."`
}

type Flow struct {
	Device  string `json:"device_id"`
	Package string `json:"package"`
	Window  *int   `json:"window_id"`
	State   string `json:"state" jsonschema:"Exact state from ui.watch or ui.observe"`
	Steps   []Step `json:"steps" jsonschema:"1 to 4 steps. Each needs wait_text or wait_id. Stop on any failed check."`
}

const Feedback = "ui.feedback.v1"

func validState(s string) bool {
	_, err := hex.DecodeString(s)
	return len(s) == 64 && err == nil
}

func (w Watch) Validate() error {
	if w.Device == "" || len(w.Package) > 255 || w.WaitMS < 0 || w.WaitMS > 10000 ||
		(w.Since == "" && w.WaitMS != 0) || (w.Since != "" && !validState(w.Since)) {
		return errors.New("watch requires valid device, since for waiting and wait_ms 0..10000")
	}
	return nil
}

func (s Step) command(f Flow) Command {
	return Command{Op: s.Op, Request: Request{Device: f.Device, Package: f.Package, Window: f.Window,
		Text: s.Text, Resource: s.Resource, Value: s.Value, WaitText: s.WaitText, WaitID: s.WaitID, WaitMS: s.WaitMS}}
}

func (f Flow) Validate() error {
	if len(f.Steps) < 1 || len(f.Steps) > 4 || !validState(f.State) {
		return errors.New("flow requires an observed state and 1..4 steps")
	}
	total := 0
	for _, step := range f.Steps {
		if (step.Op != "tap" && step.Op != "input") || (step.WaitText == "" && step.WaitID == "") {
			return errors.New("each step requires tap or input and wait_text or wait_id")
		}
		if err := step.command(f).Validate(); err != nil {
			return err
		}
		total += step.WaitMS
		if step.WaitMS == 0 {
			total += 2000
		}
	}
	if total > 10000 {
		return errors.New("combined waits exceed 10000 ms")
	}
	return nil
}

type bridgeCall func(context.Context, []byte) ([]byte, []byte, error)

// Never resend an action on EOF or timeout. Keep the confirmed prefix and
// distinguish accepted-but-unconfirmed input from an unknown outcome.
func runFlow(ctx context.Context, f Flow, call bridgeCall) ([]byte, error) {
	if err := f.Validate(); err != nil {
		return nil, err
	}
	start := time.Now()
	times := make([]int64, 0, len(f.Steps))
	report := func(step int, status, reason string, result json.RawMessage) ([]byte, error) {
		return json.Marshal(struct {
			Completed int             `json:"completed"`
			Status    string          `json:"status"`
			Error     string          `json:"error,omitempty"`
			Times     []int64         `json:"step_ms"`
			Elapsed   int64           `json:"elapsed_ms"`
			Last      json.RawMessage `json:"observation,omitempty"`
		}{step, status, reason, times, time.Since(start).Milliseconds(), result})
	}
	state := f.State
	for i, step := range f.Steps {
		if ctx.Err() != nil {
			return report(i, "stopped", "CANCELLED", nil)
		}
		data, err := json.Marshal(struct {
			Command
			Expected string `json:"expected_state"`
		}{step.command(f), state})
		if err != nil || len(data) > 32768 {
			return report(i, "stopped", "INVALID_STEP", nil)
		}
		begin := time.Now()
		meta, _, err := call(ctx, data)
		times = append(times, time.Since(begin).Milliseconds())
		var r struct {
			Package  string `json:"package"`
			Window   *int   `json:"window_id"`
			State    string `json:"state"`
			Error    string `json:"error"`
			Accepted bool   `json:"action_accepted"`
			Matched  bool   `json:"matched"`
		}
		if err != nil || json.Unmarshal(meta, &r) != nil {
			return report(i, "unknown", "BRIDGE_INTERRUPTED", nil)
		}
		if r.Error != "" {
			status := "stopped"
			if r.Accepted {
				status = "accepted_unconfirmed"
			}
			return report(i, status, r.Error, meta)
		}
		if !r.Accepted || !r.Matched || !validState(r.State) || r.State == state ||
			r.Package != f.Package || r.Window == nil || *r.Window != *f.Window {
			return report(i, "unknown", "UNVERIFIED_STEP", nil)
		}
		state = r.State
		if i == len(f.Steps)-1 {
			return report(i+1, "completed", "", meta)
		}
	}
	panic("empty flow passed validation")
}

func (b *Bridge) feedback(ctx context.Context, data []byte, device, op string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	if op == "flow" {
		var f Flow
		if json.Unmarshal(data, &f) != nil || f.Device != device {
			return nil, errors.New("invalid UI flow")
		}
		return runFlow(ctx, f, b.Call)
	}
	var w Watch
	if json.Unmarshal(data, &w) != nil || w.Device != device || w.Validate() != nil {
		return nil, errors.New("invalid UI watch")
	}
	request, _ := json.Marshal(struct {
		Watch
		Op string `json:"op"`
	}{w, "watch"})
	meta, _, err := b.Call(ctx, request)
	return meta, err
}
