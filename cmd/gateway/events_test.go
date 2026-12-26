package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/RinoPaw/Reinor/internal/dispatch"
	"github.com/RinoPaw/Reinor/internal/events"
	"github.com/RinoPaw/Reinor/internal/operation"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func postRPC(t *testing.T, endpoint, method string, params any) map[string]any {
	t.Helper()
	return postVersionedRPC(t, endpoint, method, params, method == "server/discover")
}
func postVersionedRPC(t *testing.T, endpoint, method string, params any, modern bool) map[string]any {
	t.Helper()
	obj, _ := params.(map[string]any)
	if modern {
		obj["_meta"] = mcp.Meta{mcp.MetaKeyProtocolVersion: "2026-07-28", mcp.MetaKeyClientInfo: map[string]any{"name": "test", "version": "1"}, mcp.MetaKeyClientCapabilities: map[string]any{}}
	}
	raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	req, _ := http.NewRequest("POST", endpoint, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json,text/event-stream")
	if modern {
		req.Header.Set("Mcp-Protocol-Version", "2026-07-28")
		req.Header.Set("Mcp-Method", method)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("RPC %s status %d", method, resp.StatusCode)
	}
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func eventsTestServer(t *testing.T) (*httptest.Server, *events.Dispatcher, *callbackRecorder) {
	t.Helper()
	rec := startCallback(t)
	store, err := events.Open(t.TempDir() + "/events.json")
	if err != nil {
		t.Fatal(err)
	}
	d := events.NewDispatcher(store, events.WithHTTPClient(&http.Client{Timeout: 5 * time.Second}), events.WithSleep(func(time.Duration) {}))
	d.AllowPrivateCallbacks = true
	m := mcp.NewServer(&mcp.Implementation{Name: "test-events", Version: "1"}, &mcp.ServerOptions{
		Capabilities: &mcp.ServerCapabilities{
			Logging: &mcp.LoggingCapabilities{},
		},
	})
	registerEventMethods(m, d)
	reg := operation.New(false, nil)
	registerEventOperations(m, reg, d)
	reg.Install(m)
	mux := http.NewServeMux()
	mux.Handle("/mcp", newMCPHandler(m))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	return server, d, rec
}

type callbackRecorder struct {
	server *httptest.Server
	mu     sync.Mutex
	bodies [][]byte
}

func (r *callbackRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.bodies)
}

func (r *callbackRecorder) last() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.bodies) == 0 {
		return nil
	}
	return r.bodies[len(r.bodies)-1]
}

func testSecretValue() string {
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = byte(i + 1)
	}
	return "whsec_" + base64.StdEncoding.EncodeToString(raw)
}

func TestEventsCapabilities(t *testing.T) {
	server, _, _ := eventsTestServer(t)
	for _, method := range []string{"initialize", "server/discover"} {
		params := map[string]any{}
		if method == "initialize" {
			params = map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "test", "version": "1"}}
		}
		out := postRPC(t, server.URL+"/mcp", method, params)
		res, _ := out["result"].(map[string]any)
		caps, _ := res["capabilities"].(map[string]any)
		if _, ok := caps["events"].(map[string]any); !ok || caps["logging"] == nil {
			t.Fatalf("%s: missing capabilities: %v", method, out)
		}
		if (method == "initialize" && res["serverInfo"] == nil) || (method == "server/discover" && (res["supportedVersions"] == nil || res["resultType"] != "complete")) {
			t.Fatalf("%s: missing server fields: %v", method, out)
		}
	}
}

func TestEventsListAndSubscribeRoundTrip(t *testing.T) {
	server, d, rec := eventsTestServer(t)
	endpoint := server.URL + "/mcp"

	out := postRPC(t, endpoint, "events/list", map[string]any{})
	result, _ := out["result"].(map[string]any)
	listed, _ := result["events"].([]any)
	if len(listed) != 7 {
		t.Fatalf("expected 7 event definitions, got %d: %v", len(listed), out)
	}

	// Bad secret: JSON-RPC -32602.
	bad := postRPC(t, endpoint, "events/subscribe", map[string]any{
		"name":     "device.online",
		"delivery": map[string]any{"mode": "webhook", "url": rec.server.URL + "/hook", "secret": "whsec_short"},
	})
	if errObj, ok := bad["error"].(map[string]any); !ok || errObj["code"] != float64(-32602) {
		t.Fatalf("bad secret must fail with -32602: %v", bad)
	}

	// The loopback callback server is reachable here only because this
	// test dispatcher enables AllowPrivateCallbacks. Production rejects
	// loopback and plain-HTTP callbacks; see internal/events tests.
	sub := postRPC(t, endpoint, "events/subscribe", map[string]any{
		"name":      "device.online",
		"arguments": map[string]any{"device_id": "pc-1"},
		"delivery":  map[string]any{"mode": "webhook", "url": rec.server.URL + "/hook", "secret": testSecretValue()},
	})
	subResult, ok := sub["result"].(map[string]any)
	if !ok {
		t.Fatalf("subscribe failed: %v", sub)
	}
	if subResult["id"] == nil || subResult["id"] == "" {
		t.Fatalf("subscribe returned no id: %v", sub)
	}
	if subResult["refreshBefore"] == nil {
		t.Fatalf("subscribe returned no refreshBefore: %v", sub)
	}
	if got := len(d.Subscriptions()); got != 1 {
		t.Fatalf("expected 1 subscription, got %d", got)
	}
	if rec.count() != 1 {
		t.Fatalf("expected 1 verification call, got %d", rec.count())
	}

	// Unsubscribe is idempotent.
	unsub := postRPC(t, endpoint, "events/unsubscribe", map[string]any{
		"name":      "device.online",
		"arguments": map[string]any{"device_id": "pc-1"},
		"delivery":  map[string]any{"mode": "webhook", "url": rec.server.URL + "/hook"},
	})
	if _, ok := unsub["result"].(map[string]any); !ok {
		t.Fatalf("unsubscribe failed: %v", unsub)
	}
	if got := len(d.Subscriptions()); got != 0 {
		t.Fatalf("unsubscribe left %d subscriptions", got)
	}
	if out := postRPC(t, endpoint, "events/unsubscribe", map[string]any{
		"name":      "device.online",
		"arguments": map[string]any{"device_id": "pc-1"},
		"delivery":  map[string]any{"mode": "webhook", "url": rec.server.URL + "/hook"},
	}); out["error"] != nil {
		t.Fatalf("second unsubscribe must be idempotent: %v", out)
	}
}

func TestHubPublishesDeviceOnlineOffline(t *testing.T) {
	server, d, rec := eventsTestServer(t)
	_ = server
	h := newHub()
	h.onEvent = func(ev events.Event) { d.Publish(t.Context(), ev) }
	// Subscribe before the device connects so the event has somewhere to go.
	ctx := t.Context()
	sub, err := d.Subscribe(ctx, events.SubscribeRequest{Name: events.DeviceOnline, Arguments: map[string]any{"device_id": "pc-1"}, URL: rec.server.URL + "/hook", Secret: testSecretValue()})
	if err != nil {
		t.Fatal(err)
	}
	subOff, err := d.Subscribe(ctx, events.SubscribeRequest{Name: events.DeviceOffline, Arguments: map[string]any{"device_id": "pc-1"}, URL: rec.server.URL + "/hook", Secret: testSecretValue()})
	if err != nil {
		t.Fatal(err)
	}
	_ = sub
	_ = subOff

	a := &agent{id: "pc-1", os: "linux", done: make(chan struct{}), pool: dispatch.New(2)}
	h.register(a)
	deadline := time.Now().Add(5 * time.Second)
	for rec.count() < 3 && time.Now().Before(deadline) { // 2 verifications + 1 online delivery
		time.Sleep(50 * time.Millisecond)
	}
	if rec.count() < 3 {
		t.Fatalf("device.online was not delivered: %d callback hits", rec.count())
	}
	var online map[string]any
	if err := json.Unmarshal(rec.last(), &online); err != nil {
		t.Fatal(err)
	}
	if online["name"] != "device.online" {
		t.Fatalf("unexpected last event: %v", online)
	}

	h.remove(a)
	deadline = time.Now().Add(5 * time.Second)
	for rec.count() < 4 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	for len(d.Deliveries()) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if rec.count() < 4 || len(d.Deliveries()) < 2 {
		t.Fatalf("device.offline was not delivered: %d callback hits", rec.count())
	}
	var offline map[string]any
	if err := json.Unmarshal(rec.last(), &offline); err != nil {
		t.Fatal(err)
	}
	if offline["name"] != "device.offline" {
		t.Fatalf("unexpected last event: %v", offline)
	}
}

func TestParseTunnelEntry(t *testing.T) {
	if got, err := parseTunnelEntry("", "127.0.0.1:18889", nil, "https://mcp.example.com"); err != nil || got != nil {
		t.Fatalf("empty tunnel config must be nil: %v %v", got, err)
	}
	entry, err := parseTunnelEntry(`{"origin":"https://tunnel.internal.example","listen":"127.0.0.1:18891"}`, "127.0.0.1:18889", nil, "https://mcp.example.com")
	if err != nil || entry == nil {
		t.Fatalf("valid tunnel entry rejected: %v", err)
	}
	for _, bad := range []string{
		`{"origin":"https://tunnel.internal.example","listen":"0.0.0.0:18891"}`,
		`{"origin":"https://tunnel.internal.example","listen":"127.0.0.1:18889"}`,
		`{"origin":"https://mcp.example.com","listen":"127.0.0.1:18891"}`,
		`{"origin":"not-an-origin","listen":"127.0.0.1:18891"}`,
		`not json`,
	} {
		if _, err := parseTunnelEntry(bad, "127.0.0.1:18889", nil, "https://mcp.example.com"); err == nil {
			t.Fatalf("bad tunnel entry accepted: %s", bad)
		}
	}
	alts := []alternateEntry{{Origin: "https://alt.example.com", Listen: "127.0.0.1:18890"}}
	if _, err := parseTunnelEntry(`{"origin":"https://alt.example.com","listen":"127.0.0.1:18891"}`, "127.0.0.1:18889", alts, "https://mcp.example.com"); err == nil {
		t.Fatal("tunnel entry duplicating an alternate origin accepted")
	}
}

func startCallback(t *testing.T) *callbackRecorder {
	t.Helper()

	rec := &callbackRecorder{}
	rec.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body bytes.Buffer
		_, _ = body.ReadFrom(r.Body)
		rec.mu.Lock()
		rec.bodies = append(rec.bodies, body.Bytes())
		rec.mu.Unlock()
		var parsed struct {
			Type      string `json:"type"`
			Challenge string `json:"challenge"`
		}
		if json.Unmarshal(body.Bytes(), &parsed) == nil && parsed.Type == "verification" {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"challenge":%q}`, parsed.Challenge)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(rec.server.Close)
	return rec
}

func TestEventListModern(t *testing.T) {
	server, _, _ := eventsTestServer(t)
	reply := postVersionedRPC(t, server.URL+"/mcp", "events/list", map[string]any{}, true)
	res, _ := reply["result"].(map[string]any)
	definitions, _ := res["events"].([]any)
	if len(definitions) != 7 || res["resultType"] != "complete" {
		t.Fatalf("unexpected list: n=%d resultType=%v error=%v", len(definitions), res["resultType"], reply["error"])
	}
}
