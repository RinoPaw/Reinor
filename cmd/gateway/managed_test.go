package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RinoPaw/Reinor/internal/operation"
	"github.com/RinoPaw/Reinor/internal/upgrade"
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
		for _, name := range []string{"device.rename", "device.events", "device.inspect", "window.scroll", "browser.open", "ui.observe", "ui.batch", "update.plan", "update.stage", "update.inspect", "update.apply", "update.rollback", "update.rollout"} {
			defs := reg.Discover(operation.DiscoverArgs{Operation: name})
			if len(defs) != 1 || defs[0].InputSchema == nil || defs[0].Revision == "" {
				t.Fatalf("dual=%t: missing operation definition for %s", dual, name)
			}
			d := defs[0]
			if name == "device.events" || name == "device.inspect" || name == "update.inspect" {
				if d.Effect != operation.Read {
					t.Errorf("%s must be a query", name)
				}
			} else if d.Effect != operation.Action {
				t.Errorf("%s must require invoke", name)
			}
		}
	}
}

func TestGatewayReadinessNeedsReconnection(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("REINOR_SUPERVISED_DIR", dir)
	t.Setenv("REINOR_READY_NONCE", "fixture")
	policy := upgrade.Config{Role: "gateway", Required: []string{"fixture"}, Source: "https://fixture.example.org", PublicKey: strings.Repeat("a", 64)}
	if err := upgrade.Write(dir, "policy.json", policy); err != nil {
		t.Fatal(err)
	}
	h := newHub()
	probes := make(chan struct{}, 4)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			w.WriteHeader(404)
			return
		}
		probes <- struct{}{}
		w.WriteHeader(200)
	}))
	defer s.Close()
	done := make(chan struct{})
	go func() {
		h.gatewayReady(strings.TrimPrefix(s.URL, "http://"))
		close(done)
	}()
	// A second probe proves the first HTTP 200 alone did not commit the switch.
	for i := 0; i < 2; i++ {
		select {
		case <-probes:
		case <-done:
			t.Fatal("committed without required device")
		case <-time.After(5 * time.Second):
			t.Fatal("health probe timeout")
		}
	}
	ready := filepath.Join(dir, "ready.json")
	if _, err := os.Stat(ready); !os.IsNotExist(err) {
		t.Fatal("premature readiness")
	}
	h.register(&agent{id: "fixture", done: make(chan struct{})})
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("no readiness after reconnect")
	}
	if _, err := os.Stat(ready); err != nil {
		t.Fatal(err)
	}
}
