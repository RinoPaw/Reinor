package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"math/rand"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RinoPaw/Reinor/internal/browser"
	"github.com/RinoPaw/Reinor/internal/capability"
	"github.com/RinoPaw/Reinor/internal/desktop"
	"github.com/RinoPaw/Reinor/internal/dispatch"
	"github.com/RinoPaw/Reinor/internal/execution"
	"github.com/RinoPaw/Reinor/internal/fileops"
	"github.com/RinoPaw/Reinor/internal/ui"
	"github.com/RinoPaw/Reinor/internal/upgrade"
	"github.com/RinoPaw/Reinor/internal/wire"
	"github.com/coder/websocket"
)

func getToken(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		log.Fatalf("token file: %v", err)
	}
	v := strings.TrimSpace(string(data))
	if len(v) < 32 {
		log.Fatal("token needs at least 32 characters")
	}
	return v
}

type limitedBuffer struct {
	mu  sync.Mutex
	b   bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := len(p)
	space := l.max - l.b.Len()
	if space > 0 {
		if space > len(p) {
			space = len(p)
		}
		_, _ = l.b.Write(p[:space])
	}
	return n, nil
}
func (l *limitedBuffer) snapshot() []byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	return bytes.Clone(l.b.Bytes())
}
func exitCode(err error) int32 {
	if err == nil {
		return 0
	}
	var e *exec.ExitError
	if errors.As(err, &e) {
		return int32(e.ExitCode())
	}
	return -1
}

// agentShellCommand selects the native shell for the enrolled device OS.
// Gateway authentication and command deadlines are enforced by the caller.
// shellExecutableForOS chooses an OS-native shell. Termux has its own
// prefix, so /system/bin/sh is a stable absolute path for Android.
func shellExecutableForOS(goos string) string {
	switch goos {
	case "windows":
		return "powershell.exe"
	case "android":
		return "/system/bin/sh"
	default:
		return "/bin/sh"
	}
}

func agentShellCommand(ctx context.Context, command string) *exec.Cmd {
	shell := shellExecutableForOS(runtime.GOOS)
	if runtime.GOOS == "windows" {
		// Leave room for executable name, flags and worst-case Windows
		// argument quoting. Read larger scripts as one UTF-8 input so
		// multiline constructs are parsed together, without a temp file.
		if len(command) > 12<<10 {
			const readScript = `$reader = New-Object System.IO.StreamReader -ArgumentList ([Console]::OpenStandardInput()), ([Text.Encoding]::UTF8); . ([ScriptBlock]::Create($reader.ReadToEnd()))`
			cmd := exec.CommandContext(ctx, shell, "-NoProfile", "-NonInteractive", "-Command", readScript)
			cmd.Stdin = strings.NewReader(command)
			return cmd
		}
		return exec.CommandContext(ctx, shell, "-NoProfile", "-NonInteractive", "-Command", command)
	}
	cmd := exec.CommandContext(ctx, shell, "-c", command)
	if runtime.GOOS == "android" {
		cmd.Env = append(os.Environ(), "PATH="+os.Getenv("PATH")+":/system/bin:/system/xbin")
	}
	return cmd
}

func execute(f wire.Envelope) wire.Envelope { return executeWithContext(context.Background(), f) }

func executeWithContext(parent context.Context, f wire.Envelope) wire.Envelope {
	return executeWithProgress(parent, f, nil)
}
func executeWithProgress(parent context.Context, f wire.Envelope, progress func(wire.Envelope) error) wire.Envelope {
	reply := wire.Envelope{Type: "result", TaskID: f.TaskID}
	if err := wire.ValidateCommand(f.Command); err != nil {
		reply.Error = err.Error()
		return reply
	}
	ms := f.TimeoutMS
	maxMS := uint32(execution.Dispatch.Milliseconds())
	if f.Type == "execute_task" {
		maxMS = uint32(execution.TaskMax.Milliseconds())
	}
	if ms < 1000 || ms > maxMS {
		ms = uint32(execution.Dispatch.Milliseconds())
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(ms)*time.Millisecond)
	defer cancel()
	cmd := agentShellCommand(ctx, f.Command)
	prepareCommand(cmd)
	cmd.WaitDelay = 2 * time.Second
	var killed atomic.Bool
	kill := cmd.Cancel
	cmd.Cancel = func() error {
		err := kill()
		if err == nil {
			killed.Store(true)
		}
		return err
	}
	var out, errout limitedBuffer
	out.max = 65536
	errout.max = 65536
	if f.Type == "execute_task" {
		out.max = wire.MaxTaskOutput
		errout.max = wire.MaxTaskOutput
	}
	cmd.Stdout = &out
	cmd.Stderr = &errout
	err := cmd.Start()
	started := err == nil
	if started {
		if progress == nil || f.Type != "execute_task" {
			err = cmd.Wait()
		} else {
			done := make(chan struct{})
			stopped := make(chan struct{})
			go func() {
				defer close(stopped)
				tick := time.NewTicker(time.Second)
				defer tick.Stop()
				lastOut, lastErr := -1, -1
				for {
					stdout, stderr := out.snapshot(), errout.snapshot()
					if len(stdout) != lastOut || len(stderr) != lastErr {
						if progress(wire.Envelope{Type: "task_progress", TaskID: f.TaskID, Stdout: stdout, Stderr: stderr}) != nil {
							return
						}
						lastOut, lastErr = len(stdout), len(stderr)
					}
					select {
					case <-done:
						return
					case <-tick.C:
					}
				}
			}()
			err = cmd.Wait()
			close(done)
			<-stopped
		}
	}
	reply.ExitCode = exitCode(err)
	reply.Stdout = out.snapshot()
	reply.Stderr = errout.snapshot()
	if err != nil && errors.Is(ctx.Err(), context.Canceled) && (killed.Load() || !started) {
		reply.Error = "task cancelled"
	} else if errors.Is(ctx.Err(), context.DeadlineExceeded) && (f.Type != "execute_task" || err != nil) {
		reply.Error = "execution deadline exceeded"
	} else if err != nil && reply.ExitCode == -1 {
		reply.Error = fmt.Sprintf("launch failed: %v", err)
	}
	return reply
}
func agentFeatures(ctx context.Context, bridge *ui.Bridge, permanent bool) ([]byte, error) {
	statuses := []capability.Status{desktop.Capability(), {ID: capability.FileV2, Supported: true, Available: true}, {ID: capability.AsyncTask, Supported: true, Available: true}}
	if permanent {
		statuses = append(statuses, capability.Status{ID: capability.Receipt, Supported: true, Available: true})
		statuses = append(statuses,
			capability.Status{ID: capability.FileBatch, Supported: true, Available: true},
			capability.Status{ID: capability.FileFetch, Supported: true, Available: true},
		)
		statuses = append(statuses, bridge.Features(ctx)...)
		if browser.Enabled() {
			statuses = append(statuses, capability.Status{ID: browser.Feature, Supported: true, Available: true})
		}
		if upgrade.Enabled() {
			statuses = append(statuses, capability.Status{ID: upgrade.Feature, Supported: true, Available: true})
		}
	}
	return capability.Encode(statuses)
}
func capabilitySnapshot(ctx context.Context, bridge *ui.Bridge, taskID string, permanent bool) wire.Envelope {
	reply := wire.Envelope{Type: "capabilities_result", TaskID: taskID}
	payload, err := agentFeatures(ctx, bridge, permanent)
	if err != nil {
		reply.Error = err.Error()
		return reply
	}
	reply.Capabilities = payload
	return reply
}

func captureScreen(f wire.Envelope) wire.Envelope {
	reply := wire.Envelope{Type: "capture_result", TaskID: f.TaskID}
	status := desktop.Capability()
	if !status.Supported || !status.Available {
		reply.ErrorCode = status.Reason
		if reply.ErrorCode == "" {
			reply.ErrorCode = capability.Unsupported
		}
		reply.Error = fmt.Sprintf("%s is unavailable: %s", status.ID, reply.ErrorCode)
		return reply
	}
	shot, err := desktop.CaptureScreen(int(f.Width), int(f.Quality))
	if err != nil {
		reply.Error = err.Error()
		reply.ErrorCode = capability.CaptureFailed
		if errors.Is(err, desktop.ErrNoDesktopSession) {
			reply.ErrorCode = capability.NoDesktopSession
		}
		return reply
	}
	reply.Data = shot.Data
	reply.MIMEType = shot.MIMEType
	reply.Width = uint32(shot.Width)
	reply.Height = uint32(shot.Height)
	reply.OriginX = int32(shot.OriginX)
	reply.OriginY = int32(shot.OriginY)
	reply.PhysicalWidth = uint32(shot.PhysicalWidth)
	reply.PhysicalHeight = uint32(shot.PhysicalHeight)
	return reply
}

func session(parent context.Context, url, id, token string) error {
	slots, err := commandSlots()
	if err != nil {
		return err
	}
	permanent := !strings.HasPrefix(id, "temp-")
	scope := receiptScope(url, id, token)
	var bridge ui.Bridge
	defer bridge.Close()
	pool := dispatch.New(slots)
	header := http.Header{"Authorization": []string{"Bearer " + token}}
	ctx, stop := context.WithTimeout(parent, 15*time.Second)
	c, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: header, HTTPClient: gatewayHTTPClient})
	stop()
	if err != nil {
		return err
	}
	defer c.CloseNow()
	c.SetReadLimit(wire.MaxFrame)
	capabilities, err := agentFeatures(parent, &bridge, permanent)
	if err != nil {
		return fmt.Errorf("collect device capabilities: %w", err)
	}
	hello, _ := wire.Marshal(wire.Envelope{Type: "hello", DeviceID: id, OS: runtime.GOOS, Capabilities: capabilities, Feature: "file-v1", CommandSlots: uint32(slots)})
	if err := c.Write(parent, websocket.MessageBinary, hello); err != nil {
		return err
	}
	log.Printf("connected to gateway device=%s", id)
	var writeMu sync.Mutex
	var running commands
	streamBusy := make(chan struct{}, 1)
	var streamMu sync.Mutex
	var streamID string
	var streamCancel context.CancelFunc
	files := newFileTransfers()
	defer files.closeAll()
	connection, closeConn := context.WithCancel(parent)
	defer closeConn()
	// Ping requires the read loop below to be active. Detect half-open
	// network connections even if no commands are currently arriving.
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-connection.Done():
				return
			case <-ticker.C:
				pingCtx, cancel := context.WithTimeout(connection, 10*time.Second)
				err := c.Ping(pingCtx)
				cancel()
				if err != nil {
					log.Print("Gateway heartbeat failed")
					closeConn()
					_ = c.CloseNow()
					return
				}
			}
		}
	}()
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-connection.Done():
				return
			case <-ticker.C:
				files.reapExpired(time.Now())
			}
		}
	}()
	send := func(frame wire.Envelope) error {
		data, err := wire.Marshal(frame)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		ctx, cancel := context.WithTimeout(connection, 6*time.Second)
		defer cancel()
		return c.Write(ctx, websocket.MessageBinary, data)
	}
	for {
		typ, data, err := c.Read(connection)
		if err != nil {
			return err
		}
		if typ != websocket.MessageBinary {
			continue
		}
		f, err := wire.Unmarshal(data)
		if err != nil {
			return err
		}
		if f.Type == "registered" && permanent && upgrade.Enabled() {
			upgrade.Ready()
			continue
		}
		if f.Type == "cancel_task" {
			running.cancel(f.TaskID)
			continue
		}
		if f.Type == "file_v2_cancel" {
			streamMu.Lock()
			if streamID == f.TransferID && streamCancel != nil {
				streamCancel()
			}
			streamMu.Unlock()
			continue
		}
		if f.Type == "file_v2_send" || f.Type == "file_v2_receive" {
			select {
			case streamBusy <- struct{}{}:
				streamCtx, stopStream := context.WithCancel(connection)
				streamMu.Lock()
				streamID = f.TransferID
				streamCancel = stopStream
				streamMu.Unlock()
				go func(f wire.Envelope) {
					defer func() {
						stopStream()
						streamMu.Lock()
						streamID = ""
						streamCancel = nil
						streamMu.Unlock()
						<-streamBusy
					}()
					reply := wire.Envelope{Type: "file_result", TaskID: f.TaskID}
					var err error
					if f.Type == "file_v2_receive" {
						err = receiveFileV2(streamCtx, url, f)
					} else {
						err = sendFileV2(streamCtx, url, f)
					}
					if err != nil {
						reply.Error = err.Error()
					}
					_ = send(reply)
				}(f)
			default:
				_ = send(wire.Envelope{Type: "file_result", TaskID: f.TaskID, Error: "file stream busy"})
			}
			continue
		}
		if f.Type != "managed" && f.Type != "ui_request" && f.Type != "task_lookup" && f.Type != "execute" && f.Type != "execute_task" && f.Type != "capture_screen" && f.Type != "get_capabilities" && !strings.HasPrefix(f.Type, "file_") {
			continue
		}
		release, err := pool.Try(f.Type)
		if err != nil {
			kind := "result"
			switch f.Type {
			case "capture_screen":
				kind = "capture_result"
			case "get_capabilities":
				kind = "capabilities_result"
			default:
				if strings.HasPrefix(f.Type, "file_") {
					kind = "file_result"
				}
			}
			_ = send(wire.Envelope{Type: kind, TaskID: f.TaskID, Error: err.Error()})
			continue
		}
		execCtx := connection
		var finish func()
		if f.Type == "execute" || f.Type == "execute_task" || f.Type == "managed" || f.Type == "ui_request" || f.Type == fileops.Batch || f.Type == fileops.Fetch {
			var ok bool
			execCtx, finish, ok = running.start(connection, f.TaskID)
			if !ok {
				release()
				_ = send(wire.Envelope{Type: "result", TaskID: f.TaskID, Error: "missing or duplicate task ID"})
				continue
			}
		}
		go func() {
			var reply wire.Envelope
			switch f.Type {
			case "capture_screen":
				reply = captureScreen(f)
			case "get_capabilities":
				reply = capabilitySnapshot(execCtx, &bridge, f.TaskID, permanent)
			case "managed":
				reply = managedRequest(execCtx, f, id, permanent)
				finish()
			case "ui_request", "task_lookup":
				if !permanent {
					reply = wire.Envelope{Type: "result", TaskID: f.TaskID, Error: "permanent device required"}
				} else if f.Type == "ui_request" {
					reply = bridge.Handle(execCtx, f, id)
				} else {
					reply = receipts.get(scope, f)
				}
				if finish != nil {
					finish()
				}
			case fileops.Batch, fileops.Fetch:
				reply = deliverFiles(execCtx, f, permanent)
				finish()
			case "execute", "execute_task":
				reply = executeWithProgress(execCtx, f, send)
				if permanent && f.Type == "execute_task" && f.Feature == "receipt-v1" {
					receipts.save(scope, f.TransferID, reply)
				}
				finish()
			default:
				reply = files.handle(f)
			}
			// A terminal frame authorizes the next request immediately.
			release()
			if err := send(reply); err != nil {
				log.Printf("send result: %v", err)
				_ = c.CloseNow()
			}
		}()
	}
}
func main() {
	if len(os.Args) == 2 && os.Args[1] == "ui-doctor" {
		var b ui.Bridge
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		meta, _, err := b.Call(ctx, []byte("{\"op\":\"probe\"}"))
		b.Close()
		cancel()
		if err != nil {
			log.Fatal(err)
		}
		var probe map[string]any
		if err := json.Unmarshal(meta, &probe); err != nil {
			log.Fatal(err)
		}
		probe["capabilities"] = b.Features(context.Background())
		payload, _ := json.Marshal(probe)
		fmt.Println(string(payload))
		return
	}
	if len(os.Args) == 1 || os.Args[1] == "run" || os.Args[1] == "status" || os.Args[1] == "doctor" {
		mode, args := "run", os.Args[1:]
		if len(args) > 0 {
			mode, args = args[0], args[1:]
		}
		if err := enrolledMain(mode, args); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "update" {
		if err := updateMain(os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "join" {
		if err := joinMain(os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	url := flag.String("url", "", "WSS gateway URL")
	device := flag.String("device", "", "stable device identifier")
	tokenPath := flag.String("token-file", "", "path to agent bearer token")
	flag.Parse()
	if *tokenPath == "" {
		log.Fatal("-token-file required")
	}
	if *device == "" {
		*device = os.Getenv("REINOR_DEVICE")
	}
	if !validLocalDeviceID(*device) {
		log.Fatal("set -device or REINOR_DEVICE to a valid device ID")
	}
	if *url == "" {
		_, ws, err := resolveJoin(os.Getenv("REINOR_GATEWAY"), "")
		if err != nil {
			log.Fatal("set -url or REINOR_GATEWAY")
		}
		*url = ws
	}
	bindGateway(*url)
	token := getToken(*tokenPath)
	backoff := time.Second
	for {
		started := time.Now()
		err := session(context.Background(), *url, *device, token)
		if time.Since(started) > time.Minute {
			backoff = time.Second
		}
		log.Printf("gateway disconnected: %v", err)
		delay := backoff + time.Duration(rand.Int63n(int64(backoff/2+1)))
		time.Sleep(delay)
		if backoff < 30*time.Second {
			backoff *= 2
			if backoff > 30*time.Second {
				backoff = 30 * time.Second
			}
		}
	}
}
