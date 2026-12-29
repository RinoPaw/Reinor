package main

import (
	"strings"
	"time"

	"github.com/RinoPaw/Reinor/internal/capability"
	"github.com/RinoPaw/Reinor/internal/dispatch"
	"github.com/RinoPaw/Reinor/internal/execution"
	"github.com/RinoPaw/Reinor/internal/operation"
)

const providerLifetime = 5 * time.Minute

func (h *hub) operationAvailability(device string) operation.Resolve {
	h.mu.Lock()
	defer h.mu.Unlock()
	a := h.agents[device]
	stats := h.stats[device]
	stale := stats != nil && !stats.seen.IsZero() && time.Since(stats.seen) > 30*time.Second
	if a == nil || a.revoked || stale || a.heartbeatFailed || a.temporaryID != "" && !time.Now().Before(a.temporaryExpiresAt) {
		return func(*operation.Definition) (operation.Provider, string) {
			return operation.Unverified, "device offline or stale"
		}
	}
	caps := append([]capability.Status(nil), a.capabilities...)
	temporary, files := a.temporaryID != "", a.fileTransfer
	expired := !a.capObserved.IsZero() && time.Since(a.capObserved) > providerLifetime
	return func(d *operation.Definition) (operation.Provider, string) {
		for _, requirement := range d.Requires {
			switch requirement {
			case "online":
			case "permanent":
				if temporary {
					return operation.Unavailable, "permanent device required"
				}
			case "file-v1":
				if !files {
					return operation.Unsupported, "file-v1 unavailable"
				}
			default:
				if expired {
					return operation.Unverified, "probe device.capabilities to refresh"
				}
				if requirement == capability.UI || requirement == "screen.capture" {
					state, reason := uiAvailability(d, caps, temporary)
					if state != operation.Ready {
						return state, reason
					}
					continue
				}
				c, ok := capability.Find(caps, requirement)
				if !ok || !c.Supported {
					return operation.Unsupported, requirement + " unsupported"
				}
				if !c.Available {
					return operation.Unavailable, c.Reason
				}
			}
		}
		return operation.Ready, ""
	}
}

func uiAvailability(d *operation.Definition, caps []capability.Status, temporary bool) (operation.Provider, string) {
	desktop, p := uiRoute(caps, d.Name == "screen.capture")
	if p != nil {
		d.Details = p
		if p.Code == "UI_UNSUPPORTED" || p.Code == "UI_PROTOCOL_MISMATCH" || p.Code == capability.Unsupported {
			return operation.Unsupported, p.Message
		}
		if st, ok := capability.Find(caps, capability.DesktopCapture); ok && d.Name == "screen.capture" && !st.Supported && p.Code == st.Reason {
			return operation.Unsupported, p.Message
		}
		return operation.Unavailable, p.Message
	}
	if desktop {
		return operation.Ready, ""
	}
	if temporary {
		return operation.Unavailable, "permanent device required"
	}
	feature := map[string]string{"screen.capture": "ui.capture", "ui.observe": "ui.observe", "ui.input": "ui.input", "ui.key": "ui.inject"}[d.Name]
	if st, ok := capability.Find(caps, feature); ok && !st.Available {
		d.Details = st
		if !st.Supported {
			return operation.Unsupported, st.Reason
		}
		return operation.Unavailable, st.Reason
	}
	var features []capability.Status
	for _, st := range caps {
		if strings.HasPrefix(st.ID, "ui.") && st.Backend != "" {
			features = append(features, st)
		}
	}
	if len(features) != 0 {
		d.Details = map[string]any{"ui_features": features}
	}
	return operation.Ready, ""
}

func dispatchPolicy(timeout time.Duration, dedup, recovery string) operation.Policy {
	return operation.Policy{QueueMS: dispatch.QueueWait.Milliseconds(), DispatchMS: timeout.Milliseconds(), Dedup: dedup, Recovery: recovery}
}
func interactionPolicy(dedup, recovery string) operation.Policy {
	p := dispatchPolicy(execution.Dispatch, dedup, recovery)
	p.WorkMS = execution.Interaction.Milliseconds()
	return p
}
