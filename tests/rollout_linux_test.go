//go:build integration

package tests

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/RinoPaw/Reinor/internal/upgrade"
)

// Run two real supervisors, a Gateway and an Agent with disposable credentials.
// No existing service, enrollment, publisher or external listener is used.
func TestLoopbackRollout(t *testing.T) {
	root := t.TempDir()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	path := func(name string) string { return filepath.Join(root, name) }
	write := func(name string, b []byte) { check(os.WriteFile(path(name), b, 0600)) }
	run := func(name string, args ...string) {
		t.Helper()
		out, err := exec.Command(name, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v: %s", name, err, out)
		}
	}
	for _, name := range []string{"gateway", "agent", "supervisor", "release"} {
		run("go", "build", "-o", path(name), "../cmd/"+name)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	check(err)
	write("seed", []byte(hex.EncodeToString(priv.Seed())))
	control := rand.Text() + rand.Text()
	write("control", []byte(control))
	write("ticket", []byte(rand.Text()+rand.Text()))
	files := http.FileServer(http.Dir(path("dist")))
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-only" {
			w.WriteHeader(401)
			return
		}
		files.ServeHTTP(w, r)
	}))
	defer server.Close()
	write("ca.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	l, err := net.Listen("tcp", "127.0.0.1:0")
	check(err)
	addr := l.Addr().String()
	check(l.Close())
	for _, role := range []string{"gateway", "agent"} {
		dir := path(role + "-state")
		check(os.Mkdir(dir, 0700))
		check(os.Link(path(role), filepath.Join(dir, "base")))
		run(path("release"), "-role", role, "-seed-file", path("seed"), "-release", "fixture1",
			"-sequence", "1", "-binary", path(role), "-out", path("dist"), "-os", "linux", "-arch", runtime.GOARCH)
		cfg := upgrade.Config{Role: role, Source: server.URL, PublicKey: hex.EncodeToString(pub)}
		args := []string{dir}
		if role == "gateway" {
			cfg.Required = []string{"fixture"}
		} else {
			args = append(args, "-url", "ws://"+addr+"/agent/ws", "-device", "fixture", "-token-file", path("ticket"))
		}
		check(upgrade.Write(dir, "policy.json", cfg))
		p := exec.Command(path("supervisor"), args...)
		p.Dir = root
		p.Env = []string{"HOME=" + root, "PATH=/usr/bin:/bin", "SSL_CERT_FILE=" + path("ca.pem"),
			"REINOR_RELEASE_TOKEN=fixture-only", "REINOR_LISTEN_ADDR=" + addr, "REINOR_MCP_MODE=dynamic",
			"REINOR_MCP_ORIGIN=https://fixture.example.org", "REINOR_JOIN_DB=" + path("joins"),
			"REINOR_CONTROL_TOKEN_FILE=" + path("control"), "REINOR_AGENT_TOKEN_FILE=" + path("ticket")}
		p.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		var log bytes.Buffer
		p.Stderr = &log
		p.WaitDelay = 3 * time.Second
		check(p.Start())
		defer func() {
			_ = p.Process.Signal(syscall.SIGTERM)
			done := make(chan error, 1)
			go func() { done <- p.Wait() }()
			select {
			case err := <-done:
				if err != nil {
					t.Error(err)
				}
			case <-time.After(6 * time.Second):
				_ = syscall.Kill(-p.Process.Pid, syscall.SIGKILL)
				<-done
				t.Error("fixture supervisor timeout")
			}
			if t.Failed() {
				t.Log(log.String())
			}
		}()
	}
	type obj = map[string]any
	client := http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	call := func(name string, args obj) []byte {
		t.Helper()
		body, err := json.Marshal(obj{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": obj{"name": name, "arguments": args}})
		check(err)
		req, err := http.NewRequest("POST", "http://"+addr+"/mcp", bytes.NewReader(body))
		check(err)
		req.Header.Set("Authorization", "Bearer "+control)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		r, err := client.Do(req)
		check(err)
		defer r.Body.Close()
		raw, err := io.ReadAll(r.Body)
		check(err)
		var message struct {
			Result struct {
				Content []struct{ Text string }
				IsError bool
			}
		}
		if json.Unmarshal(raw, &message) != nil || len(message.Result.Content) == 0 || message.Result.IsError {
			t.Fatalf("%s failed: %.500s", name, raw)
		}
		return []byte(message.Result.Content[0].Text)
	}
	op := func(name string, args obj) obj {
		t.Helper()
		var catalog struct {
			Operations []struct{ Revision, Effect string }
		}
		check(json.Unmarshal(call("discover", obj{"operation": name}), &catalog))
		if len(catalog.Operations) != 1 {
			t.Fatal("missing", name)
		}
		d := catalog.Operations[0]
		entry := "invoke"
		if d.Effect == "read" {
			entry = "query"
		}
		var out obj
		check(json.Unmarshal(call(entry, obj{"arguments": args, "operation": name, "revision": d.Revision}), &out))
		return out
	}
	wait := func(name string, ready func() bool) {
		t.Helper()
		end := time.Now().Add(65 * time.Second)
		for time.Now().Before(end) {
			if ready() {
				return
			}
			time.Sleep(200 * time.Millisecond)
		}
		t.Fatal("timeout waiting for", name)
	}
	wait("initial registration", func() bool {
		_, err := os.Stat(path("gateway-state/ready.json"))
		return err == nil
	})
	once := obj{"device_id": "fixture", "command": "printf once", "request_id": "rollout-once-0001"}
	if op("process.execute", once)["stdout"] != "once" {
		t.Fatal("missing initial output")
	}
	providers := op("device.capabilities", obj{"device_id": "fixture"})["providers"].(map[string]any)
	if providers["process.execute"] != "ready" || providers["ui.click"] != "unsupported" {
		t.Fatal(providers)
	}
	op("device.rename", obj{"device_id": "fixture", "display_name": "Fixture PC"})
	op("update.rollout", obj{"release": "fixture1", "confirm": true})
	// No MCP connection or poll drives the switch.
	wait("autonomous rollout", func() bool {
		raw, err := os.ReadFile(path("gateway-state/rollout.json"))
		var s obj
		if err != nil || json.Unmarshal(raw, &s) != nil {
			return false
		}
		if s["phase"] == "stopped" || s["phase"] == "rolled_back" {
			t.Fatal(s)
		}
		return s["phase"] == "committed"
	})
	for _, id := range []string{"", "fixture"} {
		s := op("update.inspect", obj{"device_id": id, "release": "fixture1"})
		if s["active"] != "fixture1" || s["phase"] != "committed" {
			t.Fatal(s)
		}
	}
	if op("device.inspect", obj{"device_id": "fixture"})["display_name"] != "Fixture PC" {
		t.Fatal("lost display name")
	}
	if got := op("execution.inspect", obj{"request_id": once["request_id"]}); got["state"] != "succeeded" || got["evidence"] != "exit_code" {
		t.Fatal("lost execution receipt", got)
	}
	if got := op("process.execute", once); got["duplicate"] != true || got["stdout"] != nil {
		t.Fatal("re-dispatched after restart", got)
	}
	if op("process.execute", obj{"device_id": "fixture", "command": "printf ready"})["stdout"] != "ready" {
		t.Fatal("command after restart failed")
	}
}
