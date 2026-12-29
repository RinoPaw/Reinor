package operation

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Response describes the JSON in the first text block. MCP image blocks and
// the execution receipt are independent of this application payload.
type Response struct {
	Kind   string
	Schema *jsonschema.Schema
	Errors map[string]string
}

func JSON[T any](kind string) Response {
	s, err := jsonschema.For[T](nil)
	if err != nil {
		panic(err)
	}
	return Response{Kind: kind, Schema: s}
}

func (o Response) WithError(code, hint string) Response {
	if o.Errors == nil {
		o.Errors = map[string]string{}
	}
	if _, ok := o.Errors[code]; ok {
		panic("duplicate error code: " + code)
	}
	o.Errors[code] = hint
	return o
}

func errorCatalog(spec Spec) map[string]string {
	codes := map[string]string{
		"INVALID_ARGUMENTS": "Check input_schema and argument types.",
		"WRONG_ENTRYPOINT":  "Select query for read or invoke for action.",
		"STALE_REVISION":    "Rediscover and review the new contract.",
		"HANDLER_ERROR":     "Check the target before retrying.",
		"OUTPUT_MISMATCH":   "Invalid result. Check the target before retrying.",
		"REJECTED":          "Check the request and preconditions.",
		"FAILED":            "Check the domain result for partial effects.",
		"OUTCOME_UNKNOWN":   "Verify the target or follow execution.recovery. Do not replay.",
	}
	if slices.Contains(spec.Requires, "online") {
		codes["DEVICE_OFFLINE"] = "Check device.inspect before dispatch."
		codes["PROVIDER_UNAVAILABLE"] = "Refresh device.capabilities and check requirements."
	}
	if spec.Execution.Dedup == GatewayKey {
		codes["REQUEST_CONFLICT"] = "Key already used for a different request."
		codes["INVALID_REQUEST_ID"] = "Check the request_id format."
		codes["JOURNAL_UNAVAILABLE"] = "Receipt store unavailable. Check execution state."
		codes["RECEIPT_WRITE_FAILED"] = "Action may have completed. Check the target."
	}
	for code, hint := range spec.Output.Errors {
		if code == "" || hint == "" || codes[code] != "" {
			panic("invalid or duplicate error code: " + code)
		}
		codes[code] = hint
	}
	return codes
}

// Branch on a declared machine code or typed execution evidence. Never put
// arbitrary command output, exception strings or URLs into a durable receipt.
func (d Definition) errorCode(rec Receipt, res *mcp.CallToolResult) string {
	var fallback string
	switch rec.State {
	case Rejected:
		fallback = "REJECTED"
	case Unknown:
		fallback = "OUTCOME_UNKNOWN"
	case Failed:
		fallback = "FAILED"
	default:
		return ""
	}
	if len(res.Content) > 0 {
		if t, ok := res.Content[0].(*mcp.TextContent); ok && t != nil {
			var fields struct{ Code, Error string }
			if json.Unmarshal([]byte(t.Text), &fields) == nil {
				if d.Errors[fields.Code] != "" {
					return fields.Code
				}
				if d.Errors[fields.Error] != "" {
					return fields.Error
				}
			}
		}
	}
	if code := strings.ToUpper(rec.Evidence); d.Errors[code] != "" {
		return code
	}
	return fallback
}

// Validate once per fresh non-error result, before journaling. Even a bad
// reply can follow a completed action. Never claim it was not dispatched.
func validPayload(res *mcp.CallToolResult, schema *jsonschema.Resolved) bool {
	if res == nil || len(res.Content) == 0 {
		return false
	}
	t, ok := res.Content[0].(*mcp.TextContent)
	if !ok || t == nil {
		return false
	}
	var body any
	return json.Unmarshal([]byte(t.Text), &body) == nil && schema.Validate(body) == nil
}
