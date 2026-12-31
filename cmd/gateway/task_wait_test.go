package main

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/RinoPaw/Reinor/internal/task"
	"github.com/RinoPaw/Reinor/internal/wire"
	"github.com/coder/websocket"
)

func TestOwnerHandoffBoundedWait(t *testing.T) {
	l := newHandoffLab(t, t.TempDir())
	a, b := l.client("first"), l.client("second")
	c := l.connect()
	for _, n := range []int{-1, 5001} {
		args := labRequest("test-key-invalid")
		args["wait_ms"] = n
		a.call("invoke", a.args("task.submit", args), true)
	}
	if len(l.s.List("", 10)) != 0 {
		t.Fatal("invalid wait dispatched")
	}
	long := strings.Repeat("x", 66000)
	done := l.completeAfter(c, 80*time.Millisecond, long)
	values := labRequest("test-key-short-task")
	values["wait_ms"] = 5000
	result := a.op("task.submit", values)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if result["status"] != "succeeded" || len(result["stdout"].(string)) != 65536 {
		t.Fatal("short result missing or not bounded")
	}
	id := result["task_id"].(string)
	values["wait_ms"] = 0
	retry := b.op("task.submit", values)
	if retry["task_id"] != id || len(retry["stdout"].(string)) != 65536 {
		t.Fatal("retry identity or output budget changed")
	}
	page := b.op("task.output", handoffObj{"task_id": id, "stream": "stdout", "offset": 65536})
	if page["data_base64"] != base64.StdEncoding.EncodeToString([]byte(long[65536:])) || page["eof"] != true {
		t.Fatal("missing retained tail")
	}
	b.call("query", b.args("task.inspect", handoffObj{"task_id": id, "wait_ms": 5001}), true)
	b.call("invoke", b.args("task.cancel", handoffObj{"task_id": id, "wait_ms": 10}), true)
	if len(l.s.List("", 10)) != 1 {
		t.Fatal("unexpected second task")
	}
}

func TestOwnerHandoffLongTask(t *testing.T) {
	l := newHandoffLab(t, t.TempDir())
	a, b := l.client("first"), l.client("second")
	c := l.connect()
	v := labRequest("test-key-long-task")
	v["wait_ms"] = 30
	started := time.Now()
	p := a.op("task.submit", v)
	if time.Since(started) < 25*time.Millisecond {
		t.Fatal("returned before requested observation window")
	}
	f := l.read(c, "execute_task")
	id := f.TaskID
	if p["task_id"] != id || (p["status"] != "dispatched" && p["status"] != "pending") {
		t.Fatal("not active", p)
	}
	l.write(c, wire.Envelope{Type: "task_progress", TaskID: id, Stdout: []byte("progress")})
	l.state(id, task.Running)
	v["wait_ms"] = 10
	if v2 := b.op("task.submit", v); v2["task_id"] != id || v2["status"] != "running" || v2["stdout"] != "progress" {
		t.Fatal("wait change replayed", v2)
	}
	r, _ := l.s.Get(id)
	ctx, stop := context.WithCancel(l.ctx)
	stop()
	if got := taskSnapshot(ctx, l.s, r, 5000); got.Status != task.Running || got.CancelRequested {
		t.Fatal("observer affected worker")
	}
	finished := make(chan error, 1)
	go func() {
		time.Sleep(60 * time.Millisecond)
		buf, err := wire.Marshal(wire.Envelope{Type: "result", TaskID: id, Stdout: []byte("progress done")})
		if err == nil {
			err = c.Write(l.ctx, websocket.MessageBinary, buf)
		}
		finished <- err
	}()
	out := b.op("task.inspect", handoffObj{"task_id": id, "wait_ms": 5000})
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	if out["status"] != "succeeded" || out["stdout"] != "progress done" || len(l.s.List("", 10)) != 1 {
		t.Fatal("lost terminal state", out)
	}
}

func TestOwnerHandoffCancelWaiters(t *testing.T) {
	l := newHandoffLab(t, t.TempDir())
	a, b := l.client("first"), l.client("second")
	c := l.connect()
	id := a.op("task.submit", labRequest("test-key-cancel-waiters"))["task_id"].(string)
	if f := l.read(c, "execute_task"); f.TaskID != id {
		t.Fatal("wrong dispatch")
	}
	l.write(c, wire.Envelope{Type: "task_progress", TaskID: id, Stdout: []byte("active")})
	l.state(id, task.Running)
	const count = 16
	waiters := make(chan task.Record, count)
	for range count {
		go func() { r, _ := l.s.WaitFinal(l.ctx, id); waiters <- r }()
	}
	got := b.op("task.cancel", handoffObj{"task_id": id})
	if got["cancel_requested"] != true || got["status"] != "running" {
		t.Fatal(got)
	}
	if f := l.read(c, "cancel_task"); f.TaskID != id {
		t.Fatal("wrong cancel")
	}
	select {
	case <-waiters:
		t.Fatal("cancel requested was counted as a terminal receipt")
	case <-time.After(15 * time.Millisecond):
	}
	l.write(c, wire.Envelope{Type: "result", TaskID: id, Stdout: []byte("active"), Error: "task cancelled"})
	for range count {
		if r := <-waiters; r.Status != task.Cancelled || r.ID != id {
			t.Fatal(r)
		}
	}
}
