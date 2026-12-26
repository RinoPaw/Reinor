package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/RinoPaw/Reinor/internal/wire"
	"github.com/coder/websocket"
)

func TestResumableJoinSurvivesWebSocketDisconnect(t *testing.T) {
	var connections atomic.Int32
	const device = "test-joined-pc"
	const request = "join_recovery-test"
	const ticket = "join_secret_device-long-unique-test-secret-0000000000000000"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer join-request" {
			http.Error(w, "bad Authorization", 401)
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		_, data, err := conn.Read(context.Background())
		if err != nil {
			return
		}
		hello, err := wire.Unmarshal(data)
		if err != nil || hello.DeviceID != device {
			return
		}
		n := connections.Add(1)
		if n == 1 {
			if hello.Command != "" {
				return
			}
			pending, _ := wire.Marshal(wire.Envelope{Type: "join_pending", TaskID: request, DeviceID: device, Command: ticket})
			_ = conn.Write(context.Background(), websocket.MessageBinary, pending)
			return // simulate WebSocket disconnect before owner approval
		}
		if hello.Command != ticket {
			return
		}
		approved, _ := wire.Marshal(wire.Envelope{Type: "join_approved", TaskID: request, Command: ticket})
		_ = conn.Write(context.Background(), websocket.MessageBinary, approved)
	}))
	defer server.Close()
	address := "ws" + strings.TrimPrefix(server.URL, "http")
	path := filepath.Join(t.TempDir(), "joined-test.json")
	if err := requestTicketViaWS(address, "http://local", device, path); err == nil {
		t.Fatal("first connection should disconnect")
	}
	pending, exists, err := readJoinCredential(path, "http://local", device)
	if err != nil || !exists || !pending.Pending || pending.Ticket != ticket || pending.RequestID != request {
		t.Fatalf("no durable pending ticket: %+v %v", pending, err)
	}
	if err := requestTicketViaWS(address, "http://local", device, path); err != nil {
		t.Fatalf("resume failed: %v", err)
	}
	approved, exists, err := readJoinCredential(path, "http://local", device)
	if err != nil || !exists || approved.Pending || approved.Ticket != ticket {
		t.Fatalf("approved ticket missing: %+v %v", approved, err)
	}
	if connections.Load() != 2 {
		t.Fatal("incorrect number of connections")
	}
}

func TestPrivateJoinConfiguration(t *testing.T) {
	t.Setenv("REINOR_GATEWAY", "")
	t.Setenv("REINOR_DEVICE", "")
	t.Setenv("LOCALAPPDATA", t.TempDir())
	if err := joinMain([]string{"-enroll-only"}); err == nil || !strings.Contains(err.Error(), "-device") {
		t.Fatalf("unexpected implicit identity: %v", err)
	}
	if err := joinMain([]string{"-temporary", "-device", "temp-demo"}); err == nil || !strings.Contains(err.Error(), "-gateway") {
		t.Fatalf("unexpected temporary default: %v", err)
	}
	file, err := joinFile("demo")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := resolveJoin("", file); err == nil {
		t.Fatal("accepted missing gateway")
	}
	const origin = "https://operator.example.org"
	saved := joinCredential{Gateway: origin, DeviceID: "demo", Ticket: "join_secret_fixture"}
	if err := saveJoinCredential(file, saved); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REINOR_DEVICE", "demo")
	if err := joinMain([]string{"-enroll-only"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REINOR_GATEWAY", "https://different.example.org")
	if err := joinMain([]string{"-enroll-only"}); err == nil {
		t.Fatal("changed enrollment target")
	}
	if err := joinMain([]string{"-gateway", origin, "-enroll-only"}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"https://user@host.example.org", "https://host.example.org?", "https://host.example.org#", "http://host.example.org"} {
		if _, _, err := joinURL(bad); err == nil {
			t.Fatal(bad)
		}
	}
}
