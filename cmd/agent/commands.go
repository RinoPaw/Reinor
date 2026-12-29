package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"sync"

	"github.com/RinoPaw/Reinor/internal/dispatch"
)

func commandSlots() (int, error) {
	v := os.Getenv("REINOR_COMMAND_SLOTS")
	if v == "" {
		return dispatch.DefaultSlots, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > dispatch.MaxSlots {
		return 0, fmt.Errorf("REINOR_COMMAND_SLOTS must be 1-%d", dispatch.MaxSlots)
	}
	return n, nil
}

// Registration happens on the reader before the worker starts, so the next
// frame can cancel even a command that hasn't launched its shell yet.
type commands struct {
	mu     sync.Mutex
	active map[string]context.CancelFunc
}

func (c *commands) start(parent context.Context, id string) (context.Context, func(), bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if id == "" || c.active[id] != nil {
		return nil, nil, false
	}
	if c.active == nil {
		c.active = make(map[string]context.CancelFunc)
	}
	ctx, cancel := context.WithCancel(parent)
	c.active[id] = cancel
	return ctx, func() {
		c.mu.Lock()
		delete(c.active, id)
		c.mu.Unlock()
		cancel()
	}, true
}

func (c *commands) cancel(id string) {
	c.mu.Lock()
	cancel := c.active[id]
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}
