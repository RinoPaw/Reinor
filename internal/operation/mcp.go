package operation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type CallArgs struct {
	Operation string          `json:"operation"`
	Revision  string          `json:"revision"`
	Arguments json.RawMessage `json:"arguments"`
}

// Give text-only and structured-only clients the same corrective action.
// Never copy caller arguments into a discovery response or retry a write.
func rediscover(d Definition, code string) *mcp.CallToolResult {
	target := "query"
	if d.Effect == Action {
		target = "invoke"
	}
	hint := map[string]any{
		"operation": d.Name, "entrypoint": target, "revision": d.Revision,
		"discover": map[string]string{"operation": d.Name}, "dispatched": false,
		"input_schema": d.InputSchema,
	}
	msg := "Not dispatched. Refresh tools/list if needed, call discover for " + d.Name + ", review the current contract before using " + target + ". Never automatically replay an action."
	body := map[string]any{"code": code, "error": msg, "recovery": "discover", "output": hint}
	if code == "STALE_REVISION" {
		body["current"] = d
	}
	res := success(body)
	res.IsError = true
	res.StructuredContent = envelope{Execution: Receipt{ID: executionID(), Name: d.Name, State: Rejected, Evidence: code, ErrorCode: code, Recovery: "discover"}, Output: hint}
	return res
}

func (r *Registry) call(ctx context.Context, req *mcp.CallToolRequest, effect Effect) (res *mcp.CallToolResult, err error) {
	var args CallArgs
	var obj map[string]json.RawMessage
	if json.Unmarshal(req.Params.Arguments, &obj) != nil || len(obj) != 3 || json.Unmarshal(req.Params.Arguments, &args) != nil || args.Operation == "" || args.Revision == "" || len(args.Arguments) == 0 {
		return rejected("", "INVALID_ARGUMENTS", "operation, revision and arguments are required"), nil
	}
	e, ok := r.entries[args.Operation]
	if !ok {
		return rejected("", "UNKNOWN_OPERATION", "rediscover available operations"), nil
	}
	d := e.definition
	defer func() {
		state := Unknown
		if res != nil {
			if v, ok := res.StructuredContent.(envelope); ok {
				state = v.Execution.State
			}
		}
		log.Printf("dynamic operation=%s effect=%s state=%s", d.Name, effect, state)
	}()
	if d.Effect != effect {
		return rediscover(d, "WRONG_ENTRYPOINT"), nil
	}
	if args.Revision != d.Revision {
		return rediscover(d, "STALE_REVISION"), nil
	}
	inner := *req
	params := *req.Params
	params.Name = d.Name
	params.Arguments = args.Arguments
	inner.Params = &params
	return e.call(ctx, &inner)
}

// A connector may still advertise names cached before dynamic mode. Reject
// those calls before dispatch, without reviving a second execution path.
func (r *Registry) rejectCachedTools(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		if call, ok := req.(*mcp.CallToolRequest); ok && method == "tools/call" && call.Params != nil {
			for _, entry := range r.entries {
				if entry.nativeName == "" || call.Params.Name != entry.nativeName {
					continue
				}
				d := entry.definition
				log.Printf("mcp cached_tool operation=%s dispatched=false", d.Name)
				return rediscover(d, "STALE_TOOL"), nil
			}
		}
		return next(ctx, method, req)
	}
}

func (r *Registry) Install(server *mcp.Server) {
	if !r.native {
		server.AddReceivingMiddleware(r.rejectCachedTools)
	}
	mcp.AddTool(server, &mcp.Tool{Name: "discover", Description: "Discover Gateway operations. The index groups actions by object. Filter by namespace or operation for input_schema, output_schema (first JSON text block), errors (execution.error_code), execution policy and revisions. Device availability is advisory. Use query for read operations and invoke for actions.", Annotations: annotations(true)}, func(_ context.Context, _ *mcp.CallToolRequest, args DiscoverArgs) (*mcp.CallToolResult, any, error) {
		defs := r.Discover(args)
		data, _ := json.Marshal(defs)
		digest := sha256.Sum256(data)
		revision := hex.EncodeToString(digest[:])
		if args.IfRevision == revision {
			return success(map[string]any{"catalog_revision": revision, "unchanged": true}), nil, nil
		}
		catalog := map[string]any{"operations": defs, "catalog_revision": revision}
		if args.Namespace == "" && args.Operation == "" {
			tree := map[string][]string{}
			for _, d := range defs {
				object, action, _ := strings.Cut(d.Name, ".")
				tree[object] = append(tree[object], action)
			}
			catalog["tree"] = tree
		}
		return success(catalog), nil, nil
	})
	schema := &jsonschema.Schema{Type: "object", Properties: map[string]*jsonschema.Schema{"operation": {Type: "string"}, "revision": {Type: "string"}, "arguments": {Type: "object"}}, Required: []string{"operation", "revision", "arguments"}, AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}}}
	for _, effect := range []Effect{Read, Action} {
		name, desc := "query", "Execute a discovered read-only operation with its exact revision and arguments."
		if effect == Action {
			name, desc = "invoke", "Execute a discovered action with its exact revision and arguments. May modify remote devices or disclose data; inspect the operation description and obtain required user confirmation."
		}
		server.AddTool(&mcp.Tool{Name: name, Description: desc, InputSchema: schema, Annotations: annotations(effect == Read)}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return r.call(ctx, req, effect)
		})
	}
}
