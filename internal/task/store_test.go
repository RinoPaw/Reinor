package task

import (
	"strings"
	"testing"
)

func TestLifecycle(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("a", 32)
	if err = s.Begin(Record{ID: id, DeviceID: "pc", TimeoutSeconds: 300}); err != nil {
		t.Fatal(err)
	}
	if err = s.Begin(Record{ID: id, DeviceID: "pc", TimeoutSeconds: 300}); err == nil {
		t.Fatal("accepted duplicate task ID")
	}
	if err = s.Update(id, Dispatched, nil, "", "", ""); err != nil {
		t.Fatal(err)
	}
	code := int32(0)
	if err = s.Update(id, Succeeded, &code, "hello", "", ""); err != nil {
		t.Fatal(err)
	}
	if err = s.Update(id, Failed, nil, "", "", ""); err == nil {
		t.Fatal("mutated terminal state")
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	r, ok := s.Get(id)
	if !ok || r.Status != Succeeded || r.Stdout != "hello" || r.ExitCode == nil || *r.ExitCode != 0 {
		t.Fatalf("%+v", r)
	}
	if got := s.List("pc", 10); len(got) != 1 || got[0].Stdout != "" {
		t.Fatalf("%+v", got)
	}
	id = strings.Repeat("c", 32)
	if err = s.Begin(Record{ID: id, DeviceID: "pc", TimeoutSeconds: 300}); err != nil {
		t.Fatal(err)
	}
	if err = s.Update(id, Dispatched, nil, "", "", ""); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	r, ok = s.Get(id)
	if !ok || r.Status != Unknown {
		t.Fatalf("%+v", r)
	}
}

func TestProgressAndCancelSurviveRestart(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("d", 32)
	if err = s.Begin(Record{ID: id, DeviceID: "pc", TimeoutSeconds: 300}); err != nil {
		t.Fatal(err)
	}
	signal := s.CancelSignal(id)
	if err = s.Update(id, Dispatched, nil, "", "", ""); err != nil {
		t.Fatal(err)
	}
	if err = s.UpdateProgress(id, "first", ""); err != nil {
		t.Fatal(err)
	}
	if err = s.UpdateProgress(id, "", ""); err == nil {
		t.Fatal("regressing output accepted")
	}
	r, err := s.RequestCancel(id)
	if err != nil || !r.CancelRequested || r.Status != Running {
		t.Fatalf("cancel: %+v %v", r, err)
	}
	select {
	case <-signal:
	default:
		t.Fatal("cancel signal not closed")
	}
	if _, err = s.RequestCancel(id); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	r, ok := s.Get(id)
	if !ok || r.Status != Unknown || r.Stdout != "first" || !r.CancelRequested {
		t.Fatalf("restart: %+v", r)
	}
}

func TestBinaryOutputSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("e", 32)
	if err := s.Begin(Record{ID: id, DeviceID: "test", TimeoutSeconds: 30}); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(id, Dispatched, nil, "", "", ""); err != nil {
		t.Fatal(err)
	}
	want := string([]byte{0, 255, 128, 0xe4, 0xb8})
	if err := s.UpdateProgress(id, want, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateProgress(id, strings.Repeat("x", len(want)), ""); err == nil {
		t.Fatal("rewritten output accepted")
	}
	if err := s.Update(id, Succeeded, nil, want+"tail", "", ""); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := s.Get(id)
	if !ok || got.Stdout != want+"tail" {
		t.Fatal("binary output changed after restart")
	}
}

func TestLegacyTextRecord(t *testing.T) {
	r, err := decodeRecord([]byte(`{"task_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","stdout":"legacy text"}`))
	if err != nil || r.Stdout != "legacy text" {
		t.Fatal("legacy record incompatible", err)
	}
}

func TestParallelTasksCancelIndependently(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a, b := strings.Repeat("a", 32), strings.Repeat("b", 32)
	for _, id := range []string{a, b} {
		if err := s.Begin(Record{ID: id, DeviceID: "pc", TimeoutSeconds: 10}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.RequestCancel(a); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.CancelSignal(b):
		t.Fatal("cancelled unrelated task")
	default:
	}
}

func TestReconcileOnce(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("d", 32)
	if err = s.Begin(Record{ID: id, DeviceID: "phone", TimeoutSeconds: 10}); err != nil {
		t.Fatal(err)
	}
	if err = s.Update(id, Dispatched, nil, "", "", ""); err != nil {
		t.Fatal(err)
	}
	if err = s.UpdateProgress(id, "hea", ""); err != nil {
		t.Fatal(err)
	}
	if err = s.Update(id, Unknown, nil, "", "", "lost"); err != nil {
		t.Fatal(err)
	}
	r, _ := s.Get(id)
	if s.Reconcile(r, Succeeded, 0, "wrong", "", "") == nil {
		t.Fatal("conflicting receipt")
	}
	if err = s.Reconcile(r, Succeeded, 0, "head", "", ""); err != nil {
		t.Fatal(err)
	}
	if s.Reconcile(r, Failed, 1, "head", "", "") == nil {
		t.Fatal("terminal outcome changed")
	}
}
