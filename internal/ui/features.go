package ui

import (
	"encoding/json"
	"strings"
	"sync"

	"github.com/RinoPaw/Reinor/internal/capability"
)

// ui.v2 routes guarded foreground requests. The finer entries are independent
// observations; no startup screenshot, accessibility connection or test tap.
const (
	VisualFeedback = "ui.visual.v1"
	observeID      = "ui.observe"
	captureID      = "ui.capture"
	inputID        = "ui.input"
	injectID       = "ui.inject"
)

type observations struct {
	mu      sync.Mutex
	results map[string]string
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
		if code, known := o.results[id]; known && base == "" {
			why = code
		}
		return capability.Status{ID: id, Supported: true, Available: why == "", Reason: why}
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
		Error    string `json:"error"`
		Accepted bool   `json:"action_accepted"`
	}
	if json.Unmarshal(meta, &r) != nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.results == nil {
		o.results = make(map[string]string)
	}
	switch r.Error {
	case "CAPTURE_DENIED":
		o.results[captureID] = r.Error
	case "INJECTION_DENIED":
		o.results[injectID] = r.Error
	case "NODE_ACTION_DENIED":
		o.results[inputID] = r.Error
	case "WINDOW_ACCESS_DENIED":
		o.results[observeID] = r.Error
	case "":
		o.results[operationID(c)] = ""
		if c.Screenshot {
			o.results[captureID] = ""
		}
	default:
		if r.Accepted {
			o.results[operationID(c)] = ""
		}
	}
}
