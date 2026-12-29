package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"strings"

	"github.com/RinoPaw/Reinor/internal/fileops"
	"github.com/RinoPaw/Reinor/internal/wire"
)

func deliveryPath(path string) (string, error) {
	clean, err := validFilePath(path)
	if err != nil || len(path) > 4096 {
		return "", errors.New("absolute local destination required")
	}
	// Do not contact a network share or open a device/alternate stream.
	if runtime.GOOS == "windows" && (len(clean) < 3 || clean[1] != ':' || strings.Contains(clean[2:], ":")) {
		return "", errors.New("local drive path required")
	}
	if _, err := os.Lstat(clean); !os.IsNotExist(err) {
		return "", errors.New("destination exists or cannot be checked")
	}
	return clean, nil
}

func deliverFiles(ctx context.Context, f wire.Envelope, permanent bool) wire.Envelope {
	reply := wire.Envelope{Type: "file_result", TaskID: f.TaskID}
	if !permanent {
		reply.Error = "permanent device required"
		return reply
	}
	switch f.Type {
	case fileops.Batch:
		var files []fileops.File
		if json.Unmarshal(f.Data, &files) != nil || len(files) == 0 || len(files) > fileops.MaxFiles {
			reply.Error = "invalid batch"
			return reply
		}
		remaining := fileops.MaxBatchBytes
		for _, item := range files {
			remaining -= len(item.Data)
			if remaining < 0 || len(item.SHA256) != 64 || len(item.Path) > 4096 {
				reply.Error = "invalid batch metadata or payload size"
				return reply
			}
		}
		results := make([]fileops.Result, len(files))
		for i, item := range files {
			r := &results[i]
			r.Path = item.Path
			if err := ctx.Err(); err != nil {
				r.Error = err.Error()
				continue
			}
			path, err := deliveryPath(item.Path)
			if err == nil {
				size := int64(len(item.Data))
				r.Size, r.SHA256, err = saveIncoming(ctx, path, bytes.NewReader(item.Data), size, size, item.SHA256)
			}
			if err != nil {
				r.Error = err.Error()
			}
		}
		reply.Data, _ = json.Marshal(results)
	case fileops.Fetch:
		path, err := deliveryPath(f.Path)
		if err != nil {
			reply.Error = err.Error()
			return reply
		}
		n, hash, err := fetchHTTPS(ctx, fetchClient(), string(f.Data), path, f.SHA256)
		if err != nil {
			reply.Error = err.Error()
			return reply
		}
		reply.Path, reply.Size, reply.SHA256 = f.Path, uint64(n), hash
	default:
		reply.Error = "unknown delivery operation"
	}
	return reply
}
