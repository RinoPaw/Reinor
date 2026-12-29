package main

import (
	"strconv"
	"strings"

	"github.com/RinoPaw/Reinor/internal/capability"
	"github.com/RinoPaw/Reinor/internal/ui"
)

// The protocol controls routing. Fine-grained Android permissions remain
// advisory so that a later real operation can demonstrate recovery.
type uiProblem struct {
	Code       string   `json:"code"`
	Message    string   `json:"error"`
	Required   string   `json:"required,omitempty"`
	Advertised []string `json:"advertised,omitempty"`
	Hint       string   `json:"hint,omitempty"`
}

func uiProtocol(statuses []capability.Status) *uiProblem {
	if st, ok := capability.Find(statuses, capability.UI); ok {
		if st.Available {
			return nil
		}
		reason := st.Reason
		if reason == "" {
			reason = "UI_UNAVAILABLE"
		}
		return &uiProblem{Code: reason, Message: capability.UI + " unavailable (" + reason + ")"}
	}
	var versions []string
	for _, st := range statuses {
		if ver, ok := strings.CutPrefix(st.ID, "ui.v"); ok {
			if _, err := strconv.ParseUint(ver, 10, 32); err == nil {
				versions = append(versions, st.ID)
			}
		}
	}
	if len(versions) == 0 {
		return &uiProblem{Code: "UI_UNSUPPORTED", Message: "No foreground UI protocol on this device", Required: capability.UI}
	}
	return &uiProblem{Code: "UI_PROTOCOL_MISMATCH", Required: capability.UI, Advertised: versions,
		Message: "UI_PROTOCOL_MISMATCH: required " + capability.UI + ", advertised " + strings.Join(versions, ", "),
		Hint:    "Update the Android Agent and Gateway together, reconnect and rediscover."}
}

func uiRoute(statuses []capability.Status, allowDesktop bool) (desktop bool, problem *uiProblem) {
	// Whole-screen capture must retain virtual desktop geometry even
	// when the foreground UI provider also offers a window snapshot.
	if allowDesktop {
		if d, ok := capability.Find(statuses, capability.DesktopCapture); ok && d.Supported {
			if d.Available {
				return true, nil
			}
			return false, &uiProblem{Code: d.Reason, Message: "Desktop capture unavailable (" + d.Reason + ")"}
		}
	}
	p := uiProtocol(statuses)
	if allowDesktop && p != nil && p.Code == "UI_UNSUPPORTED" {
		if d, ok := capability.Find(statuses, capability.DesktopCapture); ok && d.Reason != "" {
			return false, &uiProblem{Code: d.Reason, Message: "Desktop capture unavailable (" + d.Reason + ")"}
		}
	}
	return false, p
}

func putCapabilities(out map[string]any, raw []capability.Status) {
	caps := append([]capability.Status(nil), raw...)
	out["capabilities"] = caps
	if p := uiProtocol(raw); p != nil {
		for i, st := range caps {
			if strings.HasPrefix(st.ID, "ui.") && (st.Available || p.Code == "UI_PROTOCOL_MISMATCH") {
				if out["advertised_capabilities"] == nil {
					out["advertised_capabilities"] = append([]capability.Status(nil), raw...)
					out["ui_problem"] = p
				}
				caps[i].Available = false
				caps[i].Reason = p.Code
			}
		}
	}
}

func (h *hub) updateUIEvidence(a *agent, data []byte) {
	updates, err := capability.Decode(data)
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.agents[a.id] != a || a.revoked {
		return
	}
	a.capabilities = ui.MergeMeasurements(a.capabilities, updates)
}
