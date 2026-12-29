package main

import (
	"strings"

	"github.com/RinoPaw/Reinor/internal/capability"
	"github.com/RinoPaw/Reinor/internal/fileops"
	"github.com/RinoPaw/Reinor/internal/operation"
	"github.com/RinoPaw/Reinor/internal/task"
	"github.com/RinoPaw/Reinor/internal/upgrade"
	"github.com/google/jsonschema-go/jsonschema"
)

// Reuse wire-facing Go records whenever possible. Extensible maps from the
// platform backends only require fields guaranteed across implementations.
type schema = jsonschema.Schema
type fields = map[string]*schema

func object(required string, props fields) *schema {
	return &schema{Type: "object", Required: strings.Fields(required), Properties: props}
}
func array(item *schema) *schema         { return &schema{Type: "array", Items: item} }
func either(variants ...*schema) *schema { return &schema{AnyOf: variants} }
func shape[T any]() *schema              { return operation.JSON[T]("").Schema }
func reply(kind string, s *schema) operation.Response {
	return operation.Response{Kind: kind, Schema: s}
}

// device.list combines persisted inventory, live telemetry and optional
// feature diagnostics. Offline devices may have no last observation.
func deviceResponse(kind string) operation.Response {
	caps := shape[[]capability.Status]()
	props := fields{"device_id": shape[string](), "capabilities": caps, "advertised_capabilities": shape[[]capability.Status](), "ui_problem": shape[uiProblem]()}
	if kind == "providers" {
		props["observed_at"] = shape[string]()
		props["providers"] = shape[map[string]operation.Provider]()
		props["providers"].AdditionalProperties.Enum = []any{string(operation.Ready), string(operation.Unverified), string(operation.Unavailable), string(operation.Unsupported)}
		return reply(kind, object("device_id observed_at capabilities providers", props))
	}
	props["last_seen"] = shape[*string]()
	props["success_rate_24h"] = shape[*float64]()
	props["online"] = shape[bool]()
	for _, k := range strings.Fields("state display_name connected_at last_disconnect last_disconnect_reason") {
		props[k] = shape[string]()
	}
	for _, k := range strings.Fields("reconnects_since_gateway_start commands_24h failed_24h consecutive_failures in_flight") {
		props[k] = shape[int]()
	}
	props["heartbeat_rtt_ms"] = shape[float64]()
	required := "device_id online"
	if kind == "inventory" {
		for _, k := range strings.Fields("os temporary_request_id expires_at capabilities_observed_at") {
			props[k] = shape[string]()
		}
		props["command_slots"] = shape[int]()
		props["file_transfer"] = shape[bool]()
		return reply(kind, array(object(required+" os", props)))
	}
	return reply(kind, object(required+" state last_seen", props))
}

func commandResponse() operation.Response {
	out := operation.JSON[commandResult]("exit_code")
	out.Errors = map[string]string{"NONZERO_EXIT": "Read exit_code and stderr.", "DEADLINE_EXCEEDED": "Inspect the target before retrying."}
	return out
}

type commandResult struct {
	TaskID   string `json:"task_id"`
	DeviceID string `json:"device_id"`
	ExitCode int32  `json:"exit_code"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	Error    string `json:"error"`
}

func taskResponse() operation.Response {
	out := operation.JSON[task.Record]("task_record")
	out.Errors = map[string]string{"TIMED_OUT": "Inspect retained output with task.output."}
	return out
}

func batchResponse() operation.Response {
	out := operation.JSON[batchResult]("file_receipts")
	out.Errors = map[string]string{"PARTIAL_WRITE": "Inspect each file receipt. Do not resend the whole batch.", "NO_FILES_WRITTEN": "Check the per-file errors."}
	return out
}

type batchResult struct {
	Written int              `json:"written"`
	Files   []fileops.Result `json:"files"`
}

func transferResponse() operation.Response {
	out := operation.JSON[v2Record]("transfer_record")
	out.Schema.Properties["url"].Description = "Short-lived bearer URL. Keep private."
	return out
}

func releaseResponse(action string) operation.Response {
	s := shape[upgrade.State]()
	if action != "status" {
		s = either(s, object("queued release", fields{"queued": shape[string](), "release": shape[string]()}))
	}
	out := reply("release_phase", s)
	if action == "apply" {
		out.Errors = map[string]string{"ROLLED_BACK": "Inspect the active version."}
	}
	return out
}

type joinOutcome struct {
	ID       string `json:"request_id"`
	DeviceID string `json:"device_id"`
	State    string `json:"state"`
}
type transferCancellation struct {
	Status string `json:"status"`
}
type uploadSession struct {
	ID         string `json:"transfer_id"`
	Path       string `json:"path"`
	Size       uint64 `json:"size"`
	ChunkBytes int    `json:"chunk_bytes"`
}
type chunkAck struct {
	ID   string `json:"transfer_id"`
	Next uint64 `json:"next_offset"`
	Size uint64 `json:"size"`
}
type verifiedFile struct {
	Path   string `json:"path"`
	Size   uint64 `json:"size"`
	SHA256 string `json:"sha256"`
}
type abortResult struct {
	Aborted bool `json:"aborted"`
}
type fileDigest struct {
	Size   uint64 `json:"size"`
	SHA256 string `json:"sha256"`
}
type downloadChunk struct {
	Offset uint64 `json:"offset"`
	Size   uint64 `json:"size"`
	Data   string `json:"data_base64"`
	SHA256 string `json:"sha256_chunk"`
}
