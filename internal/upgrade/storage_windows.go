package upgrade

import "golang.org/x/sys/windows"

func space(dir string, n uint64) bool {
	p, e := windows.UTF16PtrFromString(dir)
	var avail uint64
	return e == nil && windows.GetDiskFreeSpaceEx(p, &avail, nil, nil) == nil && avail >= n
}
func syncDir(string) error { return nil }
func lock(f windows.Handle) error {
	return windows.LockFileEx(f, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
}
func lockFile(fd uintptr) error { return lock(windows.Handle(fd)) }
