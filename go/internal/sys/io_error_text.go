package sys

import (
	"context"
	"errors"
	"fmt"
	"io"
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

// IOErrorKind returns the Rust ErrorKind names used in detached worker diagnostics.
func IOErrorKind(err error) string {
	kind := "Other"
	switch {
	case errors.Is(err, os.ErrNotExist):
		kind = "NotFound"
	case errors.Is(err, os.ErrPermission):
		kind = "PermissionDenied"
	case errors.Is(err, os.ErrExist):
		kind = "AlreadyExists"
	case errors.Is(err, syscall.EINVAL), errors.Is(err, os.ErrInvalid):
		kind = "InvalidInput"
	case errors.Is(err, syscall.ENOTDIR):
		kind = "NotADirectory"
	case errors.Is(err, syscall.EISDIR):
		kind = "IsADirectory"
	case errors.Is(err, syscall.EINTR), errors.Is(err, context.Canceled):
		kind = "Interrupted"
	case errors.Is(err, syscall.ENOSPC):
		kind = "StorageFull"
	case errors.Is(err, syscall.EAGAIN):
		kind = "WouldBlock"
	case errors.Is(err, syscall.ETIMEDOUT), errors.Is(err, os.ErrDeadlineExceeded), errors.Is(err, context.DeadlineExceeded):
		kind = "TimedOut"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		kind = "UnexpectedEof"
	}
	return kind
}
