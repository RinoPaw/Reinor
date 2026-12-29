package main

import (
	"errors"
	"os"
	"path/filepath"
)

var errEnrollmentBusy = errors.New("another Reinor process holds this enrollment")

// Keep the lock file in place: removing it would let a second process lock
// a different inode. The kernel releases the lock even after a crash.
func acquireEnrollmentLock(credentialPath string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(credentialPath), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(credentialPath+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := lockEnrollmentFile(f); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
