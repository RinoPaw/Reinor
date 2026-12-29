package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/RinoPaw/Reinor/internal/execution"
	"github.com/RinoPaw/Reinor/internal/operation"
	"github.com/RinoPaw/Reinor/internal/wire"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const maxFileChunk = 128 << 10

type fileStartArgs struct {
	DeviceID string `json:"device_id" jsonschema:"Enrolled device ID from list_devices"`
	Path     string `json:"path" jsonschema:"Absolute destination path on the device; existing files cannot be overwritten"`
	Size     uint64 `json:"size" jsonschema:"Exact file size in bytes (maximum 4 GiB)"`
	SHA256   string `json:"sha256" jsonschema:"SHA-256 hex digest of the complete file"`
}
type fileChunkArgs struct {
	DeviceID   string `json:"device_id"`
	TransferID string `json:"transfer_id"`
	Offset     uint64 `json:"offset" jsonschema:"Byte offset; must match next_offset from the previous response"`
	DataBase64 string `json:"data_base64" jsonschema:"Base64-encoded raw binary chunk, max 128 KiB decoded"`
}
type fileTransferArgs struct {
	DeviceID   string `json:"device_id"`
	TransferID string `json:"transfer_id"`
}
type filePathArgs struct {
	DeviceID string `json:"device_id"`
	Path     string `json:"path" jsonschema:"Absolute path on the enrolled device"`
}
type fileReadArgs struct {
	DeviceID string `json:"device_id"`
	Path     string `json:"path" jsonschema:"Absolute path on the enrolled device"`
	Offset   uint64 `json:"offset" jsonschema:"Byte offset to read; each response returns at most 128 KiB"`
}

func newRequestID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// fileRequest reuses the existing agent task/response channel. Only an Agent
// that explicitly advertises file-v1 receives file operations, so older
// deployed agents fail fast instead of silently timing out.
func (h *hub) fileRequest(ctx context.Context, deviceID string, frame wire.Envelope) (wire.Envelope, error) {
	r, err := h.dispatch(ctx, deviceID, frame, execution.File)
	if err != nil {
		return r, err
	}
	if r.Error != "" {
		return r, errors.New(r.Error)
	}
	if r.Type != "file_result" {
		return wire.Envelope{}, errors.New("invalid agent response type")
	}
	return r, nil
}

func registerFileTools(m *mcp.Server, h *hub, reg *operation.Registry) {
	registerDeliveryTools(m, h, reg)
	operation.Register(reg, m, operation.Spec{Name: "file.begin_upload", Output: operation.JSON[uploadSession]("upload_session"), Execution: dispatchPolicy(execution.File, operation.GatewayKey, "execution.inspect"), Effect: operation.Action, Version: "1", Requires: []string{"online", "file-v1"}}, &mcp.Tool{Name: "begin_upload", Description: "Begin an owner-authorized binary upload to a device. No overwrite. Returns a transfer ID; use upload_chunk then finish_upload."},
		func(ctx context.Context, _ *mcp.CallToolRequest, args fileStartArgs) (*mcp.CallToolResult, any, error) {
			id, err := newRequestID()
			if err != nil {
				return operationFailure(err), nil, nil
			}
			r, err := h.fileRequest(ctx, args.DeviceID, wire.Envelope{
				Type: "file_start", TransferID: id, Path: args.Path, Size: args.Size, SHA256: strings.ToLower(args.SHA256),
			})
			if err != nil {
				return operationFailure(err), nil, nil
			}
			if r.TransferID != id {
				return operationFailure(errors.New("unexpected upload session")), nil, nil
			}
			return operation.Report(result(uploadSession{id, r.Path, r.Size, maxFileChunk}, false), operation.Succeeded, "upload_session", id), nil, nil
		})
	operation.Register(reg, m, operation.Spec{Name: "file.upload_chunk", Output: operation.JSON[chunkAck]("next_offset"), Execution: dispatchPolicy(execution.File, operation.GatewayKey, "file.inspect"), Effect: operation.Action, Version: "1", Requires: []string{"online", "file-v1"}}, &mcp.Tool{Name: "upload_chunk", Description: "Append up to 128 KiB of base64-decoded binary data to an upload. Repeated matching chunks are safe to retry."},
		func(ctx context.Context, _ *mcp.CallToolRequest, args fileChunkArgs) (*mcp.CallToolResult, any, error) {
			if len(args.DataBase64) > base64.StdEncoding.EncodedLen(maxFileChunk) {
				return result(map[string]string{"error": "encoded chunk exceeds limit"}, true), nil, nil
			}
			data, err := base64.StdEncoding.DecodeString(args.DataBase64)
			if err != nil {
				return result(map[string]string{"error": "invalid base64"}, true), nil, nil
			}
			r, err := h.fileRequest(ctx, args.DeviceID, wire.Envelope{Type: "file_chunk", TransferID: args.TransferID, Offset: args.Offset, Data: data})
			if err != nil {
				return operationFailure(err), nil, nil
			}
			return result(chunkAck{r.TransferID, r.Offset, r.Size}, false), nil, nil
		})
	operation.Register(reg, m, operation.Spec{Name: "file.finish_upload", Output: operation.JSON[verifiedFile]("verified_file"), Execution: dispatchPolicy(execution.File, operation.GatewayKey, "file.inspect"), Effect: operation.Action, Version: "1", Requires: []string{"online", "file-v1"}}, &mcp.Tool{Name: "finish_upload", Description: "Verify complete SHA-256 and atomically publish an uploaded file without overwriting an existing path."},
		func(ctx context.Context, _ *mcp.CallToolRequest, args fileTransferArgs) (*mcp.CallToolResult, any, error) {
			r, err := h.fileRequest(ctx, args.DeviceID, wire.Envelope{Type: "file_finish", TransferID: args.TransferID})
			if err != nil {
				return operationFailure(err), nil, nil
			}
			return result(verifiedFile{r.Path, r.Size, r.SHA256}, false), nil, nil
		})
	operation.Register(reg, m, operation.Spec{Name: "file.abort_upload", Output: operation.JSON[abortResult]("aborted"), Execution: dispatchPolicy(execution.File, "", ""), Effect: operation.Action, Version: "1", Requires: []string{"online", "file-v1"}}, &mcp.Tool{Name: "abort_upload", Description: "Discard an incomplete staged upload and its temporary file."},
		func(ctx context.Context, _ *mcp.CallToolRequest, args fileTransferArgs) (*mcp.CallToolResult, any, error) {
			_, err := h.fileRequest(ctx, args.DeviceID, wire.Envelope{Type: "file_abort", TransferID: args.TransferID})
			if err != nil {
				return operationFailure(err), nil, nil
			}
			return result(abortResult{true}, false), nil, nil
		})
	operation.Register(reg, m, operation.Spec{Name: "file.inspect", Output: operation.JSON[fileDigest]("file_digest"), Execution: dispatchPolicy(execution.File, "", ""), Effect: operation.Read, Version: "1", Requires: []string{"online", "file-v1"}}, &mcp.Tool{Name: "file_inspect", Description: "Inspect a regular file on an enrolled device and compute its full SHA-256 before download."},
		func(ctx context.Context, _ *mcp.CallToolRequest, args filePathArgs) (*mcp.CallToolResult, any, error) {
			r, err := h.fileRequest(ctx, args.DeviceID, wire.Envelope{Type: "file_info", Path: args.Path})
			if err != nil {
				return operationFailure(err), nil, nil
			}
			return result(fileDigest{r.Size, r.SHA256}, false), nil, nil
		})
	operation.Register(reg, m, operation.Spec{Name: "file.download_chunk", Output: operation.JSON[downloadChunk]("chunk"), Execution: dispatchPolicy(execution.File, "", ""), Effect: operation.Action, Version: "1", Requires: []string{"online", "file-v1"}}, &mcp.Tool{Name: "download_chunk", Description: "Read at most 128 KiB from a device file. Returns base64 bytes and each chunk's SHA-256; compare assembled file against file_inspect."},
		func(ctx context.Context, _ *mcp.CallToolRequest, args fileReadArgs) (*mcp.CallToolResult, any, error) {
			r, err := h.fileRequest(ctx, args.DeviceID, wire.Envelope{Type: "file_read", Path: args.Path, Offset: args.Offset})
			if err != nil {
				return operationFailure(err), nil, nil
			}
			return result(downloadChunk{r.Offset, r.Size, base64.StdEncoding.EncodeToString(r.Data), r.SHA256}, false), nil, nil
		})
}
