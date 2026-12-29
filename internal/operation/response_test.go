package operation

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestResponseRevisionAndProjection(t *testing.T) {
	register := func(out Response) string {
		r := New(false, nil)
		Register(r, nil, Spec{Name: "sample.read", Effect: Read, Version: "1", Output: out}, &mcp.Tool{Name: "sample_read"}, func(context.Context, *mcp.CallToolRequest, sampleArgs) (*mcp.CallToolResult, any, error) {
			return success(sampleArgs{}), nil, nil
		})
		index := r.Discover(DiscoverArgs{})[0]
		if index.OutputSchema != nil || index.Errors != nil {
			t.Fatal("expanded index")
		}
		d := r.Discover(DiscoverArgs{Namespace: "sample"})[0]
		if d.OutputSchema == nil || d.Errors["INVALID_ARGUMENTS"] == "" || d.Revision != index.Revision {
			t.Fatal(d)
		}
		return d.Revision
	}
	a := JSON[sampleArgs]("test")
	v := register(a)
	if register(JSON[[]sampleArgs]("test")) == v {
		t.Fatal("output not versioned")
	}
	a.Errors = map[string]string{"TEST_ERROR": "Check sample."}
	if register(a) == v {
		t.Fatal("errors not versioned")
	}
}

func TestMalformedResponseIsUnknownAndNotReplayed(t *testing.T) {
	r := New(false, nil)
	if err := r.EnableJournal(nil, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	calls := 0
	Register(r, nil, Spec{Name: "sample.run", Effect: Action, Version: "1", Output: JSON[sampleArgs]("sample"), Execution: Policy{Dedup: GatewayKey, Recovery: "sample.inspect"}}, &mcp.Tool{Name: "sample_run"}, func(ctx context.Context, _ *mcp.CallToolRequest, _ sampleArgs) (*mcp.CallToolResult, any, error) {
		calls++
		Dispatched(ctx)
		return success(map[string]any{"name": 42}), nil, nil
	})
	e := r.entries["sample.run"]
	req := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: json.RawMessage(`{"name":"fixture","request_id":"fixture_request_0001"}`)}}
	for _, dup := range []bool{false, true} {
		res, err := e.call(context.Background(), req)
		if err != nil || !res.IsError {
			t.Fatal(res, err)
		}
		v := res.StructuredContent.(envelope)
		if v.Duplicate != dup || v.Execution.State != Unknown || v.Execution.ErrorCode != "OUTPUT_MISMATCH" || v.Execution.Recovery != "sample.inspect" {
			t.Fatal(v)
		}
	}
	if calls != 1 {
		t.Fatal("operation repeated")
	}
}

func TestOnlyDeclaredCodesEnterReceipt(t *testing.T) {
	d := Definition{Errors: map[string]string{"STALE_STATE": "Refresh", "NONZERO_EXIT": "Check command"}}
	for _, tc := range []struct {
		state               State
		evidence, raw, want string
	}{
		{Rejected, "precondition", "STALE_STATE", "STALE_STATE"},
		{Unknown, "outcome_unverified", "untrusted message", "OUTCOME_UNKNOWN"},
		{Failed, "nonzero_exit", "", "NONZERO_EXIT"},
		{Succeeded, "success", "STALE_STATE", ""},
	} {
		if got := d.errorCode(Receipt{State: tc.state, Evidence: tc.evidence}, success(map[string]string{"error": tc.raw})); got != tc.want {
			t.Fatal(got, tc)
		}
	}
}
