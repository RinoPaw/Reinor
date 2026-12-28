package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/RinoPaw/Reinor/internal/capability"
	"github.com/RinoPaw/Reinor/internal/execution"
	"github.com/RinoPaw/Reinor/internal/fileops"
	"github.com/RinoPaw/Reinor/internal/operation"
	"github.com/RinoPaw/Reinor/internal/wire"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type inlineFile struct {
	Path     string `json:"path" jsonschema:"Absolute path on the device in an existing directory"`
	Encoding string `json:"encoding,omitempty" jsonschema:"utf8 (default) or padded standard base64"`
	Content  string `json:"content" jsonschema:"Literal UTF-8 text or base64 file bytes"`
}

type writeBatchArgs struct {
	DeviceID string       `json:"device_id"`
	Files    []inlineFile `json:"files" jsonschema:"1 to 32 new files with at most 1 MiB total decoded content"`
}

type fetchFileArgs struct {
	DeviceID string `json:"device_id"`
	Path     string `json:"path" jsonschema:"Absolute path on the device in an existing directory"`
	URL      string `json:"url" jsonschema:"Public HTTPS URL accessible from the device on port 443"`
	SHA256   string `json:"sha256,omitempty" jsonschema:"Optional expected SHA-256 hex digest checked before publication"`
}

func prepareBatch(input []inlineFile) ([]fileops.File, error) {
	if len(input) == 0 || len(input) > fileops.MaxFiles {
		return nil, errors.New("expected 1 to 32 files")
	}
	files := make([]fileops.File, len(input))
	seen := make(map[string]bool)
	remaining := fileops.MaxBatchBytes
	for i, item := range input {
		if item.Path == "" || len(item.Path) > 4096 || strings.IndexByte(item.Path, 0) >= 0 || seen[item.Path] {
			return nil, fmt.Errorf("files[%d]: invalid or duplicate path", i)
		}
		seen[item.Path] = true
		var data []byte
		switch item.Encoding {
		case "", "utf8":
			if len(item.Content) > remaining || !utf8.ValidString(item.Content) {
				return nil, fmt.Errorf("files[%d]: invalid UTF-8 or batch exceeds 1 MiB", i)
			}
			data = []byte(item.Content)
		case "base64":
			if len(item.Content) > base64.StdEncoding.EncodedLen(remaining) || strings.ContainsAny(item.Content, "\r\n") {
				return nil, fmt.Errorf("files[%d]: invalid base64 or batch exceeds 1 MiB", i)
			}
			var err error
			data, err = base64.StdEncoding.Strict().DecodeString(item.Content)
			if err != nil || len(data) > remaining {
				return nil, fmt.Errorf("files[%d]: invalid base64 or batch exceeds 1 MiB", i)
			}
		default:
			return nil, fmt.Errorf("files[%d]: encoding must be utf8 or base64", i)
		}
		remaining -= len(data)
		sum := sha256.Sum256(data)
		files[i] = fileops.File{Path: item.Path, Data: data, SHA256: hex.EncodeToString(sum[:])}
	}
	return files, nil
}

func fileFailure(err error) *mcp.CallToolResult {
	return result(map[string]string{"error": err.Error()}, true)
}

func (h *hub) writeBatch(ctx context.Context, args writeBatchArgs) *mcp.CallToolResult {
	files, err := prepareBatch(args.Files)
	if err != nil {
		return fileFailure(err)
	}
	data, err := json.Marshal(files)
	if err != nil {
		return fileFailure(err)
	}
	r, err := h.fileRequest(ctx, args.DeviceID, wire.Envelope{Type: fileops.Batch, Data: data})
	if err != nil {
		return fileFailure(err)
	}
	var results []fileops.Result
	if json.Unmarshal(r.Data, &results) != nil || len(results) != len(files) {
		return fileFailure(errors.New("invalid batch receipt; check files before retrying"))
	}
	written := 0
	for i, receipt := range results {
		f := files[i]
		if receipt.Path != f.Path || (receipt.Error == "" && (receipt.SHA256 != f.SHA256 || receipt.Size != int64(len(f.Data)))) {
			return fileFailure(errors.New("batch receipt mismatch; check files before retrying"))
		}
		if receipt.Error == "" {
			written++
		}
	}
	out := result(map[string]any{"written": written, "files": results}, written != len(files))
	if written == 0 {
		return operation.Report(out, operation.Failed, "no_files_written", "")
	}
	if written < len(files) {
		return operation.Report(out, operation.Failed, "partial_write", "")
	}
	return out
}

func (h *hub) fetchFile(ctx context.Context, args fetchFileArgs) *mcp.CallToolResult {
	if args.Path == "" || len(args.Path) > 4096 || strings.IndexByte(args.Path, 0) >= 0 {
		return fileFailure(errors.New("invalid destination path"))
	}
	if err := fileops.ValidateFetch(args.URL, args.SHA256); err != nil {
		return fileFailure(err)
	}
	request := wire.Envelope{Type: fileops.Fetch, Path: args.Path, Data: []byte(args.URL), SHA256: strings.ToLower(args.SHA256)}
	r, err := h.dispatch(ctx, args.DeviceID, request, fileops.FetchTimeout+execution.ReplyGrace)
	if err != nil {
		return fileFailure(err)
	}
	if r.Error != "" {
		return fileFailure(errors.New(r.Error))
	}
	digest, err := hex.DecodeString(r.SHA256)
	if r.Type != "file_result" || r.Path != args.Path || r.Size > fileops.MaxFetchBytes ||
		err != nil || len(digest) != sha256.Size || (request.SHA256 != "" && r.SHA256 != request.SHA256) {
		return fileFailure(errors.New("invalid fetch receipt; check file before retrying"))
	}
	return result(fileops.Result{Path: r.Path, Size: int64(r.Size), SHA256: r.SHA256}, false)
}

func registerDeliveryTools(m *mcp.Server, h *hub, reg *operation.Registry) {
	spec := func(name, feature string) operation.Spec {
		p := dispatchPolicy(execution.File, operation.GatewayKey, "file.inspect")
		output := "file_receipts"
		if feature == capability.FileFetch {
			p.DispatchMS = (fileops.FetchTimeout + execution.ReplyGrace).Milliseconds()
			p.WorkMS = fileops.FetchTimeout.Milliseconds()
			output = "verified_file"
		}
		return operation.Spec{Name: name, Execution: p, Output: output, Effect: operation.Action, Version: "1", Requires: []string{"online", "permanent", feature}}
	}
	operation.Register(reg, m, spec("file.write_batch", capability.FileBatch), &mcp.Tool{
		Name:        "write_batch",
		Description: "Create 1-32 files in one call. Prefer this for Markdown, text and small binary files. Send utf8 or base64, up to 1 MiB decoded total. No caller hash or PUT. Never overwrites. Inspect per-file results before retrying.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args writeBatchArgs) (*mcp.CallToolResult, any, error) {
		return h.writeBatch(ctx, args), nil, nil
	})
	operation.Register(reg, m, spec("file.fetch", capability.FileFetch), &mcp.Tool{
		Name:        "fetch_file",
		Description: "Download a public HTTPS file directly on a permanent device, up to 256 MiB. Discloses the device IP to the source. Optional sha256. Never overwrites or runs the file.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args fetchFileArgs) (*mcp.CallToolResult, any, error) {
		return h.fetchFile(ctx, args), nil, nil
	})
}
