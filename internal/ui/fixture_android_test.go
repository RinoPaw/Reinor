package ui

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/RinoPaw/Reinor/internal/wire"
)

func fixture(t *testing.T) (func(Command) map[string]any, *[]byte) {
	if os.Getenv("REINOR_FIXTURE") != "1" {
		t.Skip("requires the disposable Android fixture")
	}
	var b Bridge
	t.Cleanup(b.Close)
	var photo []byte
	send := func(c Command) map[string]any {
		t.Helper()
		data, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		r := b.Handle(context.Background(), wire.Envelope{Data: data}, "phone")
		photo = r.Data
		var result map[string]any
		if r.Error != "" || json.Unmarshal(r.Stdout, &result) != nil {
			t.Fatalf("bridge error %s", r.Error)
		}
		return result
	}
	return send, &photo
}

const fixturePackage = "dev.reinor.fixture"

// Activity launch and accessibility readiness are separate on a cold emulator.
// Poll only the initial observation. No action ever passes through this loop.
func fixtureReady(t *testing.T, send func(Command) map[string]any, label string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(12 * time.Second)
	watch := Observe{Capture: Capture{Device: "phone", Package: fixturePackage}, WaitText: label, WaitMS: 700}
	for {
		page := send(watch.Command("observe"))
		switch page["error"] {
		case nil:
			if page["nodes"] != nil {
				// A cold activity can expose labels during the launch animation.
				quiet := Observe{Capture: watch.Capture, Since: page["state"].(string), WaitMS: 400}
				if send(quiet.Command("observe"))["unchanged"] == true {
					return page
				}
			}
		case "WAIT_TIMEOUT", "NO_ACTIVE_WINDOW", "FOREGROUND_CHANGED":
		default:
			t.Fatalf("fixture startup: %v", page["error"])
		}
		if time.Now().After(deadline) {
			t.Fatalf("fixture never ready: %v", page["error"])
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func TestAndroidFeedback(t *testing.T) {
	send, photo := fixture(t)
	defer func() {
		if t.Failed() {
			fixtureStructure(t, send)
		}
	}()
	const pkg = fixturePackage
	watch := Observe{Capture: Capture{Device: "phone", Package: pkg}}
	initial := fixtureReady(t, send, "Next")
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
		t.Fatalf("stale action error: %v, completed: %v", got["error"], got["completed"])
	}
	f.State = watch.Since
	got := send(act)
	if got["status"] != "completed" || got["completed"] != float64(2) {
		t.Fatalf("two-step plan error: %v, completed: %v", got["error"], got["completed"])
	}
	t.Logf("two verified taps in %v ms, steps %v", got["elapsed_ms"], got["step_ms"])
	if replay := send(act); replay["error"] != "STALE_STATE" {
		t.Fatal("old plan not rejected")
	}
	f.State = got["observation"].(map[string]any)["state"].(string)
	f.Steps[0].WaitMS = 200
	if timeout := send(act); timeout["status"] != "accepted_unconfirmed" || timeout["completed"] != float64(0) {
		t.Fatalf("timeout code: %v, completed: %v", timeout["error"], timeout["completed"])
	}

	observe := Observe{Capture: Capture{Device: "phone", Package: pkg}}
	node := func(tree map[string]any, label string) map[string]any {
		t.Helper()
		nodes, _ := tree["nodes"].([]any)
		for _, v := range nodes {
			n := v.(map[string]any)
			if n["text"] == label {
				return n
			}
		}
		t.Fatalf("missing fixture label, error %v", tree["error"])
		return nil
	}
	base := send(observe.Command("observe"))
	f.State = base["state"].(string)
	oldRef := node(base, "01:25")["ref"].(string)
	target := node(base, "Advance")["ref"].(string)
	f.Steps = []Step{{Op: "tap", Text: "Tick", WaitText: "01:24"}}
	if tick := send(act); tick["status"] != "completed" {
		t.Fatalf("clock fixture: %v", tick["error"])
	}
	// Replay the original observation, with exactly one unrelated text change.
	f.Steps = []Step{{Op: "tap", Ref: target, WaitGone: "Old title", WaitText: "Advance", WaitMS: 4000}}
	stale := send(act)
	if stale["error"] != "STALE_STATE" || stale["completed"] != float64(0) {
		t.Fatal("unguarded drift")
	}
	node(stale["observation"].(map[string]any), "01:24")
	f.Steps[0].DynamicRef = oldRef
	f.Screenshot = true
	page := send(act)
	if page["status"] != "completed" || len(*photo) < 2 || (*photo)[0] != 255 || (*photo)[1] != 216 {
		t.Fatalf("page action: %v", page["error"])
	}
	last := page["observation"].(map[string]any)
	node(last, "New title")
	if last["revalidated"] != true || last["physical_width"] == nil || page["elapsed_ms"].(float64) < 800 {
		t.Fatal("premature page match")
	}
	t.Logf("delayed page confirmed in %v ms, wait %v ms, JPEG %d bytes", page["elapsed_ms"], last["wait_ms"], len(*photo))
	// Require a stable foreground window after the screenshot, then submit
	// the original stale observation and verify the click counter independently.
	fixtureReady(t, send, "New title")
	again := send(act)
	rejected, _ := again["observation"].(map[string]any)
	t.Logf("old page: error %v, completed %v, accepted %v, JPEG %d bytes", again["error"], again["completed"], rejected["action_accepted"] == true, len(*photo))
	if again["error"] != "STALE_STATE" || again["completed"] != float64(0) || rejected["action_accepted"] == true || len(*photo) != 0 {
		t.Fatal("old page did not stop before dispatch")
	}
	node(rejected, "New title")
	current := fixtureReady(t, send, "New title")
	node(current, "01:24")
	f.State = current["state"].(string)
	f.Screenshot = false
	value := strings.Repeat("中", 255) + "🧭\n" + strings.Repeat("∑x²", 25) + "尾"
	f.Steps = []Step{{Op: "input", Editable: true, Focused: true, Class: "android.widget.EditText", Value: &value}}
	typed := send(act)
	if typed["status"] != "completed" {
		t.Fatalf("focused editor: %v", typed["error"])
	}
	n := node(typed["observation"].(map[string]any), string([]rune(value)[:256]))
	if n["text_truncated"] != true || n["text_length"] != float64(len([]rune(value))) {
		t.Fatal("wrong preview length")
	}
	observe.ReadRef = n["ref"].(string)
	observe.Offset = 255
	observe.Limit = 17
	var tail string
	for i := 0; i < 10; i++ {
		reply := send(observe.Command("observe"))
		seg, ok := reply["segment"].(map[string]any)
		if !ok || reply["nodes"] != nil {
			t.Fatalf("segment error: %v", reply["error"])
		}
		tail += seg["text"].(string)
		observe.Offset = int(seg["next_offset"].(float64))
		if seg["done"] == true {
			break
		}
	}
	if tail != string([]rune(value)[255:]) {
		t.Fatal("wrong Unicode tail")
	}
	// An edit beyond the preview must invalidate both the ref and the page.
	f.State = typed["observation"].(map[string]any)["state"].(string)
	value = strings.TrimSuffix(value, "尾") + "终"
	if changed := send(act); changed["status"] != "completed" {
		t.Fatalf("tail edit: %v", changed["error"])
	}
	if seg := send(observe.Command("observe")); seg["error"] != "STALE_REF" || seg["segment"] != nil {
		t.Fatal("stale text read")
	}
	if replay := send(act); replay["error"] != "STALE_STATE" {
		t.Fatal("tail edit did not change state")
	}
}

// Log only class, flags and matches against public test labels. Never dump
// arbitrary text, node references or screen pixels to the CI log.
func fixtureStructure(t *testing.T, send func(Command) map[string]any) {
	t.Helper()
	r := send((Observe{Capture: Capture{Device: "phone", Package: fixturePackage}}).Command("observe"))
	nodes, _ := r["nodes"].([]any)
	t.Logf("fixture nodes: %d, observation error: %v", len(nodes), r["error"])
	for _, raw := range nodes {
		n := raw.(map[string]any)
		var labels []string
		for _, k := range []string{"text", "description"} {
			v, _ := n[k].(string)
			switch strings.TrimSpace(v) {
			case "Choose", "Advance", "First page", "Second page", "Page 1", "Page 2", "Selected", "Next", "Old title", "New title", "Tick", "Duplicate":
				labels = append(labels, k+"="+strings.TrimSpace(v))
				if v != strings.TrimSpace(v) {
					labels = append(labels, "has-whitespace")
				}
			}
		}
		t.Logf("class %v clickable %v length %v matches %v", n["class"], n["clickable"], n["text_length"], labels)
	}
}

func TestAndroidWebForm(t *testing.T) {
	send, photo := fixture(t)
	defer func() {
		if t.Failed() {
			fixtureStructure(t, send)
		}
	}()
	base := fixtureReady(t, send, "Choose")
	w := int(base["window_id"].(float64))
	flow := Flow{Device: "phone", Package: fixturePackage, Window: &w, State: base["state"].(string), Screenshot: true}
	act := Command{Request: Request{Device: flow.Device}, Op: "act", Plan: &flow}
	// Never treat an unavailable label as evidence that it disappeared.
	flow.Steps = []Step{{Op: "tap", Text: "Advance", WaitGone: "Missing title", WaitText: "Page 2"}}
	if got := send(act); got["error"] != "OLD_LABEL_NOT_FOUND" || got["completed"] != float64(0) || len(*photo) != 0 {
		t.Fatalf("missing title guard: %v, completed %v", got["error"], got["completed"])
	}
	// Chromium can omit plain headings. Confirm the changing page navigation
	// control while the Advance button remains in place on both pages.
	flow.Steps = []Step{
		{Op: "tap", Text: "Choose", WaitGone: "Choose", WaitText: "Selected", WaitMS: 4000},
		{Op: "tap", Text: "Advance", WaitGone: "Page 1", WaitText: "Page 2", WaitMS: 4000},
	}
	r := send(act)
	if r["status"] != "completed" || r["completed"] != float64(2) || len(*photo) == 0 {
		t.Fatalf("WebView steps: %v, status: %v, error: %v", r["completed"], r["status"], r["error"])
	}
	t.Logf("WebView form confirmed in %v ms, steps %v, waits %v, JPEG %d bytes", r["elapsed_ms"], r["step_ms"], r["wait_ms"], len(*photo))
}
