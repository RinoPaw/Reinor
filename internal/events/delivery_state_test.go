package events

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strconv"
	"testing"
	"time"
)

func TestCallbackDialUsesValidatedAddresses(t *testing.T) {
	ips := []netip.Addr{netip.MustParseAddr("1.1.1.1")}
	var called string
	d := callbackDial(func(context.Context, string, string) ([]netip.Addr, error) { return ips, nil }, func(_ context.Context, _, addr string) (net.Conn, error) { called = addr; return nil, nil })
	if _, err := d(t.Context(), "tcp", "example.com:443"); err != nil || called != "1.1.1.1:443" {
		t.Fatalf("wrong dial %s %v", called, err)
	}
	called = ""
	ips = append(ips, netip.MustParseAddr("127.0.0.1"))
	if _, err := d(t.Context(), "tcp", "example.com:443"); err == nil || called != "" {
		t.Fatalf("mixed address list accepted")
	}
}

func TestRecheckBeforeRetry(t *testing.T) {
	for _, reason := range []string{"unsubscribe", "expire", "revoke"} {
		t.Run(reason, func(t *testing.T) {
			key, _ := ParseSecret(testSecret(t))
			cb := newCallbackServer(t, key)
			defer cb.server.Close()
			now := time.Now().UTC()
			d := testDispatcher(t, testStore(t))
			d.AllowPrivateCallbacks = true
			d.now = func() time.Time { return now }
			sub, err := d.Subscribe(t.Context(), SubscribeRequest{Name: DeviceOnline, URL: cb.server.URL, Secret: testSecret(t)})
			if err != nil {
				t.Fatal(err)
			}
			cb.statuses = []int{500, 200}
			d.sleep = func(time.Duration) {
				switch reason {
				case "unsubscribe":
					if err := d.Unsubscribe(Owner, sub.Name, sub.Arguments, sub.CallbackURL); err != nil {
						t.Fatal(err)
					}
				case "expire":
					now = now.Add(DefaultTTL)
				case "revoke":
					d.DeviceKnown = func(string) bool { return false }
				}
			}
			ev, _ := NewEvent(DeviceOnline, map[string]any{"device_id": "unit"})
			rec := d.Deliver(t.Context(), sub, ev)
			if rec.Attempts != 1 || (rec.Status != DeliveryExpired && rec.Status != DeliverySkipped) || cb.hits() != 2 {
				t.Fatalf("unexpected retry: %+v hits=%d", rec, cb.hits())
			}
		})
	}
}

func TestRotatedSecretAndRestart(t *testing.T) {
	now := time.Now().UTC()
	oldKey, _ := ParseSecret(testSecret(t))
	newKey := bytes.Repeat([]byte{44}, 32)
	type check struct{ old, new bool }
	checks := make(chan check, 4)
	cb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var challenge struct {
			Challenge string `json:"challenge"`
		}
		json.Unmarshal(raw, &challenge)
		if challenge.Challenge != "" {
			json.NewEncoder(w).Encode(challenge)
			return
		}
		stamp, _ := strconv.ParseInt(r.Header.Get("webhook-timestamp"), 10, 64)
		verify := func(key []byte) bool {
			return VerifySignature(key, r.Header.Get("webhook-id"), time.Unix(stamp, 0), raw, r.Header.Get("webhook-signature"))
		}
		checks <- check{verify(oldKey), verify(newKey)}
	}))
	defer cb.Close()
	s := testStore(t)
	dispatch := func(s *Store) *Dispatcher {
		d := testDispatcher(t, s)
		d.AllowPrivateCallbacks = true
		d.now = func() time.Time { return now }
		return d
	}
	d := dispatch(s)
	req := SubscribeRequest{Name: DeviceOffline, URL: cb.URL, Secret: testSecret(t)}
	orig, err := d.Subscribe(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	req.Secret = "whsec_" + base64.StdEncoding.EncodeToString(newKey)
	for i := 0; i < 2; i++ {
		if _, err = d.Subscribe(t.Context(), req); err != nil {
			t.Fatal(err)
		}
	}
	s, err = Open(s.path)
	if err != nil {
		t.Fatal(err)
	}
	d = dispatch(s)
	for _, dual := range []bool{true, false} {
		ev, _ := NewEvent(DeviceOffline, map[string]any{"device_id": "unit"})
		rec := d.Deliver(t.Context(), orig, ev)
		if rec.Status != DeliveryDelivered {
			t.Fatalf("%+v", rec)
		}
		if got := <-checks; !got.new || got.old != dual {
			t.Fatalf("signatures %+v dual=%v", got, dual)
		}
		now = now.Add(6 * time.Minute)
	}
}

func TestSubscribeWriteFailureIsNotActive(t *testing.T) {
	s := testStore(t)
	if err := os.Mkdir(s.path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.Upsert(&Subscription{ID: "failed"}); err == nil || len(s.List()) != 0 {
		t.Fatal("uncommitted subscription became active")
	}
}
