package main

import (
	"context"
	"crypto/rand"
	"debug/pe"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RinoPaw/Reinor/internal/task"
	"github.com/RinoPaw/Reinor/internal/wire"
)

// Run the actual x86 executable against an isolated, current Gateway. This
// uses a throwaway token and never reads or updates the host's enrollment.
func TestWin7AgentRoundTrip(t *testing.T) {
	exe := os.Getenv("REINOR_TEST_WIN7_EXE")
	if exe == "" {
		t.Skip("set REINOR_TEST_WIN7_EXE to the x86 Agent")
	}
	image, err := pe.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer image.Close()
	if _, ok := image.OptionalHeader.(*pe.OptionalHeader32); !ok || image.Machine != pe.IMAGE_FILE_MACHINE_I386 {
		t.Fatal("expected PE32 i386 executable")
	}
	dir := t.TempDir()
	var secret [32]byte
	if _, err = rand.Read(secret[:]); err != nil {
		t.Fatal(err)
	}
	token := hex.EncodeToString(secret[:])
	path := filepath.Join(dir, "token")
	if err = os.WriteFile(path, []byte(token), 0600); err != nil {
		t.Fatal(err)
	}
	h := newHub()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.serveAgent(w, r, token, nil)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	const id = "win7-test"
	cmd := exec.CommandContext(ctx, exe, "-url", "ws"+strings.TrimPrefix(server.URL, "http"), "-device", id, "-token-file", path)
	cmd.Env = append(os.Environ(), "REINOR_COMMAND_SLOTS=4")
	cmd.Dir = dir
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		_ = cmd.Wait()
	}()
	for len(h.list()) == 0 {
		if ctx.Err() != nil {
			t.Fatal("Agent never connected")
		}
		time.Sleep(25 * time.Millisecond)
	}
	if h.list()[0]["command_slots"] != 4 {
		t.Fatalf("wrong Agent hello: %v", h.list())
	}
	s, err := task.Open(filepath.Join(dir, "tasks"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := submitTask(h, s, submitTaskArgs{execArgs: execArgs{DeviceID: id, Command: "Write-Output ready; Start-Sleep -Seconds 50"}, TimeoutSeconds: 60})
	if err != nil {
		t.Fatal(err)
	}
	wait := func(want task.Status) {
		t.Helper()
		for {
			state, _ := s.Get(r.ID)
			if state.Status == want && (want != task.Running || strings.Contains(state.Stdout, "ready")) {
				return
			}
			if !state.Status.Active() || ctx.Err() != nil {
				t.Fatalf("expected %s, got %s (%s)", want, state.Status, state.Error)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	wait(task.Running)
	if _, _, err = h.deviceCapabilities(ctx, id); err != nil {
		t.Fatal(err)
	}
	sample := filepath.Join(dir, "sample")
	if err = os.WriteFile(sample, []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := h.fileRequest(ctx, id, wire.Envelope{Type: "file_info", Path: sample})
	if err != nil || f.Size != 6 {
		t.Fatalf("file probe: %d %v", f.Size, err)
	}
	note := filepath.Join(dir, "说明.md")
	bin := filepath.Join(dir, "sample.bin")
	got := h.writeBatch(ctx, writeBatchArgs{DeviceID: id, Files: []inlineFile{
		{Path: note, Content: "# 文档\n"},
		{Path: bin, Encoding: "base64", Content: "AP8B"},
	}})
	if got.IsError {
		t.Fatalf("batch: %+v", got.Content)
	}
	for name, expected := range map[string]string{note: "# 文档\n", bin: "\x00\xff\x01"} {
		if data, err := os.ReadFile(name); err != nil || string(data) != expected {
			t.Fatalf("batch output %q: %q %v", name, data, err)
		}
	}
	// Exercise both the 64 KiB wire payload and the long PowerShell input path.
	suffix := "\nWrite-Output concurrent"
	command := "#" + strings.Repeat("x", 65535-len(suffix)) + suffix
	reply, err := h.execute(ctx, id, command, 15*time.Second)
	if err != nil || reply.Error != "" || strings.TrimSpace(string(reply.Stdout)) != "concurrent" {
		t.Fatalf("command: %+v %v", reply, err)
	}
	if _, err = s.RequestCancel(r.ID); err != nil {
		t.Fatal(err)
	}
	wait(task.Cancelled)
}
