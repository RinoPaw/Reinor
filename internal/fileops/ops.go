// Package fileops defines the single-request file operations shared by
// Gateway and Agent. The existing envelope carries batch JSON or a source URL.
package fileops

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"strings"
	"time"
)

const (
	Batch         = "file_write_batch"
	Fetch         = "file_fetch"
	MaxFiles      = 32
	MaxBatchBytes = 1 << 20
	MaxFetchBytes = 256 << 20
	FetchTimeout  = 15 * time.Minute
)

// The Gateway computes the digest over decoded bytes. JSON encodes Data
// as base64 on the wire, even for strings with many control characters.
type File struct {
	Path   string `json:"path"`
	Data   []byte `json:"data"`
	SHA256 string `json:"sha256"`
}

type Result struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256,omitempty"`
	Error  string `json:"error,omitempty"`
}

func ValidateFetch(source, digest string) error {
	if len(source) == 0 || len(source) > 8192 {
		return errors.New("expected HTTPS URL up to 8192 bytes")
	}
	u, err := url.Parse(source)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		strings.Contains(u.Host, "%") || strings.HasSuffix(u.Host, ":") ||
		(u.Port() != "" && u.Port() != "443") || u.Fragment != "" {
		return errors.New("expected public HTTPS URL on port 443 without credentials or fragment")
	}
	if digest != "" {
		if len(digest) != 2*sha256.Size {
			return errors.New("expected 64-digit SHA-256")
		}
		if _, err := hex.DecodeString(digest); err != nil {
			return errors.New("invalid SHA-256")
		}
	}
	return nil
}
