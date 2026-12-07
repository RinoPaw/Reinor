package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestEnrolledCredentialReuse(t *testing.T) {
	base := t.TempDir()
	path := filepath.Join(base, "RinoMesh", "joined-test.json")
	saved := joinCredential{Gateway: "https://example.org", DeviceID: "test", Ticket: "join_secret_test"}
	if err := saveJoinCredential(path, saved); err != nil {
		t.Fatal(err)
	}
	paths, err := enrolledPaths(base, "")
	if err != nil || len(paths) != 1 || paths[0] != path {
		t.Fatalf("existing enrollment not found: %v %v", paths, err)
	}
	got, err := loadEnrolledCredential(path)
	if err != nil || got != saved {
		t.Fatal("approved enrollment was not reused")
	}
	if err := saveJoinCredential(filepath.Join(base, "Reinor", "joined-other.json"), joinCredential{Gateway: saved.Gateway, DeviceID: "other", Ticket: saved.Ticket}); err != nil {
		t.Fatal(err)
	}
	paths, err = enrolledPaths(base, "")
	if err != nil || len(paths) != 2 {
		t.Fatal("ambiguous enrollment must be visible")
	}
	paths, err = enrolledPaths(base, "test")
	if err != nil || len(paths) != 1 {
		t.Fatal("explicit device selection failed")
	}
	saved.Pending = true
	if err := saveJoinCredential(path, saved); err != nil {
		t.Fatal(err)
	}
	if _, err := loadEnrolledCredential(path); err == nil {
		t.Fatal("pending enrollment accepted")
	}
	if err := os.WriteFile(path, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadEnrolledCredential(path); err == nil {
		t.Fatal("invalid enrollment accepted")
	}
}

func TestReconnectEnrolledStopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	err := reconnectEnrolled(ctx, "wss://example.org/agent/ws", joinCredential{DeviceID: "test", Ticket: "join_secret_test"}, func(_ context.Context, _, id, ticket string) error {
		calls++
		if id != "test" || ticket != "join_secret_test" {
			t.Fatal("wrong enrollment")
		}
		cancel()
		return nil
	})
	if err != nil || calls != 1 {
		t.Fatalf("unexpected reconnect after cancellation: %d %v", calls, err)
	}
}
