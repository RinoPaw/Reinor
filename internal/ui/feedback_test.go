package ui

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/RinoPaw/Reinor/internal/wire"
)

func samplePlan() Flow {
	w := 12
	return Flow{Device: "phone", Package: "app", Window: &w, State: strings.Repeat("a", 64), Steps: []Step{
		{Op: "tap", Text: "Next", WaitText: "Preview"},
		{Op: "tap", Text: "Preview", WaitID: "summary"},
	}}
}

func TestPreflightAllSteps(t *testing.T) {
	for _, change := range []func(*Flow){
		func(f *Flow) { f.State = "stale" },
		func(f *Flow) { f.Window = nil },
		func(f *Flow) { f.Steps = nil },
		func(f *Flow) { f.Steps = append(f.Steps, f.Steps[0], f.Steps[0], f.Steps[0]) },
		func(f *Flow) { f.Steps[1].Text = "" },
		func(f *Flow) { f.Steps[1].Op = "observe" },
		func(f *Flow) { f.Steps[0].WaitText = "" },
		func(f *Flow) { f.Steps[1].WaitMS = 9000 },
		func(f *Flow) { f.Steps[1] = Step{Op: "key", Key: "ENTER"} },
	} {
		f := samplePlan()
		change(&f)
		_, _, err := runFlow(context.Background(), f, nil)
		if err == nil {
			t.Fatal("invalid flow accepted")
		}
	}
}

func TestGuardedUIFeedback(t *testing.T) {
	for _, tc := range []struct {
		name, status        string
		attempts, completed int
	}{
		{"ok", "completed", 2, 2},
		{"stale", "stopped", 1, 0},
		{"wrong-window", "unknown", 1, 0},
		{"unchanged", "unknown", 1, 0},
		{"lost-reply", "unknown", 1, 0},
		{"cancel-after-first", "stopped", 1, 1},
		{"timeout-after-second", "accepted_unconfirmed", 2, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := samplePlan()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			attempts := 0
			state := f.State
			data, _, err := runFlow(ctx, f, func(_ context.Context, c Command, b []byte) ([]byte, []byte, error) {
				var sent struct {
					Expected string `json:"expected_state"`
				}
				if json.Unmarshal(b, &sent) != nil || sent.Expected != state || c.Text != f.Steps[attempts].Text {
					t.Fatalf("wrong guard at step %d", attempts)
				}
				attempts++
				if tc.name != "unchanged" {
					state = strings.Repeat([]string{"b", "c"}[attempts-1], 64)
				}
				reply := map[string]any{"package": f.Package, "window_id": 12, "action_accepted": true, "matched": true, "state": state}
				switch tc.name {
				case "stale":
					return []byte(`{"error":"STALE_STATE"}`), nil, nil
				case "wrong-window":
					reply["window_id"] = 20
				case "lost-reply":
					return nil, nil, errors.New("EOF")
				case "cancel-after-first":
					cancel()
				case "timeout-after-second":
					if attempts == 2 {
						return []byte(`{"error":"WAIT_TIMEOUT","action_accepted":true}`), nil, nil
					}
				}
				res, err := json.Marshal(reply)
				return res, nil, err
			})
			var got struct {
				Status    string
				Completed int
			}
			if err != nil || json.Unmarshal(data, &got) != nil || attempts != tc.attempts || got.Status != tc.status || got.Completed != tc.completed {
				t.Fatalf("attempts=%d report=%s err=%v", attempts, data, err)
			}
		})
	}
}

func TestObserveAndSingleGesture(t *testing.T) {
	f := samplePlan()
	o := Observe{Capture: Capture{Device: f.Device}, Since: f.State, WaitMS: 50}
	if err := o.Command("observe").Validate(); err != nil {
		t.Fatal(err)
	}
	o.Since = ""
	if o.Command("observe").Validate() == nil {
		t.Fatal("unconditional sleep")
	}
	x := 4
	for _, step := range []Step{{Op: "tap", X: &x, Y: &x}, {Op: "swipe", X: &x, Y: &x, ToX: &x, ToY: &x}, {Op: "key", Key: "BACK"}} {
		f.Steps = []Step{step}
		if err := f.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	legacy := wire.Envelope{Data: []byte(`{"device_id":"phone","op":"tap","package":"app","window_id":12,"text":"Next"}`)}
	if got := new(Bridge).Handle(context.Background(), legacy, "phone"); got.Error != "invalid UI request" {
		t.Fatal("unversioned tap reached bridge")
	}
}
