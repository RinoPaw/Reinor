package main

import (
	"context"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

func prepareCommand(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		// Bound tree cleanup separately from the cancelled request. If the
		// native tool fails, still terminate the process we started.
		dir, err := windows.GetSystemDirectory()
		if err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			kill := exec.CommandContext(ctx, filepath.Join(dir, "taskkill.exe"), "/PID", strconv.Itoa(cmd.Process.Pid), "/T", "/F")
			kill.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
			if kill.Run() == nil {
				return nil
			}
		}
		return cmd.Process.Kill()
	}
}
