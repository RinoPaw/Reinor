package main

import (
	"errors"
	"os"
	"path/filepath"
)

// Once a publisher key is provisioned beside the executable, checksum-only
// updates and alternate keys are forbidden. This is a local owner-controlled
// trust policy, not a key obtained from the artifact server.
func resolveUpdateTrust(pinned, requested, signature string) (string, error) {
	_, err := os.Lstat(pinned)
	if err == nil {
		if requested != "" {
			a, err := filepath.Abs(requested)
			if err != nil {
				return "", err
			}
			b, err := filepath.Abs(pinned)
			if err != nil {
				return "", err
			}
			if a != b {
				return "", errors.New("cannot override provisioned publisher key")
			}
		}
		if signature == "" {
			return "", errors.New("publisher signature required by local update policy")
		}
		return pinned, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if (requested == "") != (signature == "") {
		return "", errors.New("trusted-key and signature must be supplied together")
	}
	return requested, nil
}
