package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RinoPaw/Reinor/internal/operation"
	"github.com/RinoPaw/Reinor/internal/wire"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestHTTPDisconnectCancelsDispatchedCommand(t *testing.T) {
	h := newHub()
	c, ctx := testDeviceSocket(t, h, "http-test", "linux", nil)
	m := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	reg := operation.New(false, h.operationAvailability)
	registerExecuteTool(m, h, reg)
	reg.Install(m)
	srv := httptest.NewServer(newMCPHandler(m))
	defer srv.Close()
	op := reg.Discover(operation.DiscoverArgs{Operation: "command.execute"})[0]
	data, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "invoke", "arguments": map[string]any{
			"operation": op.Name, "revision": op.Revision,
			"arguments": map[string]string{"device_id": "http-test", "command": "sleep 15"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	caller, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(caller, http.MethodPost, srv.URL, strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json,text/event-stream")
	done := make(chan struct{})
	go func() {
		defer close(done)
		if r, err := srv.Client().Do(req); err == nil {
			r.Body.Close()
		}
	}()
	f := readCommand(t, ctx, c)
	cancel()
	<-done
	got := readCommand(t, ctx, c)
	if f.Type != "execute" || got.Type != "cancel_task" || got.TaskID != f.TaskID {
		t.Fatalf("command=%+v cancellation=%+v", f, got)
	}
	sendTerminal(t, ctx, c, wire.Envelope{Type: "result", TaskID: f.TaskID, Error: "task cancelled"})
}
