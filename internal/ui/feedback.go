package ui

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"time"
)

type Capture struct {
	Device   string `json:"device_id"`
	Package  string `json:"package,omitempty"`
	MaxWidth int    `json:"max_width,omitempty"`
	Quality  int    `json:"quality,omitempty"`
}

type Observe struct {
	ReadRef string `json:"read_ref,omitempty" jsonschema:"Read a text segment from this exact current non-password node. Requires package."`
	Offset  int    `json:"offset,omitempty" jsonschema:"Zero-based Unicode code point offset."`
	Limit   int    `json:"limit,omitempty" jsonschema:"1..1024 code points. Default 256."`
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
		Quality: o.Quality, ReadRef: o.ReadRef, Offset: o.Offset, Limit: o.Limit, Since: o.Since, WaitMS: o.WaitMS, WaitText: o.WaitText, WaitID: o.WaitID,
	}}
}

type Step struct {
	Ref        string  `json:"ref,omitempty" jsonschema:"Exact node reference from the last observation."`
	Class      string  `json:"class,omitempty"`
	Editable   bool    `json:"editable,omitempty"`
	Focused    bool    `json:"focused,omitempty"`
	DynamicRef string  `json:"dynamic_ref,omitempty" jsonschema:"First step with ref only. Permit only text changes on this separate static leaf. Requires a content transition."`
	WaitGone   string  `json:"wait_gone,omitempty" jsonschema:"Old visible label that must disappear. Combine with wait_text or wait_id."`
	Op         string  `json:"op" jsonschema:"tap, input, swipe or key. Multi-step plans require node selectors."`
	Text       string  `json:"text,omitempty"`
	Resource   string  `json:"resource_id,omitempty"`
	X          *int    `json:"x,omitempty"`
	Y          *int    `json:"y,omitempty"`
	ToX        *int    `json:"to_x,omitempty"`
	ToY        *int    `json:"to_y,omitempty"`
	Duration   int     `json:"duration_ms,omitempty"`
	Key        string  `json:"key,omitempty"`
	Value      *string `json:"value,omitempty"`
	WaitText   string  `json:"wait_text,omitempty" jsonschema:"Expected visible label after this action"`
	WaitID     string  `json:"wait_id,omitempty"`
	WaitMS     int     `json:"wait_ms,omitempty" jsonschema:"Default 2000 ms. Total budget 10000 ms."`
}

// Region uses physical display pixels with exclusive right and bottom edges.
type Region struct {
	Left   int `json:"left"`
	Top    int `json:"top"`
	Right  int `json:"right"`
	Bottom int `json:"bottom"`
}

type Flow struct {
	Screenshot bool    `json:"screenshot,omitempty" jsonschema:"Return a fresh JPEG with the final step, including a same-window wait timeout."`
	WaitRegion *Region `json:"wait_region,omitempty" jsonschema:"One tap only. Compare this physical rectangle before and after. Returns a full JPEG. Verify its content before continuing."`
	Device     string  `json:"device_id"`
	Package    string  `json:"package"`
	Window     *int    `json:"window_id"`
	State      string  `json:"state" jsonschema:"Exact state from ui.observe"`
	Steps      []Step  `json:"steps" jsonschema:"1 to 4 steps. Intermediate steps need wait_text or wait_id. Stop on any failed check."`
}

var nodeRef = regexp.MustCompile(`^(0|[1-9][0-9]{0,2}):[a-f0-9]{64}$`)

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
		Ref: s.Ref, Class: s.Class, Editable: s.Editable, Focused: s.Focused, DynamicRef: s.DynamicRef, WaitGone: s.WaitGone,
		Text: s.Text, Resource: s.Resource, Value: s.Value, WaitText: s.WaitText, WaitID: s.WaitID, WaitMS: s.WaitMS}}
}

func (f Flow) Validate() error {
	if len(f.Steps) < 1 || len(f.Steps) > 4 || !validState(f.State) {
		return errors.New("flow requires an observed state and 1..4 steps")
	}
	if r := f.WaitRegion; r != nil {
		if f.Screenshot || f.Steps[0].DynamicRef != "" || len(f.Steps) != 1 || f.Steps[0].Op != "tap" ||
			(f.Steps[0].WaitMS != 0 && f.Steps[0].WaitMS < 300) || f.Steps[0].WaitText != "" || f.Steps[0].WaitID != "" ||
			r.Left < -32768 || r.Top < -32768 || r.Left > 32752 || r.Top > 32752 ||
			r.Right > 32768 || r.Bottom > 32768 || r.Right < r.Left+16 || r.Bottom < r.Top+16 {
			return errors.New("wait_region requires one tap, wait_ms >= 300 or default, no text/id wait and a physical rectangle at least 16x16")
		}
	}
	total := 0
	for i, step := range f.Steps {
		if step.Op != "tap" && step.Op != "input" && step.Op != "swipe" && step.Op != "key" {
			return errors.New("unknown action")
		}
		if i > 0 && step.DynamicRef != "" {
			return errors.New("dynamic_ref only applies to the first observed state")
		}
		if len(f.Steps) > 1 && !step.command(f).hasSelector() {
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
func runFlow(ctx context.Context, f Flow, call bridgeCall) ([]byte, []byte, error) {
	if err := f.Validate(); err != nil {
		return nil, nil, err
	}
	start := time.Now()
	var image []byte
	var waits []int64
	times := make([]int64, 0, len(f.Steps))
	report := func(step int, status, reason string, result json.RawMessage) ([]byte, []byte, error) {
		meta, err := json.Marshal(struct {
			Completed int             `json:"completed"`
			Status    string          `json:"status"`
			Error     string          `json:"error,omitempty"`
			Waits     []int64         `json:"wait_ms"`
			Times     []int64         `json:"step_ms"`
			Elapsed   int64           `json:"elapsed_ms"`
			Last      json.RawMessage `json:"observation,omitempty"`
		}{step, status, reason, waits, times, time.Since(start).Milliseconds(), result})
		return meta, image, err
	}
	state := f.State
	for i, step := range f.Steps {
		if ctx.Err() != nil {
			return report(i, "stopped", "CANCELLED", nil)
		}
		cmd := step.command(f)
		cmd.Screenshot = f.Screenshot && i == len(f.Steps)-1
		data, err := json.Marshal(struct {
			Command
			Expected string `json:"expected_state"`
		}{cmd, state})
		if err != nil || len(data) > 32768 {
			return report(i, "stopped", "INVALID_STEP", nil)
		}
		begin := time.Now()
		meta, img, err := call(ctx, cmd, data)
		times = append(times, time.Since(begin).Milliseconds())
		var r struct {
			Package  string `json:"package"`
			Window   *int   `json:"window_id"`
			State    string `json:"state"`
			Error    string `json:"error"`
			Accepted bool   `json:"action_accepted"`
			Matched  bool   `json:"matched"`
			Wait     int64  `json:"wait_ms"`
		}
		if err != nil || json.Unmarshal(meta, &r) != nil {
			return report(i, "unknown", "BRIDGE_INTERRUPTED", nil)
		}
		waits = append(waits, r.Wait)
		sameWindow := r.Package == f.Package && r.Window != nil && *r.Window == *f.Window
		if cmd.Screenshot && sameWindow && r.Accepted && r.Error == "WAIT_TIMEOUT" {
			image = img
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
			!sameWindow {
			return report(i, "unknown", "UNVERIFIED_STEP", nil)
		}
		state = r.State
		if i == len(f.Steps)-1 {
			if cmd.Screenshot {
				image = img
			}
			return report(i+1, "completed", "", meta)
		}
	}
	panic("empty flow passed validation")
}
