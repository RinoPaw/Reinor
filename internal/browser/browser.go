// Package browser controls an explicitly enabled, isolated Playwright instance.
// Only the typed operations below cross the Agent boundary.
package browser

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

const Feature = "browser.scoped.v1"

//go:embed driver.py
var driver string

type Request struct {
	Device   string `json:"device_id"`
	Op       string `json:"op" jsonschema:"open, tabs, select, observe, click, fill, wait, downloads or close"`
	ID       string `json:"request_id,omitempty" jsonschema:"Unique stable request ID required for changes, use the same ID after an uncertain outcome."`
	URL      string `json:"url,omitempty"`
	Tab      string `json:"tab,omitempty"`
	State    string `json:"state,omitempty"`
	Selector string `json:"selector,omitempty"`
	Text     string `json:"text,omitempty"`
	Role     string `json:"role,omitempty"`
	Value    string `json:"value,omitempty"`
}

func Enabled() bool {
	p := os.Getenv("REINOR_BROWSER_PYTHON")
	if !filepath.IsAbs(p) || os.Getenv("REINOR_BROWSER_ORIGINS") == "" || !filepath.IsAbs(os.Getenv("REINOR_BROWSER_DIR")) {
		return false
	}
	st, e := os.Stat(p)
	return e == nil && st.Mode().IsRegular()
}

var session struct {
	sync.Mutex
	cmd *exec.Cmd
	in  io.WriteCloser
	out *bufio.Reader
}

func reset() {
	if session.cmd != nil {
		_ = session.in.Close()
		_ = session.cmd.Process.Kill()
		_ = session.cmd.Wait()
		session.cmd = nil
	}
}
func Call(ctx context.Context, data []byte) ([]byte, error) {
	if !Enabled() {
		return nil, errors.New("browser not configured")
	}
	if !session.TryLock() {
		return nil, errors.New("browser busy")
	}
	defer session.Unlock()
	if session.cmd == nil {
		c := exec.Command(os.Getenv("REINOR_BROWSER_PYTHON"), "-I", "-X", "utf8", "-u", "-c", driver)
		var err error
		if session.in, err = c.StdinPipe(); err != nil {
			return nil, err
		}
		out, err := c.StdoutPipe()
		if err != nil {
			return nil, err
		}
		if err = c.Start(); err != nil {
			return nil, errors.New("browser launch failed")
		}
		session.out = bufio.NewReaderSize(out, 512<<10)
		session.cmd = c
	}
	ch := make(chan []byte, 1)
	in, out := session.in, session.out
	go func() {
		if _, e := in.Write(append(data, '\n')); e != nil {
			ch <- nil
			return
		}
		b, err := out.ReadSlice('\n')
		if err != nil {
			ch <- nil
			return
		}
		ch <- append([]byte(nil), b...)
	}()
	select {
	case b := <-ch:
		if json.Valid(b) {
			return b, nil
		}
	case <-ctx.Done():
	case <-time.After(17 * time.Second):
	}
	reset()
	return nil, errors.New("browser outcome unknown; check request_id before retry")
}
