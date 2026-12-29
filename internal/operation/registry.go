package operation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"sort"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type Effect string

const (
	Read   Effect = "read"
	Action Effect = "action"
)

type Definition struct {
	// Device-specific diagnostics are added to a copy only, outside the operation revision.
	Details      any                `json:"details,omitempty"`
	Name         string             `json:"name"`
	Revision     string             `json:"revision"`
	Description  string             `json:"description"`
	Effect       Effect             `json:"effect"`
	Requires     []string           `json:"requires,omitempty"`
	InputSchema  *jsonschema.Schema `json:"input_schema,omitempty"`
	OutputSchema *jsonschema.Schema `json:"output_schema,omitempty"`
	Errors       map[string]string  `json:"errors,omitempty"`
	Provider     Provider           `json:"provider,omitempty"`
	Output       string             `json:"output"`
	Execution    *Policy            `json:"execution,omitempty"`
	Reason       string             `json:"reason,omitempty"`
}
type Provider string

const (
	Ready       Provider = "ready"
	Unavailable Provider = "unavailable"
	Unsupported Provider = "unsupported"
	Unverified  Provider = "unknown"
)

var leaf = regexp.MustCompile("^[a-z][a-z0-9_]*[.][a-z][a-z0-9_]*$")

type Spec struct {
	Output    Response
	Execution Policy
	// Restrict the shared typed request to fields relevant to one leaf.
	Fields   string
	Required string
	Name     string
	Effect   Effect
	Requires []string
	// Change Version when semantics change without an input schema change.
	Version string
}
type entry struct {
	definition Definition
	nativeName string
	call       mcp.ToolHandler
}

// One immutable observation per discover, even if the device reconnects
// halfway through projecting the registry.
type Resolve func(*Definition) (Provider, string)
type Availability func(device string) Resolve
type Registry struct {
	ledger       *journal
	entries      map[string]entry
	native       bool
	availability Availability
}

func New(native bool, availability Availability) *Registry {
	return &Registry{entries: map[string]entry{}, native: native, availability: availability}
}
func Register[T any](r *Registry, server *mcp.Server, spec Spec, tool *mcp.Tool, handler mcp.ToolHandlerFor[T, any]) {
	if !leaf.MatchString(spec.Name) || (spec.Effect != Read && spec.Effect != Action) || spec.Version == "" {
		panic("invalid operation definition")
	}
	if _, ok := r.entries[spec.Name]; ok {
		panic("duplicate operation: " + spec.Name)
	}
	schema, err := jsonschema.For[T](nil)
	if err != nil {
		panic(err)
	}
	if spec.Fields != "" {
		props := map[string]*jsonschema.Schema{}
		for _, field := range strings.Fields(spec.Fields) {
			if schema.Properties[field] == nil {
				panic("unknown argument " + field + " in " + spec.Name)
			}
			props[field] = schema.Properties[field]
		}
		schema.Properties = props
		schema.Required = strings.Fields(spec.Required)
		for _, field := range schema.Required {
			if props[field] == nil {
				panic("missing required field " + field)
			}
		}
	}
	if spec.Execution.Dedup == GatewayKey {
		if spec.Effect != Action || schema.Properties["request_id"] != nil {
			panic("invalid request_id binding")
		}
		schema.Properties["request_id"] = &jsonschema.Schema{Type: "string", Pattern: validKey.String(), Description: "Optional fresh random ID (16..80 URL-safe characters). Reuse with identical arguments for the receipt only. Query execution.inspect within 24 hours."}
	}
	if spec.Output.Kind == "" || spec.Output.Schema == nil {
		panic("missing output contract: " + spec.Name)
	}
	schema.AdditionalProperties = &jsonschema.Schema{Not: &jsonschema.Schema{}}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		panic(err)
	}
	validatedOutput, err := spec.Output.Schema.Resolve(nil)
	if err != nil {
		panic(err)
	}
	d := Definition{Output: spec.Output.Kind, OutputSchema: spec.Output.Schema, Errors: errorCatalog(spec), Execution: &spec.Execution, Name: spec.Name, Description: tool.Description, Effect: spec.Effect, Requires: spec.Requires, InputSchema: schema}
	b, err := json.Marshal(struct {
		Definition
		Version string
	}{d, spec.Version})
	if err != nil {
		panic(err)
	}
	hash := sha256.Sum256(b)
	d.Revision = hex.EncodeToString(hash[:])
	r.entries[d.Name] = entry{definition: d, nativeName: tool.Name, call: func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		raw := req.Params.Arguments
		var obj map[string]any
		if len(raw) == 0 {
			raw = []byte("{}")
		}
		if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
			return rejected(d.Name, "INVALID_ARGUMENTS", "arguments must be an object"), nil
		}
		if err := resolved.Validate(obj); err != nil {
			return rejected(d.Name, "INVALID_ARGUMENTS", err.Error()), nil
		}
		var args T
		if err := json.Unmarshal(raw, &args); err != nil {
			return rejected(d.Name, "INVALID_ARGUMENTS", err.Error()), nil
		}
		// Fingerprint what the typed handler receives. Keep the request key
		// separate so equivalent representations produce the same fingerprint.
		return r.execute(ctx, d, obj["request_id"], args, func(c context.Context) (*mcp.CallToolResult, any, error) {
			res, v, err := handler(c, req, args)
			if err == nil && (res == nil || !res.IsError) && !validPayload(res, validatedOutput) {
				return Report(failure("OUTPUT_MISMATCH", "unexpected response shape; check target before continuing"), Unknown, "output_mismatch", ""), nil, nil
			}
			return res, v, err
		})
	}}
	if r.native {
		t := *tool
		t.InputSchema = schema
		t.Annotations = annotations(spec.Effect == Read)
		server.AddTool(&t, r.entries[d.Name].call)
	}
}
func annotations(read bool) *mcp.ToolAnnotations {
	destructive := !read
	return &mcp.ToolAnnotations{ReadOnlyHint: read, DestructiveHint: &destructive}
}
func failure(code, message string) *mcp.CallToolResult {
	b, _ := json.Marshal(map[string]string{"code": code, "error": message})
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}
}
func success(value any) *mcp.CallToolResult {
	b, _ := json.Marshal(value)
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}
}

type DiscoverArgs struct {
	IfRevision string `json:"if_revision,omitempty"`
	Namespace  string `json:"namespace,omitempty"`
	Operation  string `json:"operation,omitempty"`
	DeviceID   string `json:"device_id,omitempty"`
}

func (r *Registry) Discover(args DiscoverArgs) []Definition {
	var resolve Resolve
	if args.DeviceID != "" && r.availability != nil {
		resolve = r.availability(args.DeviceID)
	}
	out := make([]Definition, 0, len(r.entries))
	for name, e := range r.entries {
		if args.Namespace != "" && !strings.HasPrefix(name, args.Namespace+".") {
			continue
		}
		if args.Operation != "" && args.Operation != name {
			continue
		}
		d := e.definition

		compact := args.Namespace == "" && args.Operation == ""
		if compact {
			d.InputSchema = nil
			d.OutputSchema = nil
			d.Errors = nil
			d.Execution = nil
		}
		if resolve != nil && len(d.Requires) > 0 {
			provider, reason := resolve(&d)
			d.Provider = provider
			d.Reason = reason
		}
		if compact {
			d.Details = nil
		}
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Providers is the device projection of the same registered leaves.
func (r *Registry) Providers(device string) map[string]Provider {
	out := map[string]Provider{}
	for _, d := range r.Discover(DiscoverArgs{DeviceID: device}) {
		if d.Provider != "" {
			out[d.Name] = d.Provider
		}
	}
	return out
}
