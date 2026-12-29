package main

import (
	"path/filepath"
	"testing"

	"github.com/RinoPaw/Reinor/internal/task"
)

func TestTaskRetryIdentity(t *testing.T) {
	key := "random-test-key-123456"
	id, fp, err := taskRetryIdentity("device", "command", 30, key)
	if err != nil || len(id) != 32 || len(fp) != 64 {
		t.Fatal("invalid retry identity", err)
	}
	id2, fp2, err := taskRetryIdentity("device", "command", 30, key)
	if err != nil || id2 != id || fp2 != fp {
		t.Fatal("retry identity changed")
	}
	id2, fp2, err = taskRetryIdentity("device", "other", 30, key)
	if err != nil || id2 != id || fp2 == fp {
		t.Fatal("changed request not distinguished")
	}
	s, err := task.Open(filepath.Join(t.TempDir(), "tasks"))
	if err != nil {
		t.Fatal(err)
	}
	r := task.Record{ID: id, DeviceID: "device", TimeoutSeconds: 30, RequestFingerprint: fp}
	if err := s.Begin(r); err != nil {
		t.Fatal(err)
	}
	if _, found, err := matchingTask(s, id, fp); !found || err != nil {
		t.Fatal("original task not recovered", err)
	}
	if _, found, err := matchingTask(s, id, fp2); !found || err == nil {
		t.Fatal("changed request accepted")
	}
}
