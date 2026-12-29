package operation

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const sampleKey = "fixture_request_0001"

func TestSingleExecutionAcrossEntrypointsAndRestart(t *testing.T) {
	dir := t.TempDir()
	started, release := make(chan struct{}), make(chan struct{})
	var count atomic.Int32
	setup := func() *Registry {
		r := New(false, nil)
		if err := r.EnableJournal(nil, dir); err != nil {
			t.Fatal(err)
		}
		Register(r, nil, Spec{Name: "sample.run", Version: "1", Effect: Action, Output: JSON[sampleArgs]("verified"), Execution: Policy{Dedup: GatewayKey, Recovery: "sample.inspect"}}, &mcp.Tool{Name: "run_sample"}, func(ctx context.Context, _ *mcp.CallToolRequest, args sampleArgs) (*mcp.CallToolResult, any, error) {
			if count.Add(1) == 1 {
				close(started)
				<-release
			}
			Dispatched(ctx)
			res := success(args)
			res.Content = append(res.Content, &mcp.ImageContent{MIMEType: "image/jpeg", Data: []byte("private-media")})
			return res, nil, nil
		})
		return r
	}
	r := setup()
	invoke := func(r *Registry, raw string, native bool) *mcp.CallToolResult {
		e := r.entries["sample.run"]
		req := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: []byte(raw)}}
		if native {
			v, _ := e.call(context.Background(), req)
			return v
		}
		req.Params.Arguments, _ = json.Marshal(CallArgs{e.definition.Name, e.definition.Revision, json.RawMessage(raw)})
		v, _ := r.call(context.Background(), req, Action)
		return v
	}
	raw := `{"name":"private-command","request_id":"fixture_request_0001"}`
	first := make(chan *mcp.CallToolResult, 1)
	go func() { first <- invoke(r, raw, true) }()
	select {
	case <-started:
	case v := <-first:
		t.Fatal(v)
	case <-time.After(3 * time.Second):
		t.Fatal("dispatch blocked")
	}
	dup := invoke(r, raw, false).StructuredContent.(envelope)
	if !dup.Duplicate || dup.Execution.State != Running || dup.Execution.ID == "" {
		t.Fatal(dup)
	}
	// A fresh process has no proof the claimed operation finished.
	orphan := invoke(setup(), raw, false).StructuredContent.(envelope)
	if !orphan.Duplicate || orphan.Execution.State != Unknown || orphan.Execution.ID != dup.Execution.ID {
		t.Fatal(orphan)
	}
	close(release)
	done := <-first
	receipt := done.StructuredContent.(envelope)
	if len(done.Content) != 2 || receipt.Execution.State != Succeeded || receipt.Execution.ID != dup.Execution.ID {
		t.Fatal(done)
	}
	again := invoke(setup(), `{"request_id":"fixture_request_0001","name":"private-command"}`, false)
	if again.StructuredContent.(envelope).Execution != receipt.Execution || len(again.Content) != 1 || strings.Contains(again.Content[0].(*mcp.TextContent).Text, "private") {
		t.Fatal(again)
	}
	for _, bad := range []string{strings.Replace(raw, "private-command", "other", 1), strings.Replace(raw, sampleKey, "short", 1)} {
		res := invoke(r, bad, true)
		if !res.IsError || res.StructuredContent.(envelope).Execution.State != Rejected {
			t.Fatal(res)
		}
	}
	path := r.ledger.path(sampleKey)
	data, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(data), "private") || strings.Contains(string(data), sampleKey) {
		t.Fatal("invalid or sensitive receipt", err)
	}
	if err = os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if !invoke(setup(), raw, false).IsError || count.Load() != 1 {
		t.Fatal("unreadable claim authorized a replay")
	}
}

func TestExpiredAndInterruptedReceipt(t *testing.T) {
	r := New(false, nil)
	if err := r.EnableJournal(nil, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	d := Definition{Name: "sample.run", Execution: &Policy{Dedup: GatewayKey, Recovery: "sample.inspect"}}
	invoke := func(dispatch bool) *mcp.CallToolResult {
		res, _ := r.execute(context.Background(), d, sampleKey, sampleArgs{}, func(ctx context.Context) (*mcp.CallToolResult, any, error) {
			if dispatch {
				Dispatched(ctx)
			}
			return failure("STOP", "interrupted"), nil, nil
		})
		return res
	}
	first := invoke(true).StructuredContent.(envelope)
	if first.Execution.State != Unknown || first.Execution.Recovery != "sample.inspect" {
		t.Fatal(first)
	}
	rec, err := r.ledger.load(sampleKey)
	if err != nil {
		t.Fatal(err)
	}
	rec.Until = time.Now().Add(-time.Second)
	if err = r.ledger.save(sampleKey, rec); err != nil {
		t.Fatal(err)
	}
	again := invoke(false).StructuredContent.(envelope)
	if again.Duplicate || again.Execution.State != Rejected || first.Execution.ID == again.Execution.ID {
		t.Fatal(again)
	}
}

func TestContractRevisionIncludesPolicy(t *testing.T) {
	revision := func(timeout int64) string {
		r := New(false, nil)
		Register(r, nil, Spec{Output: JSON[sampleArgs]("sample"), Name: "sample.run", Version: "1", Effect: Action, Execution: Policy{WorkMS: timeout}}, &mcp.Tool{Name: "sample_run"}, func(context.Context, *mcp.CallToolRequest, sampleArgs) (*mcp.CallToolResult, any, error) {
			return nil, nil, nil
		})
		d := r.Discover(DiscoverArgs{Operation: "sample.run"})[0]
		if d.Execution.WorkMS != timeout || r.Discover(DiscoverArgs{})[0].Execution != nil {
			t.Fatal(d)
		}
		return d.Revision
	}
	if revision(10) == revision(20) {
		t.Fatal("policy change did not invalidate revision")
	}
}
