// Package upgrade implements the local, opt-in release supervisor protocol.
// The child may request a signed release ID, never an executable path or command.
package upgrade

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

const Feature = "update.signed.v1"
const env = "REINOR_SUPERVISED_DIR"

var valid = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

func ValidRelease(id string) bool { return valid.MatchString(id) && !strings.EqualFold(id, "base") }

type Request struct {
	Device  string `json:"device_id,omitempty" jsonschema:"Stable device ID. Omit only for a supervised Gateway."`
	ID      string `json:"release" jsonschema:"Immutable publisher release ID, also the idempotency key."`
	Confirm bool   `json:"confirm,omitempty" jsonschema:"Explicit owner approval required for apply or rollback."`
}
type Job struct {
	Action string
	Request
}
type Manifest struct {
	Release  string `json:"release"`
	Role     string `json:"role"`
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	Size     int64  `json:"size"`
	SHA      string `json:"sha256"`
	Sequence uint64 `json:"sequence"`
}
type State struct {
	ID       string    `json:"release"`
	Phase    string    `json:"phase"`
	Reason   string    `json:"reason,omitempty"`
	Updated  time.Time `json:"updated"`
	Sequence uint64    `json:"highest_sequence"`
	Target   Manifest  `json:"target"`
	Active   string    `json:"active"`
	Previous string    `json:"previous,omitempty"`
}
type Config struct {
	Source    string   `json:"source"`
	PublicKey string   `json:"public_key"`
	Role      string   `json:"role"`
	Required  []string `json:"required_devices"`
}

func Dir() string   { return os.Getenv(env) }
func Enabled() bool { return Dir() != "" && filepath.IsAbs(Dir()) }
func read(dir, name string, v any) error {
	b, e := os.ReadFile(filepath.Join(dir, name))
	if e != nil {
		return e
	}
	return json.Unmarshal(b, v)
}
func Write(dir, name string, v any) error {
	f, e := os.CreateTemp(dir, ".journal-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	e = json.NewEncoder(f).Encode(v)
	if e == nil {
		e = f.Sync()
	}
	if err := f.Close(); e == nil {
		e = err
	}
	if e != nil {
		return e
	}
	if e = os.Rename(f.Name(), filepath.Join(dir, name)); e != nil {
		return e
	}
	return syncDir(dir)
}
func Policy(dir string) (Config, error) {
	var c Config
	if read(dir, "policy.json", &c) != nil {
		return c, errors.New("update policy missing")
	}
	u, e := url.Parse(c.Source)
	key, ke := hex.DecodeString(c.PublicKey)
	if e != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || ke != nil || len(key) != ed25519.PublicKeySize || (c.Role != "agent" && c.Role != "gateway") || c.Role == "gateway" && len(c.Required) == 0 {
		return c, errors.New("invalid update policy")
	}
	seen := map[string]bool{}
	for _, id := range c.Required {
		if id == "" || seen[id] {
			return c, errors.New("invalid required device")
		}
		seen[id] = true
	}
	return c, nil
}
func Load(dir string) (State, error) {
	var s State
	e := read(dir, "state.json", &s)
	if os.IsNotExist(e) {
		return State{Phase: "idle", Active: "base"}, nil
	}
	if e != nil || !valid.MatchString(s.Active) || s.Previous != "" && !valid.MatchString(s.Previous) {
		return s, errors.New("invalid journal")
	}
	return s, nil
}

var mu sync.Mutex

func Submit(j Job) (any, error) {
	if !Enabled() {
		return nil, errors.New("owner must first start the release supervisor")
	}
	mu.Lock()
	defer mu.Unlock()
	dir := Dir()
	s, e := Load(dir)
	if e != nil {
		return nil, e
	}
	if j.Action == "status" {
		return s, nil
	}
	if !ValidRelease(j.ID) {
		return nil, errors.New("invalid release ID")
	}
	if (j.Action == "apply" || j.Action == "rollback") && !j.Confirm {
		return nil, errors.New("explicit owner confirmation required")
	}
	if j.ID == s.ID && duplicate(s.Phase, j.Action) {
		return s, nil
	}
	var pending Job
	if e = read(dir, "request.json", &pending); e == nil {
		if pending.Action == j.Action && pending.ID == j.ID {
			return map[string]string{"queued": j.Action, "release": j.ID}, nil
		}
		return nil, errors.New("update in progress")
	} else if !os.IsNotExist(e) {
		return nil, e
	}
	if !allowed(s, j) {
		return nil, errors.New("invalid update transition")
	}
	if e = Write(dir, "request.json", j); e != nil {
		return nil, e
	}
	return map[string]string{"queued": j.Action, "release": j.ID}, nil
}
func duplicate(phase, action string) bool {
	switch action {
	case "plan":
		return true
	case "stage":
		return phase == "downloading" || phase == "staged" || phase == "committed"
	case "apply":
		return phase == "activating" || phase == "verifying" || phase == "committed" || phase == "rolling_back" || phase == "rolled_back"
	case "rollback":
		return phase == "rolling_back" || phase == "rolled_back"
	}
	return false
}
func allowed(s State, j Job) bool {
	if j.Action == "plan" {
		return j.ID != s.ID && (s.Phase == "idle" || s.Phase == "failed" || s.Phase == "rolled_back" || s.Phase == "committed" || s.Phase == "planned" || s.Phase == "staged")
	}
	if j.ID != s.ID {
		return false
	}
	switch j.Action {
	case "stage":
		return s.Phase == "planned"
	case "apply":
		return j.Confirm && s.Phase == "staged"
	case "rollback":
		return j.Confirm && s.Phase == "committed" && s.Previous != ""
	}
	return false
}
func transition(dir string, s *State, phase, reason string) error {
	s.Phase, s.Reason, s.Updated = phase, reason, time.Now().UTC()
	if e := Write(dir, "state.json", s); e != nil {
		return e
	}
	f, e := os.OpenFile(filepath.Join(dir, "history.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	if e = json.NewEncoder(f).Encode(s); e != nil {
		return e
	}
	return f.Sync()
}
func verify(c Config, id string, seq uint64, b, sig []byte) (Manifest, error) {
	var m Manifest
	key, _ := hex.DecodeString(c.PublicKey)
	raw, e := hex.DecodeString(strings.TrimSpace(string(sig)))
	if e != nil || len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, b, raw) {
		return m, errors.New("invalid publisher signature")
	}
	if json.Unmarshal(b, &m) != nil || m.Release != id || m.Role != c.Role || m.OS != runtime.GOOS || m.Arch != runtime.GOARCH || m.Size < 1 || m.Size > 128<<20 || m.Sequence <= seq || len(m.SHA) != 64 {
		return m, errors.New("release not applicable")
	}
	if _, e = hex.DecodeString(m.SHA); e != nil {
		return m, errors.New("invalid digest")
	}
	return m, nil
}
func get(ctx context.Context, c Config, id, suffix string) (io.ReadCloser, error) {
	address := strings.TrimRight(c.Source, "/") + "/" + id + "/" + c.Role + "-" + runtime.GOOS + "-" + runtime.GOARCH + suffix
	req, e := http.NewRequestWithContext(ctx, "GET", address, nil)
	if e != nil {
		return nil, errors.New("invalid release source")
	}
	if token := os.Getenv("REINOR_RELEASE_TOKEN"); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := http.Client{Timeout: 90 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, e := client.Do(req)
	if e != nil {
		return nil, errors.New("artifact transport failed")
	}
	if r.StatusCode != 200 {
		r.Body.Close()
		return nil, fmt.Errorf("artifact HTTP %d", r.StatusCode)
	}
	return r.Body, nil
}
func plan(ctx context.Context, c Config, id string, seq uint64) (Manifest, error) {
	fetch := func(ext string) ([]byte, error) {
		r, e := get(ctx, c, id, ext)
		if e != nil {
			return nil, e
		}
		defer r.Close()
		return io.ReadAll(io.LimitReader(r, 8193))
	}
	b, e := fetch(".json")
	if e != nil {
		return Manifest{}, e
	}
	sig, e := fetch(".sig")
	if e != nil {
		return Manifest{}, e
	}
	return verify(c, id, seq, b, sig)
}
func matches(r io.Reader, w io.Writer, m Manifest) bool {
	h := sha256.New()
	n, e := io.Copy(io.MultiWriter(w, h), io.LimitReader(r, m.Size+1))
	return e == nil && n == m.Size && hex.EncodeToString(h.Sum(nil)) == m.SHA
}
func binary(dir, id string) string {
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	return filepath.Join(dir, id+suffix)
}
func stage(ctx context.Context, dir string, c Config, m Manifest) error {
	if !space(dir, uint64(m.Size)+(16<<20)) {
		return errors.New("insufficient disk space")
	}
	r, e := get(ctx, c, m.Release, ".bin")
	if e != nil {
		return e
	}
	defer r.Close()
	f, e := os.CreateTemp(dir, ".stage-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	ok := matches(r, f, m) && f.Chmod(0700) == nil && f.Sync() == nil
	if f.Close() != nil || !ok {
		return errors.New("incomplete artifact or digest mismatch")
	}
	target := binary(dir, m.Release)
	if _, e = os.Lstat(target); !os.IsNotExist(e) {
		return errors.New("release ID already installed")
	}
	if e = os.Rename(f.Name(), target); e != nil {
		return e
	}
	return syncDir(dir)
}
