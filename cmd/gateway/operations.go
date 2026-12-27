package main

import (
	"github.com/RinoPaw/Reinor/internal/capability"
	"github.com/RinoPaw/Reinor/internal/operation"
	"strings"
)

func (h *hub) operationAvailability(d *operation.Definition, device string) (bool, string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	a := h.agents[device]
	if a == nil || a.revoked {
		return false, "device offline"
	}
	for _, requirement := range d.Requires {
		switch requirement {
		case "online":
		case "permanent":
			if a.temporaryID != "" {
				return false, "permanent device required"
			}
		case "screen.capture", capability.UI:
			desktop, p := uiRoute(a.capabilities, requirement == "screen.capture")
			if p != nil {
				d.Details = p
				return false, p.Message
			}
			if !desktop {
				var features []capability.Status
				for _, st := range a.capabilities {
					if strings.HasPrefix(st.ID, "ui.") && st.Backend != "" {
						features = append(features, st)
					}
				}
				if len(features) != 0 {
					d.Details = map[string]any{"ui_features": features}
				}
			}
		case "file-v1":
			if !a.fileTransfer {
				return false, "file-v1 unavailable"
			}
		default:
			c, ok := capability.Find(a.capabilities, requirement)
			if !ok || !c.Supported || !c.Available {
				return false, requirement + " unavailable"
			}
		}
	}
	return true, ""
}
