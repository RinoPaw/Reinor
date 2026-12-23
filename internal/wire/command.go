package wire

import (
	"errors"
	"strings"
	"unicode/utf8"
)

// MaxCommandBytes counts native shell text after optional transport decoding.
const MaxCommandBytes = 64 << 10

func ValidateCommand(command string) error {
	if len(command) > MaxCommandBytes {
		return errors.New("command exceeds 65536 UTF-8 bytes after decoding")
	}
	if command == "" || !utf8.ValidString(command) || strings.IndexByte(command, 0) >= 0 {
		return errors.New("invalid command")
	}
	return nil
}
