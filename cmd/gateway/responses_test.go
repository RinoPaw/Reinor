package main

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/RinoPaw/Reinor/internal/events"
	"github.com/RinoPaw/Reinor/internal/operation"
	"github.com/RinoPaw/Reinor/internal/task"
	"github.com/RinoPaw/Reinor/internal/upgrade"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestResponseContracts(t *testing.T) {
	t.Setenv("REINOR_SUPERVISED_DIR", "")
	h := newHub()
	m := mcp.NewServer(&mcp.Implementation{Name: "contracts", Version: "1"}, nil)
	r := operation.New(false, h.operationAvailability)
	if err := r.EnableJournal(m, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	registerDeviceTools(m, h, r)
	registerExecuteTool(m, h, r)
	registerUI(m, h, r)
	registerHealth(m, h, r)
	registerUpgrade(m, h, r)
	registerInteraction(m, h, r)
	registerInventory(m, h, r)
	registerRollout(m, h, r)
	registerJoinTools(m, &joinStore{}, h, r)
	registerFileTools(m, h, r)
	registerV2Tools(m, &v2Manager{}, r)
	registerTaskTools(m, h, &task.Store{}, r)
	store, err := events.Open(t.TempDir() + "/events.json")
	if err != nil {
		t.Fatal(err)
	}
	registerEventOperations(m, r, events.NewDispatcher(store))
	r.Install(m)
	index := r.Discover(operation.DiscoverArgs{})
	if len(index) != 60 {
		t.Fatalf("review coverage for %d operations", len(index))
	}
	for _, item := range index {
		d := r.Discover(operation.DiscoverArgs{Operation: item.Name})[0]
		if d.OutputSchema == nil || d.Errors["OUTPUT_MISMATCH"] == "" || d.InputSchema == nil || d.Execution == nil || d.Revision != item.Revision {
			t.Fatal(item.Name)
		}
		if item.Errors != nil || item.OutputSchema != nil {
			t.Fatal("compact index", item.Name)
		}
		schema, err := d.OutputSchema.Resolve(nil)
		if err != nil {
			t.Fatal(item.Name, err)
		}
		if schema.Validate("arbitrary text") == nil {
			t.Fatal("unconstrained result", item.Name)
		}
	}
	// Exercise both a real MCP call and the published JSON, including nullable fields.
	h.known["fixture"] = "linux"
	h.stats["fixture"] = &connectionStats{}
	server := httptest.NewServer(newMCPHandler(m))
	defer server.Close()
	url := server.URL + "/mcp"
	for _, name := range []string{"device.list", "device.inspect", "device.events", "task.list", "enrollment.list", "file.list_transfers", "event.deliveries"} {
		catalog := testJoinMCP(t, url, "discover", map[string]any{"operation": name})
		def := catalog["operations"].([]any)[0].(map[string]any)
		if def["output_schema"] == nil || def["errors"] == nil {
			t.Fatal(name, def)
		}
		args := map[string]any{}
		if name == "device.inspect" {
			args["device_id"] = "fixture"
		}
		got := testMCPBody[any](t, url, "query", map[string]any{"operation": name, "revision": def["revision"], "arguments": args})
		d := r.Discover(operation.DiscoverArgs{Operation: name})[0]
		s, _ := d.OutputSchema.Resolve(nil)
		if err := s.Validate(got); err != nil {
			t.Fatal(name, err)
		}
	}
	for _, tc := range []struct {
		name   string
		sample any
	}{
		{"device.capabilities", map[string]any{"device_id": "fixture", "observed_at": "2026-01-02T03:04:05Z", "capabilities": nil, "providers": map[string]string{"ui.observe": "ready", "browser.tabs": "unknown"}}},
		{"file.inspect", fileDigest{123, "digest"}},
		{"update.apply", map[string]string{"queued": "apply", "release": "sample"}},
		{"update.inspect", upgrade.State{Phase: "idle"}},
		{"task.inspect", task.Record{Status: task.Running}},
		{"browser.select", map[string]any{"duplicate": true, "status": "done", "tab": "t"}},
		{"browser.click", map[string]any{"activated": false, "status": "external_handoff"}},
		{"ui.observe", map[string]any{"package": "app", "window_id": 1, "state": "key", "segment": "abc"}},
		{"ui.observe", map[string]any{"package": "app", "window_id": 1, "state": "key", "segment": map[string]any{"offset": 0, "text": "abc", "text_length": 3, "next_offset": 3, "done": true, "ref": "fixture"}}},
	} {
		d := r.Discover(operation.DiscoverArgs{Operation: tc.name})[0]
		s, _ := d.OutputSchema.Resolve(nil)
		raw, _ := json.Marshal(tc.sample)
		var value any
		if err := json.Unmarshal(raw, &value); err != nil {
			t.Fatal(err)
		}
		if err := s.Validate(value); err != nil {
			t.Fatal(tc.name, err)
		}
	}
}
