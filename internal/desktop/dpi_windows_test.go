package desktop

import (
	"runtime"
	"testing"
)

// Exercise the missing-export path on a modern Windows runner without
// reading any screen pixels.
func TestMissingThreadDPIExport(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	missing := user32.NewProc("ReinorMissingDPIExport")
	for i := 0; i < 2; i++ {
		restore, err := enterDPI(missing)
		if err != nil {
			t.Fatal(err)
		}
		restore()
	}
}
