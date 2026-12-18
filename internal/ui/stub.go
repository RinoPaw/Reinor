//go:build !android

package ui

import (
	"context"
	"errors"
)

type Bridge struct{}

func Enabled() bool    { return false }
func (*Bridge) Close() {}
func (*Bridge) Call(context.Context, []byte) ([]byte, []byte, error) {
	return nil, nil, errors.New("UI unavailable on this platform")
}
