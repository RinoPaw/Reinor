package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInventoryRestart(t *testing.T) {
	p := filepath.Join(t.TempDir(), "devices")
	j := &joinStore{records: map[string]joinRecord{"ok": {DeviceID: "demo-1", OS: "windows", State: "approved"}, "two": {DeviceID: "taken", OS: "linux", State: "approved"}}}
	h := newHub()
	if e := h.loadInventory(p, j); e != nil {
		t.Fatal(e)
	}
	if h.rename("demo-1", "TAKEN") == nil || h.rename("demo-1", "desktop-7") != nil || h.rename("taken", "DESKTOP-7") == nil {
		t.Fatal("collision policy")
	}
	a := &agent{id: "demo-1", os: "windows", done: make(chan struct{})}
	h.register(a)
	for _, ok := range []bool{true, false, false, false} {
		h.commandResult(a.id, ok)
	}
	h.remove(a)
	h = newHub()
	if e := h.loadInventory(p, j); e != nil {
		t.Fatal(e)
	}
	d := h.list()[0]
	if d["online"] != false || d["display_name"] != "desktop-7" || d["success_rate_24h"] != 0.25 || d["last_seen"] == nil || len(h.events(eventFilter{})) != 4 || h.events(eventFilter{})[1].Kind != "online" || h.events(eventFilter{})[3].Reason != "transport_closed" {
		t.Fatal(d, h.events(eventFilter{}))
	}
	h.inventory.Devices[a.id].Samples[0].Minute -= 1441
	if h.health(a.id)["success_rate_24h"] != nil {
		t.Fatal("old commands included")
	}
}
func TestOnlyActionable(t *testing.T) {
	j := &joinStore{records: map[string]joinRecord{"old": {State: "pending", RequestedAt: time.Now().Add(-pendingTTL)}, "ok": {State: "approved"}, "new": {ID: "new", State: "pending", RequestedAt: time.Now(), TicketHash: "DO_NOT_EXPOSE"}}}
	got := j.list()
	b, _ := json.Marshal(got)
	if len(got) != 1 || got[0].ID != "new" || strings.Contains(string(b), "DO_NOT_EXPOSE") {
		t.Fatal("invalid list")
	}
	if _, e := j.decide("old", true); e == nil {
		t.Fatal("approved stale join")
	}
}

func TestReconnectsOnlyCountRegistrationsInThisProcess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices")
	j := &joinStore{}
	for restart := 0; restart < 2; restart++ {
		h := newHub()
		if err := h.loadInventory(path, j); err != nil {
			t.Fatal(err)
		}
		if restart > 0 && h.health("saved")["last_seen"] == nil {
			t.Fatal("last_seen was not restored")
		}
		for count := uint64(0); count < 3; count++ {
			a := &agent{id: "saved", os: "linux", done: make(chan struct{})}
			h.register(a)
			if got := h.health(a.id)["reconnects_since_gateway_start"]; got != count {
				t.Fatalf("restart %d got %v reconnects, want %d", restart, got, count)
			}
			h.remove(a)
		}
	}
}

func TestHeartbeatOutageRecoveryAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inventory")
	open := func() *hub {
		h := newHub()
		if err := h.loadInventory(path, &joinStore{}); err != nil {
			t.Fatal(err)
		}
		return h
	}
	connect := func(h *hub) *agent {
		a := &agent{id: "pc", os: "windows", done: make(chan struct{})}
		h.register(a)
		return a
	}
	h := open()
	a := connect(h)
	a.heartbeatFailed = true
	h.remove(a)
	h = open()
	connect(h)
	got := h.events(eventFilter{})
	if len(got) != 3 || got[1].Kind != "offline" || got[1].Reason != "heartbeat_failed" || got[2].Kind != "reconnected" || got[2].Reason != got[1].Reason || got[2].DowntimeMS == nil || *got[2].DowntimeMS < 0 {
		t.Fatal(got)
	}
	h = open()
	connect(h)
	if got := h.events(eventFilter{}); len(got) != 4 || got[3].Kind != "online" || got[3].DowntimeMS != nil {
		t.Fatal(got)
	}
}

func TestDeviceEventFilterBeforeLimit(t *testing.T) {
	h := newHub()
	h.inventory = &inventory{Events: []event{{Device: "one", Kind: "online"}, {Device: "one", Kind: "offline"}, {Device: "two", Kind: "online"}}}
	if got := h.events(eventFilter{DeviceID: "one", Limit: 1}); len(got) != 1 || got[0].Kind != "offline" {
		t.Fatal(got)
	}
	if got := h.events(eventFilter{DeviceID: "missing"}); got == nil || len(got) != 0 {
		t.Fatal(got)
	}
}
