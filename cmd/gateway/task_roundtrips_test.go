package main

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/RinoPaw/Reinor/internal/wire"
	"github.com/coder/websocket"
)

// Both variants use a 320 ms synthetic job and the same 200 ms fallback
// polling schedule. Only count task RPCs; SDK setup/discovery is excluded.
func TestOwnerRoundTrips(t *testing.T) {
	if os.Getenv("REINOR_LAB_WAIT") == "" {
		t.Skip("opt-in timing experiment")
	}
	l := newHandoffLab(t, t.TempDir())
	a, b := l.client("submitter"), l.client("observer")
	c := l.connect()
	for trial := 1; trial <= 5; trial++ {
		done := l.completeAfter(c, 320*time.Millisecond, "ready")
		args := labRequest(fmt.Sprintf("test-key-timing-%03d", trial))
		if os.Getenv("REINOR_LAB_WAIT") == "1" {
			args["wait_ms"] = 1000
		}
		start := time.Now()
		res := a.op("task.submit", args)
		calls := 1
		for res["status"] != "succeeded" && calls < 8 {
			time.Sleep(200 * time.Millisecond)
			res = b.op("task.inspect", handoffObj{"task_id": res["task_id"]})
			calls++
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if res["stdout"] != "ready" || res["status"] != "succeeded" {
			t.Fatal(res)
		}
		t.Logf("trial=%d calls=%d elapsed_ms=%d", trial, calls, time.Since(start).Milliseconds())
	}
}

// Simulate a single device operation. No command is executed.
func (l *handoffLab) completeAfter(c *websocket.Conn, delay time.Duration, data string) <-chan error {
	result := make(chan error, 1)
	go func() {
		_, raw, err := c.Read(l.ctx)
		if err != nil {
			result <- err
			return
		}
		f, err := wire.Unmarshal(raw)
		if err != nil || f.Type != "execute_task" {
			result <- fmt.Errorf("expected task: %q %v", f.Type, err)
			return
		}
		time.Sleep(delay)
		raw, err = wire.Marshal(wire.Envelope{Type: "result", TaskID: f.TaskID, Stdout: []byte(data)})
		if err == nil {
			err = c.Write(l.ctx, websocket.MessageBinary, raw)
		}
		result <- err
	}()
	return result
}
