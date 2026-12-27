// Package dispatch defines the per-connection concurrency contract.
package dispatch

import (
	"context"
	"errors"
	"time"
)

const (
	DefaultSlots = 4
	MaxSlots     = 16
	MaxWaiting   = 32
	QueueWait    = 15 * time.Second
)

var (
	ErrFull         = errors.New("device queue full")
	ErrTimeout      = errors.New("device queue wait timed out")
	ErrCancelled    = errors.New("task cancelled before dispatch")
	ErrDisconnected = errors.New("device disconnected before dispatch")
	ErrCapacity     = errors.New("agent capacity exceeded")
)

type gate chan struct{}

type Pool struct {
	commands, tasks, files, probes, captures, ui gate
	waiters                                      gate
}

func New(slots int) *Pool {
	if slots < 1 || slots > MaxSlots {
		panic("invalid command slots")
	}
	tasks := slots - 1
	if tasks == 0 {
		tasks = 1
	}
	return &Pool{
		commands: make(gate, slots),
		tasks:    make(gate, tasks),
		files:    make(gate, 1),
		probes:   make(gate, 1),
		captures: make(gate, 1),
		ui:       make(gate, 1),
		waiters:  make(gate, MaxWaiting),
	}
}

func (p *Pool) Slots() int { return cap(p.commands) }

// Try is used by the Agent reader, which must always be able to receive cancels.
func (p *Pool) Try(kind string) (func(), error) {
	return p.acquire(kind, func(g gate) error {
		select {
		case g <- struct{}{}:
			return nil
		default:
			return ErrCapacity
		}
	})
}

func (p *Pool) Wait(ctx context.Context, kind string, cancel, disconnected <-chan struct{}) (func(), error) {
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
			<-p.waiters
		}
	}()
	take := func(g gate) error {
		select {
		case g <- struct{}{}:
			return nil
		default:
		}
		if timer == nil {
			select {
			case p.waiters <- struct{}{}:
				timer = time.NewTimer(QueueWait)
			default:
				return ErrFull
			}
		}
		select {
		case g <- struct{}{}:
			return nil
		case <-timer.C:
			return ErrTimeout
		case <-ctx.Done():
			return ctx.Err()
		case <-cancel:
			return ErrCancelled
		case <-disconnected:
			return ErrDisconnected
		}
	}
	release, err := p.acquire(kind, take)
	if err != nil {
		return nil, err
	}
	// A free slot and cancellation can become ready at the same time.
	select {
	case <-ctx.Done():
		err = ctx.Err()
	case <-cancel:
		err = ErrCancelled
	case <-disconnected:
		err = ErrDisconnected
	default:
		return release, nil
	}
	release()
	return nil, err
}

func (p *Pool) acquire(kind string, take func(gate) error) (func(), error) {
	var g gate
	switch kind {
	case "execute_task":
		// Obtain the async quota first. Queued tasks cannot hold the last
		// command slot, which remains available to synchronous commands.
		if err := take(p.tasks); err != nil {
			return nil, err
		}
		if err := take(p.commands); err != nil {
			<-p.tasks
			return nil, err
		}
		return func() { <-p.commands; <-p.tasks }, nil
	case "execute":
		g = p.commands
	case "get_capabilities", "task_lookup":
		g = p.probes
	case "ui_request", "managed":
		g = p.ui
	case "capture_screen":
		g = p.captures
	default:
		g = p.files
	}
	if err := take(g); err != nil {
		return nil, err
	}
	return func() { <-g }, nil
}
