package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProvisionedPublisherKeyCannotBeBypassed(t *testing.T) {
	pin := filepath.Join(t.TempDir(), "agent.publisher-key")
	if key, err := resolveUpdateTrust(pin, "", ""); err != nil || key != "" {
		t.Fatal("legacy explicit checksum mode changed")
	}
	if err := os.WriteFile(pin, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveUpdateTrust(pin, "", ""); err == nil {
		t.Fatal("missing signature accepted")
	}
	if _, err := resolveUpdateTrust(pin, pin+".other", "signature"); err == nil {
		t.Fatal("publisher key override accepted")
	}
	if key, err := resolveUpdateTrust(pin, "", "signature"); err != nil || key != pin {
		t.Fatal("configured publisher key not used")
	}
}
