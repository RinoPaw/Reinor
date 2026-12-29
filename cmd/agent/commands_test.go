package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/RinoPaw/Reinor/internal/wire"
)

func TestCommandRegistrationAndCleanup(t *testing.T) {
	var c commands
	conn, disconnect := context.WithCancel(context.Background())
	defer disconnect()
	a, doneA, _ := c.start(conn, "a")
	b, doneB, _ := c.start(conn, "b")
	if _, _, ok := c.start(conn, "a"); ok {
		t.Fatal("duplicate replaced the original cancel function")
	}
	c.cancel("a")
	c.cancel("a")
	if !errors.Is(a.Err(), context.Canceled) || b.Err() != nil {
		t.Fatal("cancellation was not isolated")
	}
	doneA()
	disconnect()
	if !errors.Is(b.Err(), context.Canceled) {
		t.Fatal("connection close did not cancel remaining command")
	}
	doneB()
	if len(c.active) != 0 {
		t.Fatal("leaked task IDs")
	}
}

func TestCommandSlots(t *testing.T) {
	for v, want := range map[string]int{"": 4, "1": 1, "16": 16, "17": 0, "0": 0, "bad": 0} {
		t.Setenv("REINOR_COMMAND_SLOTS", v)
		n, err := commandSlots()
		if n != want || (err != nil) != (want == 0) {
			t.Fatalf("slots %q: got %d, %v", v, n, err)
		}
	}
}

func TestCancelOrdinaryCommandAndChild(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	dir := t.TempDir()
	t.Setenv("REINOR_TEST_DIR", dir)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan wire.Envelope, 1)
	go func() {
		done <- executeWithContext(ctx, wire.Envelope{Type: "execute", Command: `cd "$REINOR_TEST_DIR" || exit 1; (echo ready > ready; sleep 1; echo leaked > leaked) & wait`, TimeoutMS: 10000})
	}()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(dir, "ready")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("child never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if r := <-done; r.Error != "task cancelled" {
		t.Fatalf("cancel: %+v", r)
	}
	time.Sleep(1100 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(dir, "leaked")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("descendant remained alive after cancellation")
	}
}
