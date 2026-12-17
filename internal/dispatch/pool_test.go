package dispatch

import (
	"errors"
	"testing"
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
