package main

import (
	"testing"

	"github.com/RinoPaw/Reinor/internal/operation"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestManagedRegistration(t *testing.T) {
	t.Setenv("REINOR_SUPERVISED_DIR", "")
	for _, dual := range []bool{true, false} {
		h := newHub()
		m := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
		reg := operation.New(dual, h.operationAvailability)
		registerInventory(m, h, reg)
		registerUpgrade(m, h, reg)
		registerRollout(m, h, reg)
		registerInteraction(m, h, reg)
		registerUI(m, h, reg)
		registerHealth(m, h, reg)
		reg.Install(m)
		for _, name := range []string{"device.rename", "device.events", "device.health", "window.manage", "browser.control", "ui.observe", "ui.act", "update.plan", "update.stage", "update.status", "update.apply", "update.rollback", "update.rollout"} {
			defs := reg.Discover(operation.DiscoverArgs{Operation: name})
			if len(defs) != 1 || defs[0].InputSchema == nil || defs[0].Revision == "" {
				t.Fatalf("dual=%t: missing operation definition for %s", dual, name)
			}
			d := defs[0]
			if name == "device.events" || name == "device.health" || name == "update.status" {
				if d.Effect != operation.Read {
					t.Errorf("%s must be a query", name)
				}
			} else if d.Effect != operation.Action {
				t.Errorf("%s must require invoke", name)
			}
		}
	}
}
