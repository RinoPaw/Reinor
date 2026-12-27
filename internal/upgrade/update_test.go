package upgrade

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestTrustAndIntegrity(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	c := Config{Role: "agent", PublicKey: hex.EncodeToString(pub)}
	b := []byte("test")
	hash := sha256.Sum256(b)
	m := Manifest{"v2", "agent", runtime.GOOS, runtime.GOARCH, 4, hex.EncodeToString(hash[:]), 2}
	raw, _ := json.Marshal(m)
	sign := func(b []byte) []byte { return []byte(hex.EncodeToString(ed25519.Sign(key, b))) }
	if _, e := verify(c, "v2", 1, raw, sign(raw)); e != nil {
		t.Fatal(e)
	}
	if _, e := verify(c, "v2", 2, raw, sign(raw)); e == nil {
		t.Fatal("replayed release")
	}
	if _, e := verify(c, "v2", 1, raw, sign(b)); e == nil {
		t.Fatal("bad signature")
	}
	m.Arch = "other"
	raw, _ = json.Marshal(m)
	if _, e := verify(c, "v2", 1, raw, sign(raw)); e == nil {
		t.Fatal("wrong CPU")
	}
	for _, bad := range []string{"tes", "testx", "best"} {
		if matches(bytes.NewBufferString(bad), new(bytes.Buffer), m) {
			t.Fatal("integrity")
		}
	}
	if space(t.TempDir(), ^uint64(0)) {
		t.Fatal("insufficient disk not detected")
	}
}
func TestChild(t *testing.T) {
	if os.Getenv("REINOR_FIXTURE") != "yes" {
		return
	}
	Ready()
	time.Sleep(time.Minute)
}
func TestDetachedActivation(t *testing.T) { testSwitch(t, false) }
func TestFailedCandidate(t *testing.T)    { testSwitch(t, true) }
func testSwitch(t *testing.T, badCandidate bool) {
	dir := t.TempDir()
	t.Setenv(env, dir)
	t.Setenv("REINOR_FIXTURE", "yes")
	exe, _ := os.Executable()
	b, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(b)
	write := func(name string, v any) {
		t.Helper()
		if err := Write(dir, name, v); err != nil {
			t.Fatal(err)
		}
	}
	write("policy.json", Config{Role: "agent", Source: "https://releases.example.org", PublicKey: hex.EncodeToString(hash[:])})
	for _, id := range []string{"base", "test1"} {
		if err := os.WriteFile(binary(dir, id), b, 0700); err != nil {
			t.Fatal(err)
		}
	}
	s := State{ID: "test1", Phase: "staged", Active: "base", Target: Manifest{Release: "test1", Size: int64(len(b)), SHA: hex.EncodeToString(hash[:]), Sequence: 1}}
	if badCandidate {
		bad := []byte("not an executable")
		h := sha256.Sum256(bad)
		if e := os.WriteFile(binary(dir, "test1"), bad, 0700); e != nil {
			t.Fatal(e)
		}
		s.Target.Size, s.Target.SHA = int64(len(bad)), hex.EncodeToString(h[:])
	}
	write("state.json", s)
	j := Job{Action: "apply", Request: Request{ID: "test1"}}
	if _, e := Submit(j); e == nil {
		t.Fatal("missing confirmation")
	}
	j.Confirm = true
	for i := 0; i < 2; i++ {
		if _, e := Submit(j); e != nil {
			t.Fatal(e)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, dir, []string{"-test.run=^TestChild$"}) }()
	defer func() {
		cancel()
		select {
		case e := <-done:
			if e != nil {
				t.Error(e)
			}
		case <-time.After(5 * time.Second):
			t.Error("child cleanup timeout")
		}
	}()
	await := func(phase string) State {
		until := time.Now().Add(20 * time.Second)
		for time.Now().Before(until) {
			x, e := Load(dir)
			_, pending := os.Stat(filepath.Join(dir, "request.json"))
			if e == nil && x.Phase == phase && os.IsNotExist(pending) {
				return x
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("timeout waiting for %s", phase)
		return State{}
	}
	if badCandidate {
		if await("rolled_back").Active != "base" {
			t.Fatal("failed candidate rollback")
		}
		return
	}
	if await("committed").Active != "test1" {
		t.Fatal("activation failed")
	}
	if _, e := Submit(j); e != nil {
		t.Fatal(e)
	}
	j.Action = "rollback"
	if _, e := Submit(j); e != nil {
		t.Fatal(e)
	}
	if await("rolled_back").Active != "base" {
		t.Fatal("rollback failed")
	}
	// A restart with an interrupted switch must recover the known-good slot.
	s.Phase = "verifying"
	s.Previous = "base"
	if recoverState(dir, &s) != nil || s.Phase != "rolling_back" {
		t.Fatal("interrupted switch")
	}
}
