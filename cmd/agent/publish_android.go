package main

import "golang.org/x/sys/unix"

// Android may deny link(2) even in an app's private files directory.
func publishNoReplace(from, to string) error {
	return unix.Renameat2(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_NOREPLACE)
}
