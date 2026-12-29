package operation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const GatewayKey = "request_id_24h"
const retention = 24 * time.Hour

var validKey = regexp.MustCompile("^[A-Za-z0-9_-]{16,80}$")

type record struct {
	Signature string    `json:"signature"`
	Until     time.Time `json:"until"`
	Receipt   Receipt   `json:"execution"`
}

// The Gateway owns a private directory. Claims on disk start as unknown,
// so a crash between send and acknowledgement never authorizes a replay.
type journal struct {
	sync.Mutex
	dir    string
	active map[string]bool
	swept  time.Time
}

func digest(b []byte) string              { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }
func (j *journal) path(key string) string { return filepath.Join(j.dir, digest([]byte(key))+".json") }
func (j *journal) load(key string) (record, error) {
	var rec record
	b, err := os.ReadFile(j.path(key))
	if err != nil {
		return rec, err
	}
	if json.Unmarshal(b, &rec) != nil || rec.Until.IsZero() || rec.Signature == "" || rec.Receipt.Name == "" {
		return rec, errors.New("invalid journal record")
	}
	if j.active[key] {
		rec.Receipt.State = Running
		rec.Receipt.ErrorCode = ""
		rec.Receipt.Evidence = "in_flight"
	} else if time.Now().After(rec.Until) {
		if err := os.Remove(j.path(key)); err != nil {
			return rec, err
		}
		return record{}, os.ErrNotExist
	}
	return rec, nil
}
func (j *journal) save(key string, rec record) error {
	f, err := os.CreateTemp(j.dir, ".claim-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(rec)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), j.path(key)); err != nil {
		return err
	}
	dir, err := os.Open(j.dir)
	if err != nil {
		return err
	}
	defer dir.Close()
	if runtime.GOOS == "windows" {
		return nil
	}
	return dir.Sync()
}
func (j *journal) sweep() {
	if time.Since(j.swept) < time.Hour {
		return
	}
	j.swept = time.Now()
	entries, err := os.ReadDir(j.dir)
	if err != nil {
		return
	}
	busy := map[string]bool{}
	for key := range j.active {
		busy[filepath.Base(j.path(key))] = true
	}
	for _, e := range entries {
		name := e.Name()
		if len(name) != 69 || filepath.Ext(name) != ".json" || busy[name] {
			continue
		}
		if _, err := hex.DecodeString(name[:64]); err != nil {
			continue
		}
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() && time.Since(info.ModTime()) > retention {
			_ = os.Remove(filepath.Join(j.dir, name))
		}
	}
}
func (j *journal) claim(key string, d Definition, args any, id string) (*Receipt, string) {
	if !validKey.MatchString(key) {
		return nil, "INVALID_REQUEST_ID"
	}
	b, err := json.Marshal([]any{key, d.Name, d.Revision, args})
	if err != nil {
		return nil, "INVALID_ARGUMENTS"
	}
	sig := digest(b)
	j.Lock()
	defer j.Unlock()
	j.sweep()
	rec, err := j.load(key)
	if err == nil {
		if rec.Signature != sig {
			return nil, "REQUEST_CONFLICT"
		}
		return &rec.Receipt, ""
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, "JOURNAL_UNAVAILABLE"
	}
	rec = record{sig, time.Now().Add(retention), Receipt{ID: id, Name: d.Name, State: Unknown, Evidence: "interrupted", ErrorCode: "OUTCOME_UNKNOWN", Recovery: d.Execution.Recovery}}
	// An exclusive placeholder also prevents a second Gateway sharing this
	// directory from dispatching the same key. Incomplete records fail closed.
	f, err := os.OpenFile(j.path(key), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, "JOURNAL_UNAVAILABLE"
	}
	if f.Close() != nil || j.save(key, rec) != nil {
		return nil, "JOURNAL_UNAVAILABLE"
	}
	j.active[key] = true
	return nil, ""
}
func (j *journal) finish(key string, receipt Receipt) bool {
	j.Lock()
	defer j.Unlock()
	rec, err := j.load(key)
	delete(j.active, key)
	if err != nil {
		return false
	}
	rec.Receipt = receipt
	rec.Until = time.Now().Add(retention)
	return j.save(key, rec) == nil
}

type receiptArgs struct {
	Key string `json:"request_id"`
}

func (r *Registry) EnableJournal(m *mcp.Server, dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	j := &journal{dir: dir, active: map[string]bool{}}
	r.ledger = j
	out := JSON[Receipt]("receipt")
	out.Errors = map[string]string{"INVALID_REQUEST_ID": "Check request_id format.", "NO_RECEIPT": "Missing or expired. Do not assume non-execution.", "JOURNAL_UNAVAILABLE": "Check the receipt store."}
	Register(r, m, Spec{Name: "execution.inspect", Version: "1", Effect: Read, Output: out}, &mcp.Tool{Name: "execution_inspect", Description: "Lookup the last Gateway receipt by request_id within 24h. Never replays. For pending work follow the recovery operation with the returned handle."}, func(_ context.Context, _ *mcp.CallToolRequest, q receiptArgs) (*mcp.CallToolResult, any, error) {
		if !validKey.MatchString(q.Key) {
			return failure("INVALID_REQUEST_ID", "expected 16..80 URL-safe characters"), nil, nil
		}
		j.Lock()
		rec, err := j.load(q.Key)
		j.Unlock()
		if errors.Is(err, os.ErrNotExist) {
			return Report(failure("NO_RECEIPT", "missing or expired; do not assume non-execution"), Unknown, "no_receipt", ""), nil, nil
		}
		if err != nil {
			return failure("JOURNAL_UNAVAILABLE", "cannot read receipt"), nil, nil
		}
		return success(rec.Receipt), nil, nil
	})
	return nil
}
