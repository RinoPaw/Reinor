package desktop

import (
	"errors"
	"fmt"
	"sync"
	"syscall"
)

var (
	systemDPIOnce sync.Once
	systemDPIErr  error
)

// enterDPI runs on a locked OS thread. Windows 7 has only process-wide DPI
// awareness. Calling LazyProc.Call on an absent export would panic at hello.
func enterDPI(thread *syscall.LazyProc) (restore func(), err error) {
	if thread.Find() == nil {
		previous, _, callErr := thread.Call(^uintptr(3)) // PER_MONITOR_AWARE_V2
		if previous == 0 {
			return nil, fmt.Errorf("enable per-monitor DPI awareness: %v", callErr)
		}
		return func() { thread.Call(previous) }, nil
	}
	systemDPIOnce.Do(func() {
		check := user32.NewProc("IsProcessDPIAware")
		set := user32.NewProc("SetProcessDPIAware")
		if check.Find() != nil || set.Find() != nil {
			systemDPIErr = errors.New("system DPI awareness unavailable")
			return
		}
		if aware, _, _ := check.Call(); aware == 0 {
			if ok, _, _ := set.Call(); ok == 0 {
				systemDPIErr = errors.New("enable system DPI awareness failed")
			}
		}
	})
	if systemDPIErr != nil {
		return nil, systemDPIErr
	}
	return func() {}, nil
}
