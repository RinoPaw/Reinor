package upgrade

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const nonceEnv = "REINOR_READY_NONCE"

func Ready() {
	if nonce := os.Getenv(nonceEnv); Enabled() && nonce != "" {
		_ = Write(Dir(), "ready.json", nonce)
	}
}

type child struct {
	cmd    *exec.Cmd
	exited chan struct{}
	nonce  string
}

func launch(dir, id string, args []string) (*child, error) {
	var b [16]byte
	if _, e := rand.Read(b[:]); e != nil {
		return nil, e
	}
	p := &child{cmd: exec.Command(binary(dir, id), args...), exited: make(chan struct{}), nonce: hex.EncodeToString(b[:])}
	for _, v := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(v), "REINOR_RELEASE_TOKEN=") {
			p.cmd.Env = append(p.cmd.Env, v)
		}
	}
	p.cmd.Env = append(p.cmd.Env, env+"="+dir, nonceEnv+"="+p.nonce)
	p.cmd.Stdout, p.cmd.Stderr = os.Stdout, os.Stderr
	if e := p.cmd.Start(); e != nil {
		return nil, errors.New("cannot start release")
	}
	go func() { _ = p.cmd.Wait(); close(p.exited) }()
	return p, nil
}
func (p *child) stop() {
	if p == nil {
		return
	}
	select {
	case <-p.exited:
		return
	default:
	}
	_ = p.cmd.Process.Kill()
	<-p.exited
}
func (p *child) wait(ctx context.Context, dir string) bool {
	limit := time.NewTimer(90 * time.Second)
	defer limit.Stop()
	tick := time.NewTicker(300 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-limit.C:
			return false
		case <-p.exited:
			return false
		case <-tick.C:
			var nonce string
			if read(dir, "ready.json", &nonce) == nil && nonce == p.nonce {
				return true
			}
		}
	}
}
func recoverState(dir string, s *State) error {
	switch s.Phase {
	case "activating", "verifying", "rolling_back":
		return transition(dir, s, "rolling_back", "interrupted switch")
	case "downloading":
		return transition(dir, s, "failed", "interrupted download")
	}
	return nil
}
func intact(dir string, m Manifest) bool {
	f, e := os.Open(binary(dir, m.Release))
	if e != nil {
		return false
	}
	defer f.Close()
	return matches(f, io.Discard, m)
}

// Run owns child lifetime. It never depends on a control connection, a GUI
// session, or the survival of the process being replaced.
func Run(ctx context.Context, dir string, args []string) error {
	if !filepath.IsAbs(dir) {
		return errors.New("absolute supervisor directory required")
	}
	c, e := Policy(dir)
	if e != nil {
		return e
	}
	f, e := os.OpenFile(filepath.Join(dir, "supervisor.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	if lockFile(f.Fd()) != nil {
		return errors.New("supervisor already running")
	}
	s, e := Load(dir)
	if e != nil {
		return e
	}
	if e = recoverState(dir, &s); e != nil {
		return e
	}
	var p *child
	defer func() { p.stop() }()
	start := func(id string) bool { p.stop(); p, e = launch(dir, id, args); return e == nil && p.wait(ctx, dir) }
	rollback := func(reason string) error {
		if e := transition(dir, &s, "rolling_back", reason); e != nil {
			return e
		}
		if s.Previous == "" || !start(s.Previous) {
			return transition(dir, &s, "failed", "rollback health check failed")
		}
		s.Active = s.Previous
		s.Previous = ""
		return transition(dir, &s, "rolled_back", reason)
	}
	if s.Phase == "rolling_back" {
		if e = rollback(s.Reason); e != nil {
			return e
		}
	} else {
		p, e = launch(dir, s.Active, args)
		if e != nil {
			return e
		}
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if p == nil {
			return errors.New("no healthy child")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-p.exited:
			return errors.New("supervised process exited")
		case <-ticker.C:
		}
		var j Job
		if e = read(dir, "request.json", &j); os.IsNotExist(e) {
			continue
		} else if e != nil {
			return e
		}
		if allowed(s, j) && ValidRelease(j.ID) {
			switch j.Action {
			case "plan":
				s.ID = j.ID
				s.Target, e = plan(ctx, c, j.ID, s.Sequence)
				if e != nil {
					e = transition(dir, &s, "failed", e.Error())
				} else {
					e = transition(dir, &s, "planned", "")
				}
			case "stage":
				if e = transition(dir, &s, "downloading", ""); e != nil {
					return e
				}
				if err := stage(ctx, dir, c, s.Target); err != nil {
					e = transition(dir, &s, "failed", err.Error())
				} else {
					e = transition(dir, &s, "staged", "")
				}
			case "apply":
				if s.Target.Release != s.ID || !intact(dir, s.Target) {
					e = transition(dir, &s, "failed", "staged digest mismatch")
					break
				}
				s.Previous = s.Active
				if e = transition(dir, &s, "activating", ""); e != nil {
					return e
				}
				if e = transition(dir, &s, "verifying", ""); e != nil {
					return e
				}
				if start(s.ID) {
					s.Active = s.ID
					s.Sequence = s.Target.Sequence
					e = transition(dir, &s, "committed", "")
				} else {
					e = rollback("candidate failed readiness")
				}
			case "rollback":
				e = rollback("owner requested rollback")
			}
			if e != nil {
				return e
			}
		}
		if e = os.Remove(filepath.Join(dir, "request.json")); e != nil {
			return e
		}
	}
}
