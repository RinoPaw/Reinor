package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/RinoPaw/Reinor/internal/capability"
	"github.com/RinoPaw/Reinor/internal/fileops"
	"github.com/RinoPaw/Reinor/internal/operation"
	"github.com/RinoPaw/Reinor/internal/wire"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestPrepareBatch(t *testing.T) {
	large := strings.Repeat("x", fileops.MaxBatchBytes)
	files, err := prepareBatch([]inlineFile{{Path: "/a", Content: large}})
	if err != nil || len(files) != 1 || len(files[0].Data) != len(large) {
		t.Fatalf("exact batch limit: %v", err)
	}
	payload := []byte{0, 1, 255}
	files, err = prepareBatch([]inlineFile{
		{Path: "/a", Content: "中文"},
		{Path: "/b", Encoding: "base64", Content: base64.StdEncoding.EncodeToString(payload)},
	})
	if err != nil || string(files[0].Data) != "中文" || !bytes.Equal(files[1].Data, payload) {
		t.Fatalf("mixed batch: %+v %v", files, err)
	}
	for i, bad := range [][]inlineFile{
		nil,
		make([]inlineFile, fileops.MaxFiles+1),
		{{Path: "/a", Content: large}, {Path: "/b", Content: "z"}},
		{{Path: "/a"}, {Path: "/a"}},
		{{Path: "/a", Encoding: "latin1"}},
		{{Path: "/a", Encoding: "base64", Content: "AA!"}},
		{{Path: "/a", Encoding: "base64", Content: "AB=="}},
		{{Path: "/a", Encoding: "base64", Content: "AA\n=="}},
		{{Path: "/a", Content: large[1:]}, {Path: "/b", Encoding: "base64", Content: "AAE="}},
	} {
		if _, err := prepareBatch(bad); err == nil {
			t.Fatalf("accepted bad batch %d", i)
		}
	}
}

func TestDeliveryOperationsMCP(t *testing.T) {
	h := newHub()
	m := mcp.NewServer(&mcp.Implementation{Name: "test-delivery", Version: "1"}, nil)
	reg := operation.New(false, h.operationAvailability)
	registerFileTools(m, h, reg)
	reg.Install(m)
	server := httptest.NewServer(newMCPHandler(m))
	defer server.Close()
	for name, args := range map[string]map[string]any{
		"file.write_batch": {"device_id": "offline", "files": []inlineFile{{Path: "/doc", Content: "hi"}}},
		"file.fetch":       {"device_id": "offline", "path": "/bin", "url": "https://example.com/test"},
	} {
		defs := reg.Discover(operation.DiscoverArgs{Operation: name})
		if len(defs) != 1 || defs[0].Effect != operation.Action || defs[0].InputSchema == nil {
			t.Fatalf("missing action: %s", name)
		}
		call := map[string]any{"operation": name, "revision": defs[0].Revision, "arguments": args}
		if got := testJoinMCP(t, server.URL+"/mcp", "query", call); got["code"] != "WRONG_ENTRYPOINT" {
			t.Fatalf("read route: %s %+v", name, got)
		}
		if got := testJoinMCP(t, server.URL+"/mcp", "invoke", call); got["error"] != "device offline" {
			t.Fatalf("failed to dispatch %s: %+v", name, got)
		}
	}
}

func TestDeliveryRequiresPermanentFeature(t *testing.T) {
	h := newHub()
	a := &agent{id: "test", fileTransfer: true}
	h.agents[a.id] = a
	for op, feature := range map[string]string{fileops.Fetch: capability.FileFetch, fileops.Batch: capability.FileBatch} {
		a.temporaryID, a.capabilities = "", nil
		f := wire.Envelope{Type: op}
		if _, err := h.fileRequest(context.Background(), a.id, f); err == nil || !strings.Contains(err.Error(), feature) {
			t.Fatalf("no capability: %v", err)
		}
		a.capabilities = []capability.Status{{ID: feature, Supported: true, Available: true}}
		a.temporaryID, a.temporaryExpiresAt = "session", time.Now().Add(time.Hour)
		if _, err := h.fileRequest(context.Background(), a.id, f); err == nil || err.Error() != "permanent device required" {
			t.Fatalf("temporary device: %v", err)
		}
	}
}
