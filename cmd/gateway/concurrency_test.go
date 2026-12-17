package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/RinoPaw/Reinor/internal/capability"
	"github.com/RinoPaw/Reinor/internal/task"
	"github.com/RinoPaw/Reinor/internal/wire"
	"github.com/coder/websocket"
)

func readCommand(t *testing.T, ctx context.Context, c *websocket.Conn) wire.Envelope {
	t.Helper()
	_, b, err := c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	f, err := wire.Unmarshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func sendTerminal(t *testing.T, ctx context.Context, c *websocket.Conn, f wire.Envelope) {
	t.Helper()
	b, err := wire.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Write(ctx, websocket.MessageBinary, b); err != nil {
		t.Fatal(err)
	}
}

func TestParallelDispatchAndTargetedCancellation(t *testing.T) {
	h := newHub()
	c, ctx := testDeviceSocket(t, h, "parallel", "linux", nil)
	done := make(chan error, 6)
	start := func(ctx context.Context, command string) {
		go func() {
			r, err := h.execute(ctx, "parallel", command, 5*time.Second)
			if err == nil && string(r.Stdout) != command {
				err = errors.New("response delivered to wrong caller")
			}
			done <- err
		}()
	}
	first, cancel := context.WithCancel(ctx)
	defer cancel()
	start(first, "first")
	f := readCommand(t, ctx, c)
	requests := make([]wire.Envelope, 0, 3)
	for _, cmd := range []string{"two", "three", "four"} {
		start(ctx, cmd)
		requests = append(requests, readCommand(t, ctx, c))
	}
	start(ctx, "queued")
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("request cancellation: %v", err)
	}
	got := readCommand(t, ctx, c)
	if got.Type != "cancel_task" || got.TaskID != f.TaskID {
		t.Fatalf("cancel: %+v", got)
	}
	// A probe must pass while all four command slots (including the
	// cancelled but unacknowledged command) are still occupied.
	go func() {
		_, _, err := h.deviceCapabilities(ctx, "parallel")
		done <- err
	}()
	probe := readCommand(t, ctx, c)
	if probe.Type != "get_capabilities" {
		t.Fatalf("unexpected reuse before cancellation acknowledgement: %+v", probe)
	}
	sendTerminal(t, ctx, c, wire.Envelope{Type: "capabilities_result", TaskID: probe.TaskID, Capabilities: []byte("[]")})
	sendTerminal(t, ctx, c, wire.Envelope{Type: "result", TaskID: f.TaskID, Error: "task cancelled"})
	next := readCommand(t, ctx, c)
	if next.Command != "queued" {
		t.Fatalf("missing queued request: %+v", next)
	}
	requests = append(requests, next)
	for i := len(requests) - 1; i >= 0; i-- {
		r := requests[i]
		sendTerminal(t, ctx, c, wire.Envelope{Type: "result", TaskID: r.TaskID, Stdout: []byte(r.Command)})
	}
	for range 5 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

func TestLongTasksDoNotBlockInteractiveWork(t *testing.T) {
	h := newHub()
	c, ctx := testDeviceSocket(t, h, "interactive", "linux", []capability.Status{{ID: capability.AsyncTask, Supported: true, Available: true}})
	s, err := task.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var running []string
	for range 3 {
		r, err := submitTask(h, s, submitTaskArgs{execArgs: execArgs{DeviceID: "interactive", Command: "sleep 30"}})
		if err != nil {
			t.Fatal(err)
		}
		f := readCommand(t, ctx, c)
		if f.Type != "execute_task" || f.TaskID != r.ID {
			t.Fatalf("task: %+v", f)
		}
		running = append(running, r.ID)
	}
	queued, err := submitTask(h, s, submitTaskArgs{execArgs: execArgs{DeviceID: "interactive", Command: "never run"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.RequestCancel(queued.ID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 2)
	go func() {
		_, err := h.execute(ctx, "interactive", "echo hello", time.Second)
		done <- err
	}()
	f := readCommand(t, ctx, c)
	if f.Type != "execute" {
		t.Fatalf("interactive command blocked: %+v", f)
	}
	go func() {
		_, err := h.fileRequest(ctx, "interactive", wire.Envelope{Type: "file_info", Path: "/example"})
		done <- err
	}()
	file := readCommand(t, ctx, c)
	if file.Type != "file_info" {
		t.Fatalf("file blocked: %+v", file)
	}
	sendTerminal(t, ctx, c, wire.Envelope{Type: "file_result", TaskID: file.TaskID})
	sendTerminal(t, ctx, c, wire.Envelope{Type: "result", TaskID: f.TaskID})
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range running {
		sendTerminal(t, ctx, c, wire.Envelope{Type: "result", TaskID: id})
	}
	for _, id := range append(running, queued.ID) {
		for {
			r, _ := s.Get(id)
			if !r.Status.Active() {
				if id == queued.ID && r.Status != task.Cancelled || id != queued.ID && r.Status != task.Succeeded {
					t.Fatalf("wrong task outcome: %+v", r)
				}
				break
			}
			if ctx.Err() != nil {
				t.Fatal(ctx.Err())
			}
			time.Sleep(time.Millisecond)
		}
	}
}

func TestGatewayDeadlineCancelsOrdinaryCommand(t *testing.T) {
	h := newHub()
	c, ctx := testDeviceSocket(t, h, "deadline", "linux", nil)
	done := make(chan error, 1)
	go func() {
		_, err := h.execute(ctx, "deadline", "sleep 30", time.Second)
		done <- err
	}()
	f := readCommand(t, ctx, c)
	cancel := readCommand(t, ctx, c)
	if cancel.Type != "cancel_task" || cancel.TaskID != f.TaskID {
		t.Fatalf("cancel frame: %+v", cancel)
	}
	if err := <-done; err == nil || err.Error() != "execution timed out; status unknown" {
		t.Fatalf("timeout: %v", err)
	}
	sendTerminal(t, ctx, c, wire.Envelope{Type: "result", TaskID: f.TaskID, Error: "task cancelled"})
	for {
		h.mu.Lock()
		n := len(h.pending)
		h.mu.Unlock()
		if n == 0 {
			return
		}
		if ctx.Err() != nil {
			t.Fatal("timeout retained pending slot after ack")
		}
		time.Sleep(time.Millisecond)
	}
}
