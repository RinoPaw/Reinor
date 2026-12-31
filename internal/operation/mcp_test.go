package operation

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestStableMCPContract(t *testing.T) {
	ctx := context.Background()
	var baseline []byte
	for _, version := range []string{"1", "2"} {
		server := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
		r := New(false, nil)
		calls := 0
		handler := func(_ context.Context, _ *mcp.CallToolRequest, args sampleArgs) (*mcp.CallToolResult, any, error) {
			calls++
			return success(args), nil, nil
		}
		Register(r, server, Spec{Output: JSON[sampleArgs]("sample"), Name: "sample.read", Effect: Read, Version: "1"}, &mcp.Tool{Name: "sample_read", Description: "Read sample"}, handler)
		if version == "2" {
			Register(r, server, Spec{Output: JSON[sampleArgs]("sample"), Name: "sample.new", Effect: Action, Version: "1"}, &mcp.Tool{Name: "sample_new", Description: "New action"}, handler)
		}
		r.Install(server)
		st, ct := mcp.NewInMemoryTransports()
		session, err := server.Connect(ctx, st, nil)
		if err != nil {
			t.Fatal(err)
		}
		client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1"}, nil)
		cs, err := client.Connect(ctx, ct, nil)
		if err != nil {
			session.Close()
			t.Fatal(err)
		}
		listed, err := cs.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(listed.Tools) != 3 {
			t.Fatalf("expected 3 fixed tools, got %d", len(listed.Tools))
		}
		current, err := json.Marshal(listed.Tools)
		if err != nil {
			t.Fatal(err)
		}
		if baseline == nil {
			baseline = current
		} else if string(current) != string(baseline) {
			t.Fatal("fixed MCP contract changed after adding an operation")
		}
		native, name, target := "sample_read", "sample.read", "query"
		if version == "2" {
			native, name, target = "sample_new", "sample.new", "invoke"
		}
		stale, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: native, Arguments: map[string]any{"name": "cached"}})
		if err != nil || !stale.IsError || calls != 0 {
			t.Fatalf("cached tool executed: %+v %v", stale, err)
		}
		raw, err := json.Marshal(stale.StructuredContent)
		var hint struct {
			Execution Receipt        `json:"execution"`
			Output    map[string]any `json:"output"`
		}
		if err != nil || json.Unmarshal(raw, &hint) != nil || hint.Execution.ErrorCode != "STALE_TOOL" || hint.Execution.Recovery != "discover" || hint.Execution.Name != name || hint.Output["entrypoint"] != target || hint.Output["dispatched"] != false || hint.Output["input_schema"] == nil || hint.Output["revision"] == nil || hint.Output["discover"].(map[string]any)["operation"] != name {
			t.Fatalf("missing rediscovery advice: %s", raw)
		}
		index, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "discover", Arguments: map[string]any{}})
		if err != nil || index.IsError {
			t.Fatal(err, index)
		}
		var catalogIndex struct {
			Tree map[string][]string `json:"tree"`
		}
		if err = json.Unmarshal([]byte(index.Content[0].(*mcp.TextContent).Text), &catalogIndex); err != nil {
			t.Fatal(err)
		}
		actions := catalogIndex.Tree["sample"]
		if version == "1" && (len(actions) != 1 || actions[0] != "read") || version == "2" && (len(actions) != 2 || actions[0] != "new" || actions[1] != "read") {
			t.Fatal(catalogIndex)
		}
		if version == "2" {
			out, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "discover", Arguments: map[string]any{"operation": "sample.new"}})
			if err != nil || out.IsError {
				t.Fatalf("discover: %+v %v", out, err)
			}
			var catalog struct {
				Operations []Definition `json:"operations"`
			}
			if err = json.Unmarshal([]byte(out.Content[0].(*mcp.TextContent).Text), &catalog); err != nil || len(catalog.Operations) != 1 {
				t.Fatalf("catalog: %+v %v", catalog, err)
			}
			out, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "invoke", Arguments: map[string]any{"operation": "sample.new", "revision": catalog.Operations[0].Revision, "arguments": map[string]any{"name": "discovered"}}})
			if err != nil || out.IsError {
				t.Fatalf("invoke: %+v %v", out, err)
			}
			var value sampleArgs
			if err = json.Unmarshal([]byte(out.Content[0].(*mcp.TextContent).Text), &value); err != nil || value.Name != "discovered" {
				t.Fatalf("unexpected output: %+v %v", value, err)
			}
		}
		cs.Close()
		session.Close()
	}
}
