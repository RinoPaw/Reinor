package main

// These tests run two independent HTTP clients against two loopback MCP
// endpoints of the same Gateway. The device is a wire-level fake. No actual
// OS command is run, and only the test's temporary task directory is used.
import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RinoPaw/Reinor/internal/capability"
	"github.com/RinoPaw/Reinor/internal/operation"
	"github.com/RinoPaw/Reinor/internal/task"
	"github.com/RinoPaw/Reinor/internal/wire"
	"github.com/coder/websocket"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type handoffObj = map[string]any

// The server has already processed the POST. Only its response is lost.
type cutReply struct{ drop atomic.Bool }

func (c *cutReply) RoundTrip(q *http.Request) (*http.Response, error) {
	r, e := http.DefaultTransport.RoundTrip(q)
	if e == nil && q.Method == "POST" && c.drop.Swap(false) {
		_, _ = io.Copy(io.Discard, r.Body)
		_ = r.Body.Close()
		return nil, errors.New("test dropped a committed response")
	}
	return r, e
}

type handoffClient struct {
	t       *testing.T
	ctx     context.Context
	session *mcp.ClientSession
	cut     *cutReply
	rev     map[string]string
}

func (c *handoffClient) raw(tool string, args handoffObj) (*mcp.CallToolResult, error) {
	return c.session.CallTool(c.ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
}
func (c *handoffClient) call(tool string, args handoffObj, wantError bool) handoffObj {
	c.t.Helper()
	r, err := c.raw(tool, args)
	if err != nil {
		c.t.Fatal(tool, err)
	}
	if r.IsError != wantError || len(r.Content) == 0 {
		c.t.Fatalf("tool %s error=%t, expected error=%t, result=%v", tool, r.IsError, wantError, r.StructuredContent)
	}
	var out handoffObj
	if err := json.Unmarshal([]byte(r.Content[0].(*mcp.TextContent).Text), &out); err != nil {
		c.t.Fatal(err)
	}
	return out
}
func (c *handoffClient) args(name string, values handoffObj) handoffObj {
	return handoffObj{"operation": name, "revision": c.rev[name], "arguments": values}
}
func (c *handoffClient) op(name string, values handoffObj) handoffObj {
	c.t.Helper()
	tool := "query"
	if name == "task.submit" || name == "task.cancel" {
		tool = "invoke"
	}
	return c.call(tool, c.args(name, values), false)
}

type handoffLab struct {
	t      *testing.T
	ctx    context.Context
	h      *hub
	s      *task.Store
	server *mcp.Server
	device *httptest.Server
	token  string
}

func newHandoffLab(t *testing.T, dir string) *handoffLab {
	t.Helper()
	ctx, stop := context.WithTimeout(t.Context(), 12*time.Second)
	t.Cleanup(stop)
	s, err := task.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	h := newHub()
	m := mcp.NewServer(&mcp.Implementation{Name: "owner-lab", Version: "1"}, nil)
	reg := operation.New(false, h.operationAvailability)
	registerTaskTools(m, h, s, reg)
	reg.Install(m)
	l := &handoffLab{t, ctx, h, s, m, nil, strings.Repeat("h", 40)}
	l.device = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.serveAgent(w, r, l.token, nil) }))
	t.Cleanup(l.device.Close)
	return l
}
func (l *handoffLab) client(name string) *handoffClient {
	t := l.t
	srv := httptest.NewServer(newMCPHandlerForOrigin(l.server, "https://"+name+".example.invalid"))
	t.Cleanup(srv.Close)
	cut := new(cutReply)
	transport := &mcp.StreamableClientTransport{Endpoint: srv.URL, DisableStandaloneSSE: true, MaxRetries: -1, HTTPClient: &http.Client{Transport: cut}}
	s, err := mcp.NewClient(&mcp.Implementation{Name: name, Version: "1"}, nil).Connect(l.ctx, transport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	c := &handoffClient{t, l.ctx, s, cut, map[string]string{}}
	result := c.call("discover", handoffObj{"namespace": "task"}, false)
	for _, v := range result["operations"].([]any) {
		d := v.(handoffObj)
		c.rev[d["name"].(string)] = d["revision"].(string)
	}
	for _, n := range []string{"task.submit", "task.inspect", "task.cancel", "task.output"} {
		if c.rev[n] == "" {
			t.Fatal("missing", n)
		}
	}
	return c
}
func (l *handoffLab) connect() *websocket.Conn {
	t := l.t
	conn, _, err := websocket.Dial(l.ctx, strings.Replace(l.device.URL, "http", "ws", 1), &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": []string{"Bearer " + l.token}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	caps, err := capability.Encode([]capability.Status{{ID: capability.AsyncTask, Supported: true, Available: true}, {ID: capability.Receipt, Supported: true, Available: true}})
	if err != nil {
		t.Fatal(err)
	}
	l.write(conn, wire.Envelope{Type: "hello", DeviceID: "lab-node", CommandSlots: 4, OS: "linux", Capabilities: caps})
	waitTemporaryConnected(t, l.h, "lab-node")
	return conn
}
func (l *handoffLab) write(conn *websocket.Conn, frame wire.Envelope) {
	l.t.Helper()
	raw, err := wire.Marshal(frame)
	if err != nil {
		l.t.Fatal(err)
	}
	if err := conn.Write(l.ctx, websocket.MessageBinary, raw); err != nil {
		l.t.Fatal(err)
	}
}
func (l *handoffLab) read(conn *websocket.Conn, kind string) wire.Envelope {
	l.t.Helper()
	_, raw, err := conn.Read(l.ctx)
	if err != nil {
		l.t.Fatal(err)
	}
	f, err := wire.Unmarshal(raw)
	if err != nil || f.Type != kind {
		l.t.Fatalf("want %s, got %s, err=%v", kind, f.Type, err)
	}
	return f
}
func (l *handoffLab) state(id string, want task.Status) {
	l.t.Helper()
	for l.ctx.Err() == nil {
		r, ok := l.s.Get(id)
		if ok && r.Status == want {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	r, _ := l.s.Get(id)
	l.t.Fatalf("status %s, expected %s", r.Status, want)
}
func labRequest(key string) handoffObj {
	return handoffObj{"device_id": "lab-node", "command": "synthetic marker", "timeout_seconds": 30, "idempotency_key": key}
}
func TestOwnerHandoffLostReply(t *testing.T) {
	dir := t.TempDir()
	l := newHandoffLab(t, dir)
	a, b := l.client("first"), l.client("second")
	device := l.connect()
	key := "test-key-lost-reply-01"
	a.cut.drop.Store(true)
	if _, err := a.raw("invoke", a.args("task.submit", labRequest(key))); err == nil || !strings.Contains(err.Error(), "test dropped") {
		t.Fatalf("no injected loss: %v", err)
	}
	first := l.read(device, "execute_task")
	id := first.TaskID
	if id == "" || first.Command != "synthetic marker" {
		t.Fatal("bad dispatch")
	}
	l.write(device, wire.Envelope{Type: "task_progress", TaskID: id, Stdout: []byte("start\n")})
	l.state(id, task.Running)
	got := b.op("task.submit", labRequest(key))
	if got["task_id"] != id || got["status"] != "running" {
		t.Fatal("did not recover active record", got)
	}
	ref := handoffObj{"task_id": id}
	if out := b.op("task.inspect", ref); out["stdout"] != "start\n" {
		t.Fatal("missing progress", out)
	}
	for _, field := range []string{"command", "timeout_seconds"} {
		changed := labRequest(key)
		if field == "command" {
			changed[field] = "different"
		} else {
			changed[field] = 31
		}
		b.call("invoke", b.args("task.submit", changed), true)
	}
	l.write(device, wire.Envelope{Type: "result", TaskID: id, Stdout: []byte("start\n完成\n")})
	l.state(id, task.Succeeded)
	if final := b.op("task.submit", labRequest(key)); final["task_id"] != id || final["status"] != "succeeded" {
		t.Fatal(final)
	}
	page := b.op("task.output", handoffObj{"task_id": id, "stream": "stdout", "offset": 6})
	if page["data_base64"] != base64.StdEncoding.EncodeToString([]byte("完成\n")) || page["eof"] != true {
		t.Fatal(page)
	}
	if len(l.s.List("", 10)) != 1 {
		t.Fatal("unexpected extra record")
	}
	// A new request is the sentinel. Any extra dispatch would precede it.
	next := b.op("task.submit", labRequest("test-key-sentinel-02"))
	frame := l.read(device, "execute_task")
	if frame.TaskID == id || frame.TaskID != next["task_id"] {
		t.Fatal("unexpected second execution")
	}
	l.write(device, wire.Envelope{Type: "result", TaskID: frame.TaskID})
	l.state(frame.TaskID, task.Succeeded)
	// A separate gateway loads a read-only snapshot after both tasks settled.
	offline := newHandoffLab(t, dir).client("after-reopen")
	restored := offline.op("task.submit", labRequest(key))
	if restored["task_id"] != id || restored["stdout"] != "start\n完成\n" {
		t.Fatal("not recovered while offline", restored)
	}
	t.Log("lost response; recovered running task, terminal output and offline retry; changed requests rejected")
}

func TestOwnerHandoffDeviceLoss(t *testing.T) {
	l := newHandoffLab(t, t.TempDir())
	a, b := l.client("first"), l.client("second")
	device := l.connect()
	request := labRequest("test-key-device-loss")
	id := a.op("task.submit", request)["task_id"].(string)
	f := l.read(device, "execute_task")
	if f.Feature != "receipt-v1" || f.TransferID == "" || f.TaskID != id {
		t.Fatal("no receipt requested")
	}
	l.write(device, wire.Envelope{Type: "task_progress", TaskID: id, Stdout: []byte("partial")})
	l.state(id, task.Running)
	_ = device.CloseNow()
	l.state(id, task.Unknown)
	ref := handoffObj{"task_id": id}
	if out := b.op("task.inspect", ref); out["status"] != "unknown" || out["stdout"] != "partial" {
		t.Fatal("must preserve uncertainty", out)
	}
	if out := b.op("task.submit", request); out["task_id"] != id || out["status"] != "unknown" {
		t.Fatal("offline retry must not enqueue", out)
	}
	reconnected := l.connect()
	for _, match := range []bool{false, true} {
		ch := make(chan wire.Envelope, 1)
		go func() {
			_, raw, err := reconnected.Read(l.ctx)
			if err != nil {
				ch <- wire.Envelope{}
				return
			}
			q, _ := wire.Unmarshal(raw)
			key := q.TransferID
			if !match {
				key += "-different"
			}
			buf, _ := wire.Marshal(wire.Envelope{Type: "result", TaskID: q.TaskID, Feature: "receipt-v1", TransferID: key, Stdout: []byte("partial + complete")})
			_ = reconnected.Write(l.ctx, websocket.MessageBinary, buf)
			ch <- q
		}()
		out := b.op("task.inspect", ref)
		q := <-ch
		if q.Type != "task_lookup" || q.Command != id || q.TransferID != f.TransferID {
			t.Fatal("expected lookup only", q.Type)
		}
		if !match && out["status"] != "unknown" {
			t.Fatal("mismatched receipt accepted", out)
		}
		if match && (out["status"] != "succeeded" || out["stdout"] != "partial + complete") {
			t.Fatal("correct receipt lost", out)
		}
	}
	t.Log("device loss kept partial output; only a matching terminal receipt resolved unknown")
}
