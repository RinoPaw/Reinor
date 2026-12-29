package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnrollmentPathAndDiscoveryAgree(t *testing.T) {
	base := t.TempDir()
	t.Setenv("LOCALAPPDATA", base)
	want := filepath.Join(base, "Reinor", "joined-test.json")
	if got, err := joinFile("test"); err != nil || got != want {
		t.Fatalf("fresh path: %q %v", got, err)
	}
	if _, err := joinFile("../test"); err == nil {
		t.Fatal("invalid device name accepted")
	}
	other := filepath.Join(base, "other", "joined-test.json")
	if err := os.MkdirAll(filepath.Dir(other), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("not an enrollment"), 0600); err != nil {
		t.Fatal(err)
	}
	if found, err := enrolledPaths(base, ""); err != nil || len(found) != 0 {
		t.Fatal(found, err)
	}
	if err := os.MkdirAll(filepath.Dir(want), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(base, "Reinor", "joined-invalid.json"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(want, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	if found, err := enrolledPaths(base, ""); err != nil || len(found) != 1 || found[0] != want {
		t.Fatal(found, err)
	}
}
