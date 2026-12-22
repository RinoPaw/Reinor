package ui

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"
)

type Capture struct {
	Device   string `json:"device_id"`
	Package  string `json:"package,omitempty"`
	MaxWidth int    `json:"max_width,omitempty"`
	Quality  int    `json:"quality,omitempty"`
}

type Observe struct {
	Capture
	Screenshot bool   `json:"screenshot,omitempty"`
	Since      string `json:"since,omitempty" jsonschema:"Previous state. Suppress repeated trees and optionally wait for change."`
	WaitText   string `json:"wait_text,omitempty"`
	WaitID     string `json:"wait_id,omitempty"`
	WaitMS     int    `json:"wait_ms,omitempty" jsonschema:"Wait locally for change or target, up to 10000 ms."`
}

func (o Observe) Command(op string) Command {
	return Command{Op: op, Request: Request{
		Device: o.Device, Package: o.Package, Screenshot: o.Screenshot, MaxWidth: o.MaxWidth,
		Quality: o.Quality, Since: o.Since, WaitMS: o.WaitMS, WaitText: o.WaitText, WaitID: o.WaitID,
	}}
}

type Step struct {
	Op       string  `json:"op" jsonschema:"tap, input, swipe or key. Multi-step plans require text or resource_id."`
	Text     string  `json:"text,omitempty"`
	Resource string  `json:"resource_id,omitempty"`
	X        *int    `json:"x,omitempty"`
	Y        *int    `json:"y,omitempty"`
	ToX      *int    `json:"to_x,omitempty"`
	ToY      *int    `json:"to_y,omitempty"`
	Duration int     `json:"duration_ms,omitempty"`
	Key      string  `json:"key,omitempty"`
	Value    *string `json:"value,omitempty"`
	WaitText string  `json:"wait_text,omitempty" jsonschema:"Expected visible label after this action"`
	WaitID   string  `json:"wait_id,omitempty"`
	WaitMS   int     `json:"wait_ms,omitempty" jsonschema:"Default 2000 ms. Total budget 10000 ms."`
}

// Region uses physical display pixels with exclusive right and bottom edges.
type Region struct {
	Left   int `json:"left"`
	Top    int `json:"top"`
	Right  int `json:"right"`
	Bottom int `json:"bottom"`
}

type Flow struct {
	WaitRegion *Region `json:"wait_region,omitempty" jsonschema:"One tap only. Compare this physical rectangle before and after. Returns a full JPEG. Verify its content before continuing."`
	Device     string  `json:"device_id"`
	Package    string  `json:"package"`
	Window     *int    `json:"window_id"`
	State      string  `json:"state" jsonschema:"Exact state from ui.observe"`
	Steps      []Step  `json:"steps" jsonschema:"1 to 4 steps. Intermediate steps need wait_text or wait_id. Stop on any failed check."`
}

func validState(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func (s Step) command(f Flow) Command {
	return Command{Op: s.Op, Request: Request{Device: f.Device, Package: f.Package, Window: f.Window,
		X: s.X, Y: s.Y, ToX: s.ToX, ToY: s.ToY, Key: s.Key, Duration: s.Duration,
		Text: s.Text, Resource: s.Resource, Value: s.Value, WaitText: s.WaitText, WaitID: s.WaitID, WaitMS: s.WaitMS}}
}

func (f Flow) Validate() error {
	if len(f.Steps) < 1 || len(f.Steps) > 4 || !validState(f.State) {
		return errors.New("flow requires an observed state and 1..4 steps")
	}
	if r := f.WaitRegion; r != nil {
		if len(f.Steps) != 1 || f.Steps[0].Op != "tap" ||
			(f.Steps[0].WaitMS != 0 && f.Steps[0].WaitMS < 300) || f.Steps[0].WaitText != "" || f.Steps[0].WaitID != "" ||
			r.Left < 0 || r.Top < 0 || r.Left > 32752 || r.Top > 32752 ||
			r.Right > 32768 || r.Bottom > 32768 || r.Right < r.Left+16 || r.Bottom < r.Top+16 {
			return errors.New("wait_region requires one tap, wait_ms >= 300 or default, no text/id wait and a physical rectangle at least 16x16")
		}
	}
	total := 0
	for i, step := range f.Steps {
		if step.Op != "tap" && step.Op != "input" && step.Op != "swipe" && step.Op != "key" {
			return errors.New("unknown action")
		}
		if len(f.Steps) > 1 && (step.Text == "" && step.Resource == "") {
			return errors.New("multiple steps require unique selectors")
		}
		if i+1 < len(f.Steps) && step.WaitText == "" && step.WaitID == "" {
			return errors.New("intermediate step requires wait_text or wait_id")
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

type bridgeCall func(context.Context, Command, []byte) ([]byte, []byte, error)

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
		meta, _, err := call(ctx, step.command(f), data)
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
			} else if r.Error == "KEY_REJECTED" || r.Error == "INJECTION_REJECTED" || r.Error == "INJECTION_DENIED" {
				status = "unknown"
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
