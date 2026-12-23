package main

import (
	"context"
	"github.com/RinoPaw/Reinor/internal/capability"
	"github.com/RinoPaw/Reinor/internal/dispatch"
	"github.com/RinoPaw/Reinor/internal/operation"
	"github.com/RinoPaw/Reinor/internal/ui"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"testing"
	"time"
)

func TestUIRegistrationAndSession(t *testing.T) {
	h := newHub()
	m := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	reg := operation.New(false, h.operationAvailability)
	registerUI(m, h, reg)
	registerHealth(m, h, reg)
	a := &agent{id: "phone", temporaryID: "guest", done: make(chan struct{}), pool: dispatch.New(2), capabilities: []capability.Status{{ID: capability.UI, Supported: true, Available: true}}}
	h.register(a)
	defs := reg.Discover(operation.DiscoverArgs{Namespace: "ui", DeviceID: "phone"})
	if len(defs) != 2 {
		t.Fatal(len(defs))
	}
	for _, d := range defs {
		if d.Name != "ui.observe" && d.Name != "ui.act" {
			t.Fatalf("unexpected UI entrypoint %s", d.Name)
		}
		if d.Name == "ui.act" && d.InputSchema.Properties["wait_region"] == nil {
			t.Fatal("missing visual wait in ui.act schema")
		}
		if d.InputSchema.Properties["device_id"] == nil {
			t.Fatalf("missing device_id for %s", d.Name)
		}
		if *d.Available || d.Effect != operation.Action {
			t.Fatal(d)
		}
	}
	if !h.interact(context.Background(), ui.Command{Op: "observe", Request: ui.Request{Device: a.id}}).IsError {
		t.Fatal("temporary UI accepted")
	}
	h.heartbeat(a, 7*time.Millisecond, nil)
	if h.health(a.id)["heartbeat_rtt_ms"] != float64(7) {
		t.Fatal("missing RTT")
	}
	h.remove(a)
	if h.health(a.id)["state"] != "offline" {
		t.Fatal("missing disconnect")
	}
}
