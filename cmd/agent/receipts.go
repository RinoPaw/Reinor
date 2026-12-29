package main

import (
	"crypto/sha256"
	"github.com/RinoPaw/Reinor/internal/wire"
	"sync"
	"time"
)

// Retain bounded final results in RAM across reconnects. Never run a command
// from a lookup. Scope by authenticated session identity, including credential.
type receipt struct {
	scope   [32]byte
	key     string
	expires time.Time
	result  wire.Envelope
}
type receiptCache struct {
	mu      sync.Mutex
	entries []receipt
}

var receipts receiptCache

func receiptScope(url, id, token string) [32]byte {
	return sha256.Sum256([]byte(url + "\x00" + id + "\x00" + token))
}
func (c *receiptCache) save(scope [32]byte, key string, r wire.Envelope) {
	if key == "" || len(key) > 128 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= 8 {
		c.entries[0] = receipt{}
		c.entries = c.entries[1:]
	}
	c.entries = append(c.entries, receipt{scope, key, time.Now().Add(15 * time.Minute), r})
	time.AfterFunc(15*time.Minute, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		for len(c.entries) > 0 && time.Now().After(c.entries[0].expires) {
			c.entries[0] = receipt{}
			c.entries = c.entries[1:]
		}
	})
}
func (c *receiptCache) get(scope [32]byte, q wire.Envelope) wire.Envelope {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, v := range c.entries {
		if v.scope == scope && v.key == q.TransferID && v.result.TaskID == q.Command && time.Now().Before(v.expires) {
			r := v.result
			r.TaskID = q.TaskID
			r.Feature = "receipt-v1"
			r.TransferID = q.TransferID
			return r
		}
	}
	return wire.Envelope{Type: "result", TaskID: q.TaskID, Error: "receipt unavailable"}
}
