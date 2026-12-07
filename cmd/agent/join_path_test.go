package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCompatibleJoinPath(t *testing.T) {
	base := t.TempDir()
	current := filepath.Join(base, "Reinor", "joined-test.json")
	legacy := filepath.Join(base, "RinoMesh", "joined-test.json")
	got, err := compatibleJoinPath(base, "test")
	if err != nil || got != current {
		t.Fatalf("fresh enrollment: %q %v", got, err)
	}
	if err := os.MkdirAll(filepath.Dir(legacy), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err = compatibleJoinPath(base, "test")
	if err != nil || got != legacy {
		t.Fatalf("legacy enrollment: %q %v", got, err)
	}
	if err := os.MkdirAll(filepath.Dir(current), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(current, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := compatibleJoinPath(base, "test"); err == nil {
		t.Fatal("ambiguous enrollment accepted")
	}
	if _, err := compatibleJoinPath(base, "../test"); err == nil {
		t.Fatal("invalid device ID accepted")
	}
}
