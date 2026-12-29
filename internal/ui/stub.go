//go:build !android && !windows

package ui

import (
	"context"
	"errors"
	"github.com/RinoPaw/Reinor/internal/capability"
)

type Bridge struct{ observations }

func (*Bridge) Features(context.Context) []capability.Status { return nil }
func (*Bridge) Close()                                       {}
func (*Bridge) Call(context.Context, []byte) ([]byte, []byte, error) {
	return nil, nil, errors.New("UI unavailable on this platform")
}
