package operation

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type State string

const (
	Accepted  State = "accepted"
	Running   State = "running"
	Rejected  State = "rejected"
	Succeeded State = "succeeded"
	Failed    State = "failed"
	Cancelled State = "cancelled"
	Unknown   State = "unknown"
)

// Policy describes independent budgets. In particular, a reply timeout is
// not a deadline for a submitted task or for publication of a file.
type Policy struct {
	DispatchMS int64  `json:"dispatch_timeout_ms,omitempty"`
	WorkMS     int64  `json:"work_timeout_ms,omitempty"`
	MaxWorkMS  int64  `json:"max_work_ms,omitempty"`
	QueueMS    int64  `json:"queue_timeout_ms,omitempty"`
	Dedup      string `json:"deduplication,omitempty"`
	Recovery   string `json:"recovery,omitempty"`
}

func executionID() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Receipt carries evidence of progress independently of MCP transport success.
type Receipt struct {
	ID        string `json:"execution_id"`
	Name      string `json:"operation"`
	State     State  `json:"state"`
	Evidence  string `json:"evidence"`
	Elapsed   int64  `json:"elapsed_ms"`
	Recovery  string `json:"recovery,omitempty"`
	ErrorCode string `json:"error_code,omitempty"`
	// Only server-generated handles may be persisted. Never payloads or URLs.
	Handle string `json:"handle,omitempty"`
}
type trace struct {
	dispatched atomic.Bool
}
type traceKey struct{}

func Dispatched(ctx context.Context) {
	if t, _ := ctx.Value(traceKey{}).(*trace); t != nil {
		t.dispatched.Store(true)
	}
}

// Report records the domain verdict while the typed handler still knows
// what its evidence means. Never infer it from free-form MCP text.
func Report(r *mcp.CallToolResult, state State, evidence string, handle string) *mcp.CallToolResult {
	r.StructuredContent = Receipt{State: state, Evidence: evidence, Handle: handle}
	return r
}

type envelope struct {
	Execution Receipt `json:"execution"`
	Duplicate bool    `json:"duplicate,omitempty"`
	Output    any     `json:"output,omitempty"`
}

func rejected(name, code, msg string) *mcp.CallToolResult {
	r := failure(code, msg)
	r.StructuredContent = envelope{Execution: Receipt{ID: executionID(), Name: name, State: Rejected, Evidence: code, ErrorCode: code}}
	return r
}

func (r *Registry) execute(ctx context.Context, d Definition, requestID any, args any, call func(context.Context) (*mcp.CallToolResult, any, error)) (*mcp.CallToolResult, error) {
	start := time.Now()
	id := executionID()
	var key string
	if d.Execution.Dedup == GatewayKey {
		key, _ = requestID.(string)
	}
	if key != "" {
		if r.ledger == nil {
			return rejected(d.Name, "JOURNAL_UNAVAILABLE", "execution journal disabled"), nil
		}
		previous, code := r.ledger.claim(key, d, args, id)
		if code != "" {
			return rejected(d.Name, code, "request not dispatched"), nil
		}
		if previous != nil {
			v := envelope{Execution: *previous, Duplicate: true}
			res := success(v)
			res.StructuredContent = v
			res.IsError = previous.State == Failed || previous.State == Rejected || previous.State == Unknown
			return res, nil
		}
	}
	t := &trace{}
	result, output, err := call(context.WithValue(ctx, traceKey{}, t))
	if err != nil {
		result = failure("HANDLER_ERROR", err.Error())
	}
	if result == nil {
		result = &mcp.CallToolResult{}
	}
	receipt, ok := result.StructuredContent.(Receipt)
	if !ok {
		if output == nil {
			output = result.StructuredContent
		}
		receipt.State, receipt.Evidence = Succeeded, d.Output
		if result.IsError {
			receipt.State, receipt.Evidence = Rejected, "not_dispatched"
			if t.dispatched.Load() || err != nil {
				receipt.State, receipt.Evidence = Unknown, "outcome_unverified"
			}
		}
	}
	receipt.ErrorCode = d.errorCode(receipt, result)
	receipt.ID = id
	receipt.Name = d.Name
	receipt.Elapsed = time.Since(start).Milliseconds()
	if receipt.State != Succeeded && receipt.State != Cancelled && receipt.Recovery == "" {
		receipt.Recovery = d.Execution.Recovery
	}
	if receipt.Recovery == "execution.inspect" {
		// The caller already has this receipt. Only a caller missing the reply
		// would need to look it up.
		receipt.Recovery = ""
	}
	if key != "" && !r.ledger.finish(key, receipt) {
		// The initial claim still prevents a repeat, including after restart.
		receipt.State, receipt.Evidence = Unknown, "receipt_write_failed"
		receipt.Recovery = d.Execution.Recovery
		receipt.ErrorCode = "RECEIPT_WRITE_FAILED"
		result.Content = append(result.Content, &mcp.TextContent{Text: "Receipt storage failed. Check the outcome before continuing."})
		result.IsError = true
	}
	result.StructuredContent = envelope{Execution: receipt, Output: output}
	return result, nil
}
