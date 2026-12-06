package sys

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
)

// IOErrorText is Rust std::io::Error Display for an error from a socket or
// file operation: an OS error is its libc strerror text and "(os error N)"
// (Go's errno table is libc's text, lowercased), a timeout is ErrorKind
// TimedOut's "timed out", and any other error, a custom one in Rust, is its
// own text.
func IOErrorText(err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		text := errno.Error()
		if text != "" {
			text = strings.ToUpper(text[:1]) + text[1:]
		}
		return fmt.Sprintf("%s (os error %d)", text, int(errno))
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		return "timed out"
	}
	return err.Error()
}
