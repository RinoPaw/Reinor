package ui

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestContentGuardsAndSegments(t *testing.T) {
	f := samplePlan()
	a, b := "0:"+f.State, "1:"+f.State
	f.Steps = []Step{{Op: "tap", Ref: a, DynamicRef: b, WaitGone: "Old", WaitText: "New"}}
	if err := f.Validate(); err != nil {
		t.Fatal(err)
	}
	x := 0
	for _, step := range []Step{
		{Op: "tap", Ref: "0"},
		{Op: "tap", Ref: a, DynamicRef: a, WaitText: "New"},
		{Op: "tap", Ref: a, DynamicRef: b},
		{Op: "tap", Text: "Tap", DynamicRef: b, WaitText: "New"},
		{Op: "tap", X: &x, Y: &x, DynamicRef: b, WaitText: "New"},
		{Op: "tap", Text: "Tap", WaitGone: "Old"},
		{Op: "tap", Text: "Tap", WaitGone: "Old", WaitText: "Old"},
		{Op: "key", Key: "HOME", Ref: a},
	} {
		f.Steps[0] = step
		if f.Validate() == nil {
			t.Fatalf("accepted %+v", step)
		}
	}
	o := Observe{Capture: Capture{Device: "phone", Package: "pkg"}, ReadRef: a, Offset: 256, Limit: 1024}
	if err := o.Command("observe").Validate(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []func(*Observe){
		func(o *Observe) { o.Package = "" }, func(o *Observe) { o.Limit++ },
		func(o *Observe) { o.Offset = -1 }, func(o *Observe) { o.ReadRef = "" },
		func(o *Observe) { o.Screenshot = true }, func(o *Observe) { o.Since = f.State },
	} {
		v := o
		bad(&v)
		if v.Command("observe").Validate() == nil {
			t.Fatal(v)
		}
	}
}

func TestFinalImageAndNoReplay(t *testing.T) {
	for _, tc := range []struct {
		name, code, status string
		image              bool
		completed          int
	}{
		{"confirmed", "", "completed", true, 2},
		{"timeout", "WAIT_TIMEOUT", "accepted_unconfirmed", true, 1},
		{"window", "WINDOW_CHANGED", "accepted_unconfirmed", false, 1},
		{"stale", "STALE_STATE", "stopped", false, 1},
		{"default", "", "completed", false, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := samplePlan()
			f.Screenshot = tc.name != "default"
			f.Steps[1].WaitGone = "Old title"
			calls := 0
			meta, img, err := runFlow(context.Background(), f, func(_ context.Context, c Command, raw []byte) ([]byte, []byte, error) {
				calls++
				if c.Screenshot != (calls == 2 && f.Screenshot) || calls == 2 && !strings.Contains(string(raw), `"wait_gone":"Old title"`) {
					t.Fatal("invalid step")
				}
				result := map[string]any{"state": strings.Repeat([]string{"b", "c"}[calls-1], 64), "action_accepted": true, "matched": true, "package": "app", "window_id": 12, "wait_ms": 888}
				if calls == 2 && tc.code != "" {
					result["error"] = tc.code
					result["action_accepted"] = tc.code != "STALE_STATE"
				}
				data, _ := json.Marshal(result)
				return data, []byte{255, 216}, nil
			})
			var r struct {
				Status    string
				Completed int
				Waits     []int64 `json:"wait_ms"`
			}
			if err != nil || json.Unmarshal(meta, &r) != nil || calls != 2 || r.Completed != tc.completed || r.Status != tc.status || (len(img) > 0) != tc.image || len(r.Waits) != 2 || r.Waits[1] != 888 {
				t.Fatal(err, string(meta))
			}
		})
	}
}
