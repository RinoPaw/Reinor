package events

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func testSecret(t *testing.T) string {
	t.Helper()
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = byte(i + 1)
	}
	return "whsec_" + base64.StdEncoding.EncodeToString(raw)
}

func testStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir() + "/events.json")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func testDispatcher(t *testing.T, s *Store) *Dispatcher {
	t.Helper()
	return NewDispatcher(s, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}), WithSleep(func(time.Duration) {}), WithClock(func() time.Time { return time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC) }))
}

// callbackServer records verification and delivery requests. It echoes the
// challenge and returns 200 unless told otherwise.
type callbackServer struct {
	server   *httptest.Server
	mu       sync.Mutex
	posts    []callbackPost
	statuses []int
	secret   []byte
}

type callbackPost struct {
	msgID     string
	signature string
	body      []byte
}

func newCallbackServer(t *testing.T, secret []byte) *callbackServer {
	t.Helper()
	cs := &callbackServer{secret: secret}
	cs.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		cs.mu.Lock()
		cs.posts = append(cs.posts, callbackPost{msgID: r.Header.Get("webhook-id"), signature: r.Header.Get("webhook-signature"), body: body})
		status := http.StatusOK
		if len(cs.statuses) > 0 {
			status = cs.statuses[0]
			cs.statuses = cs.statuses[1:]
		}
		cs.mu.Unlock()
		var parsed struct {
			Type      string `json:"type"`
			Challenge string `json:"challenge"`
		}
		if json.Unmarshal(body, &parsed) == nil && parsed.Type == "verification" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			fmt.Fprintf(w, `{"challenge":%q}`, parsed.Challenge)
			return
		}
		w.WriteHeader(status)
	}))
	return cs
}

func (cs *callbackServer) hits() int {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return len(cs.posts)
}

func (cs *callbackServer) lastBody() []byte {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if len(cs.posts) == 0 {
		return nil
	}
	return cs.posts[len(cs.posts)-1].body
}

func TestDefinitionsWebhookOnly(t *testing.T) {
	defs := SortedDefinitions()
	if len(defs) != 7 {
		t.Fatalf("expected 7 definitions, got %d", len(defs))
	}
	for _, d := range defs {
		if len(d.Delivery) != 1 || d.Delivery[0] != "webhook" {
			t.Fatalf("event %s must offer webhook only: %v", d.Name, d.Delivery)
		}
	}
}

func TestSubscriptionIDDeterministic(t *testing.T) {
	a := map[string]any{"device_id": "pc-1", "task_id": "abc"}
	b := map[string]any{"task_id": "abc", "device_id": "pc-1"}
	ia, err := SubscriptionID(Owner, TaskCompleted, "https://example.com/hook", a)
	if err != nil {
		t.Fatal(err)
	}
	ib, err := SubscriptionID(Owner, TaskCompleted, "https://example.com/hook", b)
	if err != nil {
		t.Fatal(err)
	}
	if ia != ib {
		t.Fatalf("key order changed subscription ID: %s vs %s", ia, ib)
	}
	ic, _ := SubscriptionID(Owner, TaskCompleted, "https://example.com/other", a)
	if ic == ia {
		t.Fatal("different callback URL gave the same subscription ID")
	}
}

func TestParseSecret(t *testing.T) {
	if _, err := ParseSecret("whsec_" + base64.StdEncoding.EncodeToString(make([]byte, 32))); err != nil {
		t.Fatalf("32-byte secret rejected: %v", err)
	}
	for _, bad := range []string{
		"plain-secret",
		"whsec_" + base64.StdEncoding.EncodeToString(make([]byte, 10)),
		"whsec_" + base64.StdEncoding.EncodeToString(make([]byte, 100)),
		"whsec_not-base64!!",
	} {
		if _, err := ParseSecret(bad); err == nil {
			t.Fatalf("bad secret accepted: %q", bad)
		}
	}
}

func TestValidateCallbackURL(t *testing.T) {
	for _, bad := range []string{
		"http://example.com/hook",
		"https://127.0.0.1/hook",
		"https://10.0.0.5/hook", "https://203.0.113.10/hook", "https://[::ffff:127.0.0.1]/hook", "https://100.64.1.1/hook", "https://[2001:db8::1]/hook",
		"https://192.168.1.1/hook",
		"https://user:pass@example.com/hook",
		"https://example.com/hook#frag",
		"not-a-url",
	} {
		if err := ValidateCallbackURL(bad, false); err == nil {
			t.Fatalf("bad callback URL accepted: %q", bad)
		}
	}
	if err := ValidateCallbackURL("https://1.1.1.1/hook", false); err != nil {
		t.Fatalf("public URL rejected: %v", err)
	}
}

func TestValidateArguments(t *testing.T) {
	if err := ValidateArguments(DeviceOnline, map[string]any{"device_id": "pc-1"}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateArguments(DeviceOnline, map[string]any{"task_id": "x"}); err == nil {
		t.Fatal("unsupported filter accepted")
	}
	if err := ValidateArguments("no.such.event", nil); err == nil {
		t.Fatal("unknown event accepted")
	}
	if err := ValidateArguments(DeviceOnline, map[string]any{"device_id": "bad id!"}); err == nil {
		t.Fatal("bad filter value accepted")
	}
}

func TestSubscribeIdempotentAndVerified(t *testing.T) {
	secret, _ := ParseSecret(testSecret(t))
	cs := newCallbackServer(t, secret)
	defer cs.server.Close()
	d := testDispatcher(t, testStore(t))
	d.AllowPrivateCallbacks = true
	req := SubscribeRequest{Name: DeviceOnline, Arguments: map[string]any{"device_id": "pc-1"}, URL: cs.server.URL + "/hook", Secret: testSecret(t)}
	sub, err := d.Subscribe(context.Background(), req)
	if err != nil {
		t.Fatalf("subscribe failed: %v", err)
	}
	if sub.RefreshBefore == nil {
		t.Fatal("default TTL must set refreshBefore")
	}
	if cs.hits() != 1 {
		t.Fatalf("expected 1 verification call, got %d", cs.hits())
	}
	// Repeat: same ID, one subscription, verification cached.
	sub2, err := d.Subscribe(context.Background(), req)
	if err != nil {
		t.Fatalf("re-subscribe failed: %v", err)
	}
	if sub2.ID != sub.ID {
		t.Fatalf("re-subscribe created a different ID: %s vs %s", sub2.ID, sub.ID)
	}
	if got := len(d.Subscriptions()); got != 1 {
		t.Fatalf("expected 1 subscription, got %d", got)
	}
	if cs.hits() != 1 {
		t.Fatalf("verification should have been cached, hits=%d", cs.hits())
	}
}

func TestSubscribeChallengeFailure(t *testing.T) {
	secret, _ := ParseSecret(testSecret(t))
	cs := newCallbackServer(t, secret)
	defer cs.server.Close()
	cs.statuses = []int{http.StatusForbidden}
	d := testDispatcher(t, testStore(t))
	d.AllowPrivateCallbacks = true
	_, err := d.Subscribe(context.Background(), SubscribeRequest{Name: DeviceOnline, URL: cs.server.URL + "/hook", Secret: testSecret(t)})
	if err == nil {
		t.Fatal("subscribe accepted a failing callback")
	}
	var rpcErr *Error
	if !errorAs(err, &rpcErr) || rpcErr.Code != -32015 {
		t.Fatalf("expected CallbackEndpointError -32015, got %v", err)
	}
	if got := len(d.Subscriptions()); got != 0 {
		t.Fatalf("failed subscription was stored: %d", got)
	}
}

func errorAs(err error, target **Error) bool {
	if err == nil {
		return false
	}
	if e, ok := err.(*Error); ok {
		*target = e
		return true
	}
	return false
}

func TestSubscribeNoExpiry(t *testing.T) {
	secret, _ := ParseSecret(testSecret(t))
	cs := newCallbackServer(t, secret)
	defer cs.server.Close()
	d := testDispatcher(t, testStore(t))
	d.AllowPrivateCallbacks = true
	sub, err := d.Subscribe(context.Background(), SubscribeRequest{Name: TaskFailed, URL: cs.server.URL + "/hook", Secret: testSecret(t), NoExpiry: true})
	if err != nil {
		t.Fatal(err)
	}
	if sub.RefreshBefore != nil {
		t.Fatal("ttlMs null must leave refreshBefore unset")
	}
}

func TestDeliverDedupAndPayload(t *testing.T) {
	secret, _ := ParseSecret(testSecret(t))
	cs := newCallbackServer(t, secret)
	defer cs.server.Close()
	s := testStore(t)
	d := testDispatcher(t, s)
	d.AllowPrivateCallbacks = true
	sub, err := d.Subscribe(context.Background(), SubscribeRequest{Name: DeviceOnline, Arguments: map[string]any{"device_id": "pc-1"}, URL: cs.server.URL + "/hook", Secret: testSecret(t)})
	if err != nil {
		t.Fatal(err)
	}
	ev, err := NewEvent(DeviceOnline, map[string]any{"device_id": "pc-1", "os": "windows"})
	if err != nil {
		t.Fatal(err)
	}
	hitsBefore := cs.hits()
	rec := d.Deliver(context.Background(), sub, ev)
	if rec.Status != DeliveryDelivered || rec.Attempts != 1 {
		t.Fatalf("first delivery failed: %+v", rec)
	}
	if cs.hits() != hitsBefore+1 {
		t.Fatalf("expected one delivery post, got %d", cs.hits()-hitsBefore)
	}
	// Payload must be minimal: no command/stdout/secret material.
	var body map[string]any
	if err := json.Unmarshal(cs.lastBody(), &body); err != nil {
		t.Fatal(err)
	}
	flat := fmt.Sprint(body)
	for _, bad := range []string{"stdout", "stderr", "command", "whsec_", "secret"} {
		if strings.Contains(flat, bad) {
			t.Fatalf("payload contains forbidden field %q: %s", bad, flat)
		}
	}
	if body["eventId"] != ev.ID || body["name"] != DeviceOnline {
		t.Fatalf("unexpected delivery body: %v", body)
	}
	// Second delivery of the same event is a duplicate, not a second POST.
	rec2 := d.Deliver(context.Background(), sub, ev)
	if rec2.Status != DeliveryDuplicate {
		t.Fatalf("expected duplicate, got %+v", rec2)
	}
	if cs.hits() != hitsBefore+1 {
		t.Fatalf("duplicate delivery posted again: %d", cs.hits())
	}
	// Dedup survives a store reload.
	s2, err := Open(s.path)
	if err != nil {
		t.Fatal(err)
	}
	d2 := NewDispatcher(s2, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}), WithSleep(func(time.Duration) {}))
	d2.AllowPrivateCallbacks = true
	sub2, _ := s2.Get(sub.ID)
	rec3 := d2.Deliver(context.Background(), sub2, ev)
	if rec3.Status != DeliveryDuplicate {
		t.Fatalf("dedup did not survive reload: %+v", rec3)
	}
}

func TestDeliverRetryAndNoRetry(t *testing.T) {
	secret, _ := ParseSecret(testSecret(t))
	cs := newCallbackServer(t, secret)
	defer cs.server.Close()
	s := testStore(t)
	var delays []time.Duration
	d := NewDispatcher(s, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}), WithSleep(func(d time.Duration) { delays = append(delays, d) }))
	d.AllowPrivateCallbacks = true
	sub, err := d.Subscribe(context.Background(), SubscribeRequest{Name: TaskCompleted, URL: cs.server.URL + "/hook", Secret: testSecret(t)})
	if err != nil {
		t.Fatal(err)
	}
	// 500, 500, then 200: same eventId, three attempts, backoff 1s then 2s.
	cs.statuses = []int{http.StatusInternalServerError, http.StatusInternalServerError, http.StatusOK}
	ev, _ := NewEvent(TaskCompleted, map[string]any{"task_id": "t1", "device_id": "pc-1", "status": "succeeded"})
	hitsBefore := cs.hits()
	rec := d.Deliver(context.Background(), sub, ev)
	if rec.Status != DeliveryDelivered || rec.Attempts != 3 {
		t.Fatalf("retry delivery failed: %+v", rec)
	}
	if cs.hits() != hitsBefore+3 {
		t.Fatalf("expected 3 delivery posts, got %d", cs.hits()-hitsBefore)
	}
	if len(delays) != 2 || delays[0] != time.Second || delays[1] != 2*time.Second {
		t.Fatalf("unexpected backoff: %v", delays)
	}
	// 410 is never retried.
	cs.statuses = []int{http.StatusGone}
	ev2, _ := NewEvent(TaskCompleted, map[string]any{"task_id": "t2", "device_id": "pc-1", "status": "succeeded"})
	hitsBefore = cs.hits()
	rec = d.Deliver(context.Background(), sub, ev2)
	if rec.Status != DeliveryFailed || rec.Attempts != 1 {
		t.Fatalf("410 should fail after one attempt: %+v", rec)
	}
	if cs.hits() != hitsBefore+1 {
		t.Fatalf("410 was retried: %d posts", cs.hits()-hitsBefore)
	}
}

func TestDeliverFilterMismatch(t *testing.T) {
	secret, _ := ParseSecret(testSecret(t))
	cs := newCallbackServer(t, secret)
	defer cs.server.Close()
	d := testDispatcher(t, testStore(t))
	d.AllowPrivateCallbacks = true
	sub, err := d.Subscribe(context.Background(), SubscribeRequest{Name: DeviceOnline, Arguments: map[string]any{"device_id": "pc-1"}, URL: cs.server.URL + "/hook", Secret: testSecret(t)})
	if err != nil {
		t.Fatal(err)
	}
	ev, _ := NewEvent(DeviceOnline, map[string]any{"device_id": "pc-2", "os": "linux"})
	if got := d.Publish(t.Context(), ev); got != (PublishReport{Filtered: 1}) {
		t.Fatalf("filter mismatch: %+v", got)
	}
	key := deliveredKey(sub.ID, ev.ID)
	ev.Data["device_id"] = "pc-1"
	d.inFlight[key] = true
	if got := d.Publish(t.Context(), ev); got != (PublishReport{InFlight: 1}) {
		t.Fatal(got)
	}
	delete(d.inFlight, key)
	expires := d.now()
	sub.RefreshBefore = &expires
	if err := d.store.Upsert(sub); err != nil {
		t.Fatal(err)
	}
	if got := d.Publish(t.Context(), ev); got != (PublishReport{Expired: 1}) {
		t.Fatal(got)
	}
	counts, _ := d.Diagnostics()
	for _, row := range counts {
		if row.Name == DeviceOnline && (row.Unexpired != 0 || row.Expired != 1) {
			t.Fatal(row)
		}
	}
}

func TestDeliverExpiredSkipped(t *testing.T) {
	secret, _ := ParseSecret(testSecret(t))
	cs := newCallbackServer(t, secret)
	defer cs.server.Close()
	s := testStore(t)
	d := testDispatcher(t, s)
	d.AllowPrivateCallbacks = true
	sub, err := d.Subscribe(context.Background(), SubscribeRequest{Name: DeviceOnline, URL: cs.server.URL + "/hook", Secret: testSecret(t)})
	if err != nil {
		t.Fatal(err)
	}
	// Expire it by hand and persist.
	past := d.now().Add(-time.Minute)
	sub.RefreshBefore = &past
	if err := s.Upsert(sub); err != nil {
		t.Fatal(err)
	}
	ev, _ := NewEvent(DeviceOnline, map[string]any{"device_id": "pc-1"})
	rec := d.Deliver(context.Background(), sub, ev)
	if rec.Status != DeliveryExpired {
		t.Fatalf("expected expired, got %+v", rec)
	}
	if cs.hits() != 1 {
		t.Fatalf("expired subscription was still called: %d hits", cs.hits())
	}
}

func TestUnsubscribeIdempotent(t *testing.T) {
	secret, _ := ParseSecret(testSecret(t))
	cs := newCallbackServer(t, secret)
	defer cs.server.Close()
	d := testDispatcher(t, testStore(t))
	d.AllowPrivateCallbacks = true
	req := SubscribeRequest{Name: DeviceOffline, URL: cs.server.URL + "/hook", Secret: testSecret(t)}
	if _, err := d.Subscribe(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if err := d.Unsubscribe(Owner, DeviceOffline, map[string]any{}, cs.server.URL+"/hook"); err != nil {
		t.Fatal(err)
	}
	if got := len(d.Subscriptions()); got != 0 {
		t.Fatalf("unsubscribe left %d subscriptions", got)
	}
	if err := d.Unsubscribe(Owner, DeviceOffline, map[string]any{}, cs.server.URL+"/hook"); err != nil {
		t.Fatalf("second unsubscribe must be idempotent: %v", err)
	}
}

func TestSignAndVerify(t *testing.T) {
	secret, _ := ParseSecret(testSecret(t))
	body := []byte(`{"eventId":"evt_1","name":"device.online"}`)
	ts := time.Unix(1766720000, 0).UTC()
	sig := Sign(secret, "evt_1", ts, body)
	if !VerifySignature(secret, "evt_1", ts, body, sig) {
		t.Fatal("own signature did not verify")
	}
	if VerifySignature(secret, "evt_1", ts, []byte(`{"eventId":"evt_2"}`), sig) {
		t.Fatal("signature verified for a different body")
	}
	if VerifySignature(secret, "evt_1", ts, body, "v1,AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=") {
		t.Fatal("bogus signature verified")
	}
}

func TestStorePersistence(t *testing.T) {
	path := t.TempDir() + "/events.json"
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	sub := &Subscription{ID: "sub_test", Owner: Owner, Name: DeviceOnline, Arguments: map[string]any{}, CallbackURL: "https://203.0.113.10/hook", Secret: []byte("x"), CreatedAt: time.Now().UTC()}
	if err := s.Upsert(sub); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := s2.Get("sub_test")
	if !ok || got.CallbackURL != sub.CallbackURL {
		t.Fatalf("subscription did not survive reload: %+v %v", got, ok)
	}
}
