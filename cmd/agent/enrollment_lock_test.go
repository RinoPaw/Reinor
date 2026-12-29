package main

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestEnrollmentLockExclusiveAndReusable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "joined-test.json")
	first, err := acquireEnrollmentLock(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if second, err := acquireEnrollmentLock(path); !errors.Is(err, errEnrollmentBusy) {
		if second != nil {
			second.Close()
		}
		t.Fatalf("duplicate process was not rejected: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	third, err := acquireEnrollmentLock(path)
	if err != nil {
		t.Fatal("lock not released:", err)
	}
	third.Close()
}
