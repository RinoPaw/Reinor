package dispatch

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestIndependentLimits(t *testing.T) {
	p := New(4)
	for _, kind := range []string{"execute_task", "execute_task", "execute_task", "execute", "file_read", "capture_screen", "get_capabilities"} {
		release, err := p.Try(kind)
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		defer release()
	}
	for _, kind := range []string{"execute", "execute_task", "file_chunk", "capture_screen", "get_capabilities"} {
		if _, err := p.Try(kind); !errors.Is(err, ErrCapacity) {
			t.Fatalf("unexpected admission %s: %v", kind, err)
		}
	}
}

func TestBoundedQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := New(1)
		release, _ := p.Try("execute")
		results := make(chan error, MaxWaiting)
		for range MaxWaiting {
			go func() {
				_, err := p.Wait(t.Context(), "execute_task", nil, nil)
				results <- err
			}()
		}
		synctest.Wait()
		if _, err := p.Wait(t.Context(), "execute", nil, nil); !errors.Is(err, ErrFull) {
			t.Fatalf("overflow: %v", err)
		}
		time.Sleep(QueueWait)
		for range MaxWaiting {
			if err := <-results; !errors.Is(err, ErrTimeout) {
				t.Fatalf("timeout: %v", err)
			}
		}
		release()
		if len(p.waiters) != 0 || len(p.tasks) != 0 || len(p.commands) != 0 {
			t.Fatal("leaked queue or quota")
		}
	})
}

func TestQueueCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := New(2)
		r1, _ := p.Try("execute")
		r2, _ := p.Try("execute")
		defer r1()
		defer r2()
		for i, want := range []error{context.Canceled, ErrCancelled, ErrDisconnected} {
			ctx, stop := context.WithCancel(t.Context())
			cancel, gone := make(chan struct{}), make(chan struct{})
			done := make(chan error, 1)
			go func() {
				_, err := p.Wait(ctx, "execute_task", cancel, gone)
				done <- err
			}()
			synctest.Wait()
			switch i {
			case 0:
				stop()
			case 1:
				close(cancel)
			case 2:
				close(gone)
			}
			if err := <-done; !errors.Is(err, want) || len(p.tasks) != 0 || len(p.waiters) != 0 {
				t.Fatalf("wanted %v, got %v", want, err)
			}
			stop()
		}
	})
}
