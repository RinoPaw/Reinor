package ui

import (
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/RinoPaw/Reinor/internal/capability"
)

// ui.v3 routes guarded foreground requests. The finer entries are independent
// observations; no startup screenshot, accessibility connection or test tap.
const (
	VisualFeedback = "ui.visual.v1"
	observeID      = "ui.observe"
	captureID      = "ui.capture"
	inputID        = "ui.input"
	injectID       = "ui.inject"
)

// Shell commands such as input tap never pass through these backends.
var backends = map[string]string{
	observeID: "UiAutomation.getRootInActiveWindow",
	captureID: "UiAutomation.takeScreenshot",
	inputID:   "AccessibilityNodeInfo.performAction",
	injectID:  "UiAutomation.injectInputEvent",
}

type observations struct {
	mu      sync.Mutex
	results map[string]capability.Status
}

func (o *observations) statuses(uid int, launcher bool, dump string) []capability.Status {
	base := ""
	if uid != 2000 {
		base = "SHELL_UID_REQUIRED"
	} else if !launcher {
		base = "APP_PROCESS_UNAVAILABLE"
	}
	granted := map[string]bool{}
	for _, line := range strings.Split(dump, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), ": granted=")
		if ok && strings.HasPrefix(k, "android.permission.") {
			granted[k] = strings.HasPrefix(v, "true")
		}
	}
	reason := func(perm string) string {
		if base != "" {
			return base
		}
		ok, found := granted["android.permission."+perm]
		if !found {
			return "PERMISSION_UNKNOWN"
		}
		if !ok {
			return perm + "_DENIED"
		}
		return ""
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	status := func(id, why string) capability.Status {
		if got, known := o.results[id]; known && base == "" {
			return got
		}
		st := capability.Status{ID: id, Supported: true, Available: why == "", Reason: why}
		if name, ok := backends[id]; ok {
			st.Backend, st.Evidence = name, "estimate"
		}
		return st
	}
	tree := reason("RETRIEVE_WINDOW_CONTENT")
	return []capability.Status{
		status(capability.UI, base),
		status(VisualFeedback, base),
		status(observeID, tree),
		status(captureID, reason("READ_FRAME_BUFFER")),
		status(inputID, tree),
		status(injectID, reason("INJECT_EVENTS")),
	}
}

func operationID(c Command) string {
	switch c.Op {
	case "observe":
		return observeID
	case "capture":
		return captureID
	case "tap":
		if c.X == nil {
			return inputID
		}
	case "input":
		return inputID
	}
	return injectID
}

// Never retain user content. A transient missing window or stale selector
// is not a permission denial. A later successful call clears a denial.
func (o *observations) record(c Command, meta []byte) {
	var r struct {
		CaptureError string `json:"screenshot_error"`
		ImageWidth   int    `json:"width"`
		Error        string `json:"error"`
		Accepted     bool   `json:"action_accepted"`
	}
	if json.Unmarshal(meta, &r) != nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.results == nil {
		o.results = make(map[string]capability.Status)
	}
	set := func(id, code string) {
		if backend, ok := backends[id]; ok {
			o.results[id] = capability.Status{ID: id, Supported: true, Available: code == "", Reason: code, Backend: backend, Evidence: "observed", VerifiedAt: time.Now().UTC().Format(time.RFC3339Nano)}
		}
	}
	if r.Accepted {
		set(operationID(c), "")
	}
	switch r.Error {
	case "CAPTURE_DENIED":
		set(captureID, r.Error)
	case "INJECTION_DENIED":
		set(injectID, r.Error)
	case "NODE_ACTION_DENIED":
		set(inputID, r.Error)
	case "WINDOW_ACCESS_DENIED":
		set(observeID, r.Error)
	case "":
		if c.Op == "observe" || c.Op == "capture" {
			set(operationID(c), "")
		}
	}
	if c.Screenshot && r.ImageWidth > 0 && (r.Error == "" || r.Error == "WAIT_TIMEOUT") {
		set(captureID, "")
	}
	if r.CaptureError == "CAPTURE_DENIED" {
		set(captureID, r.CaptureError)
	}
}

// Only measured UI features travel with a reply. No extra dumpsys or round trip.
func (o *observations) measurements() []byte {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.results) == 0 {
		return nil
	}
	var changed []capability.Status
	for _, st := range o.results {
		changed = append(changed, st)
	}
	data, _ := capability.Encode(changed)
	return data
}

// MergeMeasurements returns a copy. A late result must never replace newer
// evidence or add a feature the connection did not advertise.
func MergeMeasurements(current, updates []capability.Status) []capability.Status {
	merged := append([]capability.Status(nil), current...)
	for i, old := range merged {
		backend, ok := backends[old.ID]
		if !ok || !old.Supported {
			continue
		}
		next, ok := capability.Find(updates, old.ID)
		if !ok || !next.Supported || next.Backend != backend || next.Evidence != "observed" {
			continue
		}
		when, err := time.Parse(time.RFC3339Nano, next.VerifiedAt)
		prev, _ := time.Parse(time.RFC3339Nano, old.VerifiedAt)
		if err == nil && when.After(prev) {
			merged[i] = next
		}
	}
	return merged
}
