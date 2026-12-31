package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/RinoPaw/Reinor/internal/events"
	"github.com/RinoPaw/Reinor/internal/task"
)

func eventCall(t *testing.T, url, name, kind string, args map[string]any) map[string]any {
	t.Helper()
	disc := testJoinMCP(t, url, "discover", map[string]any{"operation": name})
	defs, ok := disc["operations"].([]any)
	if !ok || len(defs) != 1 {
		t.Fatalf("missing %s: %v", name, disc)
	}
	op := defs[0].(map[string]any)
	return testJoinMCP(t, url, kind, map[string]any{"operation": name, "revision": op["revision"], "arguments": args})
}

func TestExternalEventRoundTrip(t *testing.T) {
	for _, name := range []string{events.ExperimentCompleted, events.AgentMessage} {
		t.Run(name, func(t *testing.T) {
			server, d, cb := eventsTestServer(t)
			url := server.URL + "/mcp"
			params := map[string]any{"name": name, "arguments": map[string]any{"source_id": "producer-a"}, "delivery": map[string]any{"mode": "webhook", "url": cb.server.URL + "/hook", "secret": testSecretValue()}}
			if reply := postRPC(t, url, "events/subscribe", params); reply["error"] != nil {
				t.Fatalf("subscription failed %v", reply)
			}
			args := map[string]any{"name": name, "source_id": "producer-b", "idempotency_key": "run-1"}
			if name == events.AgentMessage {
				args["summary"] = "构建已完成"
			} else {
				args["experiment_id"] = "demo"
				args["status"] = "succeeded"
			}
			publish := func() map[string]any { return eventCall(t, url, "event.publish", "invoke", args) }
			if got := publish(); got["queued"] != float64(0) || got["code"] != "FILTER_MISMATCH" {
				t.Fatalf("filters ignored: %v", got)
			}
			args["source_id"] = "producer-a"
			first := publish()
			if first["queued"] != float64(1) || first["event_id"] == nil {
				t.Fatalf("publish: %v", first)
			}
			if got := publish(); got["queued"] != float64(0) || got["event_id"] != first["event_id"] {
				t.Fatalf("duplicate: %v", got)
			}
			deadline := time.Now().Add(3 * time.Second)
			for len(d.Deliveries()) == 0 && time.Now().Before(deadline) {
				time.Sleep(5 * time.Millisecond)
			}
			resp := eventCall(t, url, "event.deliveries", "query", map[string]any{"event_id": first["event_id"]})
			blob, _ := json.Marshal(resp)
			if !strings.Contains(string(blob), `"status":"delivered"`) || strings.Contains(string(blob), "whsec_") || strings.Contains(string(blob), cb.server.URL) || strings.Contains(string(blob), "构建已完成") {
				t.Fatalf("unexpected receipt: %s", blob)
			}
			var ev events.Event
			if err := json.Unmarshal(cb.last(), &ev); err != nil || ev.ID != first["event_id"] || ev.Name != name || ev.Data["source_id"] != "producer-a" {
				t.Fatalf("bad event: %+v", ev)
			}
			delete(params["delivery"].(map[string]any), "secret")
			if reply := postRPC(t, url, "events/unsubscribe", params); reply["error"] != nil {
				t.Fatal(reply)
			}
			args["idempotency_key"] = "run-2"
			if got := publish(); got["queued"] != float64(0) || got["code"] != "NO_SUBSCRIPTION" || cb.count() != 2 {
				t.Fatalf("unexpected callback: %v hits=%d", got, cb.count())
			}
		})
	}
}

func TestEventProducerValidation(t *testing.T) {
	for _, a := range []publishArgs{
		{Name: events.DeviceOnline}, {Name: events.TaskFailed}, {Name: events.AgentMessage, Summary: "  "}, {Name: events.AgentMessage, Summary: strings.Repeat("字", 201)},
		{Name: events.AgentMessage, Summary: "a\nb"}, {Name: events.ExperimentCompleted, ExperimentID: "abc", Status: "running"},
		{Name: events.ExperimentCompleted, ExperimentID: "abc", Status: "failed", Summary: "unexpected"},
	} {
		a.SourceID = "producer"
		a.Key = "run"
		if _, err := a.event(); err == nil {
			t.Fatalf("invalid producer input accepted: %+v", a)
		}
	}
}

func TestEventExecutionReceipts(t *testing.T) {
	server, d, cb := eventsTestServer(t)
	url := server.URL + "/mcp"
	check := func(name, method string, args map[string]any) map[string]any {
		t.Helper()
		index := testJoinMCP(t, url, "discover", map[string]any{"operation": name})
		def := index["operations"].([]any)[0].(map[string]any)
		raw := postRPC(t, url, "tools/call", map[string]any{"name": method, "arguments": map[string]any{"operation": name, "revision": def["revision"], "arguments": args}})
		return raw["result"].(map[string]any)["structuredContent"].(map[string]any)["execution"].(map[string]any)
	}
	args := map[string]any{"source_id": "sender", "name": events.AgentMessage, "idempotency_key": "run-1", "summary": "ready"}
	if r := check("event.publish", "invoke", args); r["error_code"] != "NO_SUBSCRIPTION" || r["state"] != "rejected" {
		t.Fatal(r)
	}
	params := map[string]any{"name": events.AgentMessage, "arguments": map[string]any{"source_id": "sender"}, "delivery": map[string]any{"mode": "webhook", "url": cb.server.URL + "/hook", "secret": testSecretValue()}}
	if reply := postRPC(t, url, "events/subscribe", params); reply["error"] != nil {
		t.Fatal(reply)
	}
	args["idempotency_key"] = "run-2"
	if r := check("event.publish", "invoke", args); r["state"] != "accepted" || r["recovery"] != "event.deliveries" || r["handle"] == nil {
		t.Fatal(r)
	}
	deadline := time.Now().Add(3 * time.Second)
	for len(d.Deliveries()) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond * 5)
	}
	if len(d.Deliveries()) != 1 {
		t.Fatal("missing callback receipt")
	}
	if reply := postRPC(t, url, "events/list", map[string]any{}); reply["error"] != nil {
		t.Fatal(reply)
	}
	history := eventCall(t, url, "event.deliveries", "query", map[string]any{"event_id": "missing"})
	buf, _ := json.Marshal(history)
	for _, hidden := range []string{"sender", cb.server.URL, testSecretValue(), "callback_url", "secret", "arguments", "ready"} {
		if strings.Contains(string(buf), hidden) {
			t.Fatal("unexpected private field in event diagnostics")
		}
	}
	rpc := history["rpc_since_start"].(map[string]any)
	if rpc["list_calls"] != float64(1) || rpc["subscribe_calls"] != float64(1) || rpc["subscribe_ok"] != float64(1) || len(history["deliveries"].([]any)) != 0 {
		t.Fatal(history)
	}
	found := false
	for _, raw := range history["registrations"].([]any) {
		row := raw.(map[string]any)
		if row["name"] == events.AgentMessage && row["unexpired"] == float64(1) {
			found = true
		}
	}
	if !found {
		t.Fatal(history)
	}
	// A retry may briefly race with releasing the in-flight reservation.
	for {
		r := check("event.publish", "invoke", args)
		if r["evidence"] == "already_delivered" && r["state"] == "succeeded" {
			break
		}
		if r["evidence"] != "in_flight" || time.Now().After(deadline) {
			t.Fatal(r)
		}
		time.Sleep(time.Millisecond)
	}
	args["name"] = events.DeviceOnline
	if r := check("event.publish", "invoke", args); r["state"] != "rejected" || r["error_code"] != "INVALID_EVENT" {
		t.Fatal(r)
	}
	if r := check("event.deliveries", "query", map[string]any{"limit": 101}); r["state"] != "rejected" || r["error_code"] != "INVALID_LIMIT" {
		t.Fatal(r)
	}
}

func TestTaskEventsExcludeUnknownAndCommandOutput(t *testing.T) {
	h := newHub()
	var seen []events.Event
	h.onEvent = func(ev events.Event) { seen = append(seen, ev) }
	r := task.Record{ID: "task-id", DeviceID: "fixture", Stdout: "private-output", Stderr: "private-output", Error: "private-output"}
	var exit int32
	for _, s := range []task.Status{task.Unknown, task.Running, task.Succeeded, task.Failed, task.TimedOut, task.Cancelled} {
		h.emitTaskTerminal(r, s, &exit)
	}
	if len(seen) != 4 || seen[0].Name != events.TaskCompleted {
		t.Fatal(seen)
	}
	for i, ev := range seen {
		raw, err := json.Marshal(ev)
		if err != nil || strings.Contains(string(raw), "private-output") || ev.Data["task_id"] != r.ID || (i > 0 && ev.Name != events.TaskFailed) {
			t.Fatal(ev, err)
		}
	}
}
