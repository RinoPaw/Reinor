package main

import (
	"path/filepath"
	"testing"
)

func TestSignerHome(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", base)
	if dir, err := homePath(""); err != nil || dir != filepath.Join(base, "reinor", "signer") {
		t.Fatal(dir, err)
	}
	override := filepath.Join(base, "existing")
	if dir, err := homePath(override); err != nil || dir != override {
		t.Fatal(dir, err)
	}
}
