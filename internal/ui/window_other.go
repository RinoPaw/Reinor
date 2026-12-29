//go:build !windows

package ui

import (
	"context"
	"errors"
)

func Window(context.Context, WindowRequest) ([]byte, []byte, error) {
	return nil, nil, errors.New("Windows required")
}
