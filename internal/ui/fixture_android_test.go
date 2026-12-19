package ui

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/RinoPaw/Reinor/internal/wire"
)

func TestAndroidFeedback(t *testing.T) {
	if os.Getenv("REINOR_FIXTURE") != "1" {
		t.Skip("requires the disposable Android fixture")
	}
	var b Bridge
	defer b.Close()
	const pkg = "dev.reinor.fixture"
	send := func(c Command) map[string]any {
		t.Helper()
		data, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		r := b.Handle(context.Background(), wire.Envelope{Data: data}, "phone")
		var result map[string]any
		if r.Error != "" || json.Unmarshal(r.Stdout, &result) != nil {
			t.Fatalf("bridge error %s", r.Error)
		}
		return result
	}
	watch := Observe{Capture: Capture{Device: "phone", Package: pkg}}
	initial := send(watch.Command("observe"))
	if initial["error"] != nil || initial["nodes"] == nil {
		t.Fatal(initial["error"])
	}
	watch.Since = initial["state"].(string)
	watch.WaitMS = 120
	quiet := send(watch.Command("observe"))
	if quiet["unchanged"] != true || quiet["nodes"] != nil {
		t.Fatal("unchanged screen returned nodes")
	}
	w := int(initial["window_id"].(float64))
	f := Flow{Device: "phone", Package: pkg, Window: &w, State: strings.Repeat("0", 64), Steps: []Step{
		{Op: "tap", Text: "Next", WaitText: "One"},
		{Op: "tap", Text: "Next", WaitText: "Two"},
	}}
	act := Command{Request: Request{Device: "phone"}, Op: "act", Plan: &f}
	if got := send(act); got["error"] != "STALE_STATE" || got["completed"] != float64(0) {
		t.Fatalf("stale action: %v", got)
	}
	f.State = watch.Since
	got := send(act)
	if got["status"] != "completed" || got["completed"] != float64(2) {
		t.Fatalf("two-step plan: %v", got)
	}
	t.Logf("two verified taps in %v ms, steps %v", got["elapsed_ms"], got["step_ms"])
	if replay := send(act); replay["error"] != "STALE_STATE" {
		t.Fatal("old plan not rejected")
	}
	f.State = got["observation"].(map[string]any)["state"].(string)
	f.Steps[0].WaitMS = 200
	if timeout := send(act); timeout["status"] != "accepted_unconfirmed" || timeout["completed"] != float64(0) {
		t.Fatalf("timeout: %v", timeout)
	}
}
