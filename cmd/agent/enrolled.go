package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Find an existing enrollment without making a new join request. Never
// choose between multiple identities silently.
func enrolledPaths(base, device string) ([]string, error) {
	if device != "" && !validLocalDeviceID(device) {
		return nil, errors.New("invalid device name")
	}
	var paths []string
	for _, dir := range []string{"Reinor", "RinoMesh"} {
		entries, err := os.ReadDir(filepath.Join(base, dir))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			name := entry.Name()
			if !strings.HasPrefix(name, "joined-") || !strings.HasSuffix(name, ".json") {
				continue
			}
			id := strings.TrimSuffix(strings.TrimPrefix(name, "joined-"), ".json")
			if !validLocalDeviceID(id) || (device != "" && device != id) {
				continue
			}
			paths = append(paths, filepath.Join(base, dir, name))
		}
	}
	sort.Strings(paths)
	return paths, nil
}

func loadEnrolledCredential(path string) (joinCredential, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return joinCredential{}, err
	}
	var saved joinCredential
	if json.Unmarshal(data, &saved) != nil {
		return joinCredential{}, errors.New("invalid enrollment file")
	}
	endpoint, _, err := joinURL(saved.Gateway)
	if err != nil || endpoint != saved.Gateway || !validLocalDeviceID(saved.DeviceID) ||
		!strings.HasPrefix(saved.Ticket, "join_secret_") || saved.Pending {
		return joinCredential{}, errors.New("enrollment is invalid or pending; use join to complete enrollment")
	}
	return saved, nil
}

func enrolledMain(mode string, args []string) error {
	fs := flag.NewFlagSet(mode, flag.ContinueOnError)
	device := fs.String("device", "", "existing enrolled device ID")
	file := fs.String("credential-file", "", "explicit existing enrollment file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	path := *file
	if path == "" {
		base := os.Getenv("LOCALAPPDATA")
		if base == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			base = filepath.Join(home, ".config")
		}
		paths, err := enrolledPaths(base, *device)
		if err != nil {
			return err
		}
		if len(paths) != 1 {
			return fmt.Errorf("found %d matching enrollments; use join for initial enrollment or -credential-file to select one", len(paths))
		}
		path = paths[0]
	}
	saved, err := loadEnrolledCredential(path)
	if err != nil {
		return err
	}
	if *device != "" && saved.DeviceID != *device {
		return errors.New("enrollment device mismatch")
	}
	_, ws, err := joinURL(saved.Gateway)
	if err != nil {
		return err
	}
	switch mode {
	case "status":
		state := "not_running"
		lock, err := acquireEnrollmentLock(path)
		if errors.Is(err, errEnrollmentBusy) {
			state = "running_or_enrolling"
		} else if err != nil {
			return fmt.Errorf("check enrollment lock: %w", err)
		} else {
			lock.Close()
		}
		fmt.Printf("enrollment=approved device=%s gateway=%s process=%s\n", saved.DeviceID, saved.Gateway, state)
		return nil
	case "doctor":
		u, err := url.Parse(saved.Gateway)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := net.DefaultResolver.LookupHost(ctx, u.Hostname()); err != nil {
			return errors.New("DNS lookup failed")
		}
		fmt.Println("DNS=ok")
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, saved.Gateway+"/healthz", nil)
		if err != nil {
			return err
		}
		client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := client.Do(req)
		if err != nil {
			return errors.New("Gateway HTTP/TCP/TLS probe failed")
		}
		defer resp.Body.Close()
		fmt.Printf("gateway_http=%d websocket_auth=not_checked\n", resp.StatusCode)
		if resp.StatusCode != http.StatusOK {
			return errors.New("Gateway health endpoint did not return HTTP 200")
		}
		return nil
	}
	lock, err := acquireEnrollmentLock(path)
	if err != nil {
		return err
	}
	defer lock.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return reconnectEnrolled(ctx, ws, saved, session)
}

func reconnectEnrolled(ctx context.Context, ws string, saved joinCredential, connect func(context.Context, string, string, string) error) error {
	backoff := time.Second
	for ctx.Err() == nil {
		started := time.Now()
		err := connect(ctx, ws, saved.DeviceID, saved.Ticket)
		if ctx.Err() != nil {
			break
		}
		if time.Since(started) > time.Minute {
			backoff = time.Second
		}
		// Do not print credentials or raw remote responses in lifecycle logs.
		log.Printf("Gateway disconnected (error=%t); reconnecting", err != nil)
		delay := backoff + time.Duration(rand.Int63n(int64(backoff/2+1)))
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
		backoff *= 2
		if backoff > 30*time.Second {
			backoff = 30 * time.Second
		}
	}
	return nil
}
