package ui

import (
	"context"
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/RinoPaw/Reinor/internal/capability"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

//go:embed bridge.jar
var jar []byte

const launcher = `export PATH=/system/bin:/system/xbin; umask 077; d=$(mktemp -d /data/local/tmp/reinor.XXXXXXXX) || exit 1; trap 'rm -f "$d/b.jar"; rmdir "$d"' EXIT; dd bs=1 count=%d 2>/dev/null > "$d/b.jar" || exit 1; chmod 400 "$d/b.jar" || exit 1; CLASSPATH="$d/b.jar" app_process /system/bin --nice-name=reinor-ui dev.reinor.Bridge`

type Bridge struct {
	observations
	mu    sync.Mutex
	in    io.WriteCloser
	out   io.ReadCloser
	timer *time.Timer
}

func (b *Bridge) Features(ctx context.Context) []capability.Status {
	uid := os.Getuid()
	_, err := os.Stat("/system/bin/app_process")
	var dump []byte
	if uid == 2000 && err == nil {
		ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		defer cancel()
		dump, _ = exec.CommandContext(ctx, "/system/bin/dumpsys", "package", "com.android.shell").Output()
	}
	return b.statuses(uid, err == nil, string(dump))
}
func (b *Bridge) closeLocked() {
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
	if b.in != nil {
		b.in.Close()
		b.out.Close()
		b.in = nil
		b.out = nil
	}
}
func (b *Bridge) Close() { b.mu.Lock(); defer b.mu.Unlock(); b.closeLocked() }
func (b *Bridge) start() error {
	script := fmt.Sprintf(launcher, len(jar))
	cmd := exec.Command("/system/bin/sh", "-c", script)
	// Do not pass Termux preload libraries, user secrets or client credentials to shell.
	cmd.Env = []string{"PATH=/system/bin:/system/xbin", "ANDROID_ROOT=/system", "ANDROID_DATA=/data"}
	for _, name := range []string{"ANDROID_ART_ROOT", "ANDROID_I18N_ROOT", "ANDROID_TZDATA_ROOT", "BOOTCLASSPATH", "DEX2OATBOOTCLASSPATH"} {
		if v, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+v)
		}
	}
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return err
	}
	if err = cmd.Start(); err != nil {
		in.Close()
		out.Close()
		return err
	}
	b.in, b.out = in, out
	go func() { _ = cmd.Wait() }()
	return nil
}
func readBlock(r io.Reader, limit uint32) ([]byte, error) {
	var n uint32
	if err := binary.Read(r, binary.BigEndian, &n); err != nil {
		return nil, err
	}
	if n > limit {
		return nil, errors.New("oversized UI response")
	}
	buf := make([]byte, n)
	_, err := io.ReadFull(r, buf)
	return buf, err
}

// The child only receives fixed code and framed JSON over inherited pipes.
// Closing stdin releases UiAutomation on disconnect or after an idle minute.
func (b *Bridge) Call(ctx context.Context, data []byte) ([]byte, []byte, error) {
	var req Command
	if json.Unmarshal(data, &req) != nil {
		return nil, nil, errors.New("invalid command")
	}
	for _, n := range []*int{req.X, req.Y, req.ToX, req.ToY} {
		if n != nil && *n < 0 {
			return nil, nil, errors.New("negative Android coordinate")
		}
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if os.Getuid() != 2000 {
		return nil, nil, errors.New("SHELL_UID_REQUIRED: run as Android shell UID 2000")
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	cold := b.in == nil
	if cold {
		if err := b.start(); err != nil {
			return nil, nil, err
		}
	}
	in, out := b.in, b.out
	stop := context.AfterFunc(ctx, func() { in.Close(); out.Close() })
	defer stop()
	var err error
	if cold {
		_, err = in.Write(jar)
	}
	if err == nil {
		err = binary.Write(in, binary.BigEndian, uint32(len(data)))
	}
	if err == nil {
		_, err = in.Write(data)
	}
	var meta, pixels []byte
	if err == nil {
		meta, err = readBlock(out, 1048576)
	}
	if err == nil {
		pixels, err = readBlock(out, 2500000)
	}
	if err != nil || ctx.Err() != nil {
		b.closeLocked()
		return nil, nil, errors.New("UI bridge interrupted; verify state before retrying")
	}
	if b.timer != nil {
		b.timer.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(time.Minute, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if timer == b.timer {
			b.closeLocked()
		}
	})
	b.timer = timer
	return meta, pixels, nil
}
