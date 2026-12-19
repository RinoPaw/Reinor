package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RinoPaw/Reinor/internal/operation"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestDynamicModeRejectsCachedToolWithDiscoveryHint(t *testing.T) {
	h := newHub()
	m := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	reg := operation.New(false, h.operationAvailability)
	registerExecuteTool(m, h, reg)
	reg.Install(m)
	handler := newMCPHandler(m)
	for _, name := range []string{"execute_command", "discover"} {
		body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + name + `","arguments":{}}}`
		req := httptest.NewRequest("POST", "http://localhost/mcp", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json,text/event-stream")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		reply := res.Body.String()
		if res.Code != http.StatusOK || !strings.Contains(reply, "command.execute") ||
			(name == "execute_command") != strings.Contains(reply, "STALE_TOOL") {
			t.Fatalf("%s: %d %s", name, res.Code, reply)
		}
	}
}
