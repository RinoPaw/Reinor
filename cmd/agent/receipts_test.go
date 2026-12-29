package main

import (
	"github.com/RinoPaw/Reinor/internal/wire"
	"testing"
)

func TestReceiptScope(t *testing.T) {
	var c receiptCache
	a := receiptScope("g", "a", "cred")
	c.save(a, "key", wire.Envelope{Type: "result", TaskID: "original", Stdout: []byte("ok")})
	q := wire.Envelope{TaskID: "lookup", Command: "original", TransferID: "key"}
	if r := c.get(a, q); r.Feature != "receipt-v1" || r.TaskID != "lookup" || string(r.Stdout) != "ok" {
		t.Fatal(r)
	}
	if r := c.get(receiptScope("g", "a", "other"), q); r.Error == "" {
		t.Fatal("different credential obtained receipt")
	}
	q.TransferID = "other"
	if r := c.get(a, q); r.Error == "" {
		t.Fatal("wrong dispatch obtained receipt")
	}
}
