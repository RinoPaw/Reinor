package ui

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/RinoPaw/Reinor/internal/capability"
	"github.com/RinoPaw/Reinor/internal/desktop"
	"golang.org/x/sys/windows"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

//go:embed windows.ps1
var script string

type Bridge struct{ observations }

func windowsAllowed() bool { return os.Getenv("REINOR_WINDOWS_UI") == "1" }
func (*Bridge) Features(context.Context) []capability.Status {
	if !windowsAllowed() {
		return nil
	}
	session := desktop.Capability()
	feature := func(id, backend string) capability.Status {
		return capability.Status{ID: id, Supported: true, Available: session.Available, Reason: session.Reason, Backend: backend}
	}
	return []capability.Status{feature(capability.UI, "Windows.UIAutomation"), feature(WindowFeature, "Win32"), feature(VisualFeedback, "PrintWindow")}
}
func (*Bridge) Close() {}
func (*Bridge) Call(ctx context.Context, data []byte) ([]byte, []byte, error) {
	return runWindows(ctx, data)
}
func Window(ctx context.Context, r WindowRequest) ([]byte, []byte, error) {
	switch r.Op {
	case "list", "wait":
	case "capture", "activate", "right_click", "double_click", "scroll":
		if r.Window <= 0 || r.PID <= 0 {
			return nil, nil, errors.New("window_id and pid required")
		}
	default:
		return nil, nil, errors.New("invalid window operation")
	}
	if r.Op == "scroll" || r.Op == "right_click" || r.Op == "double_click" {
		if !validState(r.State) || r.X == nil || r.Y == nil || *r.X < -32768 || *r.X > 32767 || *r.Y < -32768 || *r.Y > 32767 || r.Op == "scroll" && r.Delta == 0 {
			return nil, nil, errors.New("fresh window state and physical coordinates required")
		}
	}
	if r.WaitMS < 0 || r.WaitMS > 10000 || r.Delta < -12 || r.Delta > 12 {
		return nil, nil, errors.New("invalid wait or scroll")
	}
	b, e := json.Marshal(r)
	if e != nil {
		return nil, nil, e
	}
	return runWindows(ctx, b)
}
func runWindows(ctx context.Context, data []byte) ([]byte, []byte, error) {
	if !windowsAllowed() {
		return nil, nil, errors.New("Windows UI disabled")
	}
	if s := desktop.Capability(); !s.Available {
		return nil, nil, errors.New(s.Reason)
	}
	dir, e := windows.GetSystemDirectory()
	if e != nil {
		return nil, nil, e
	}
	cmd := exec.CommandContext(ctx, filepath.Join(dir, "WindowsPowerShell", "v1.0", "powershell.exe"), "-NoLogo", "-NonInteractive", "-NoProfile", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.Stdin = bytes.NewReader(data)
	b, e := cmd.Output()
	if e != nil || len(b) > 6<<20 {
		return nil, nil, errors.New("WINDOW_BRIDGE_FAILED")
	}
	var response map[string]json.RawMessage
	if json.Unmarshal(b, &response) != nil || response == nil {
		return nil, nil, errors.New("INVALID_WINDOW_RESPONSE")
	}
	var img []byte
	if value := response["image"]; value != nil {
		var encoded string
		if json.Unmarshal(value, &encoded) != nil {
			return nil, nil, errors.New("CAPTURE_FAILED")
		}
		img, e = base64.StdEncoding.DecodeString(encoded)
		if e != nil || len(img) > desktop.MaxImageBytes {
			return nil, nil, errors.New("CAPTURE_FAILED")
		}
		delete(response, "image")
	}
	meta, e := json.Marshal(response)
	return meta, img, e
}
