package sys

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
	"testing"
)

func TestIOErrorTextIsRustIOErrorDisplay(t *testing.T) {
	missing := &os.PathError{Op: "lstat", Path: "/x", Err: syscall.ENOENT}
	for _, row := range []struct {
		err  error
		want string
	}{
		{missing, "No such file or directory (os error 2)"},
		{fmt.Errorf("dial: %w", syscall.ECONNREFUSED), fmt.Sprintf("Connection refused (os error %d)", int(syscall.ECONNREFUSED))},
		{context.DeadlineExceeded, "timed out"},
		{errors.New("the member path is not a socket"), "the member path is not a socket"},
	} {
		if got := IOErrorText(row.err); got != row.want {
			t.Fatalf("IOErrorText(%v) = %q, want %q", row.err, got, row.want)
		}
	}
}

func TestIOErrorKind(t *testing.T) {
	for _, row := range []struct {
		err  error
		want string
	}{
		{&os.PathError{Op: "open", Path: "/fixture", Err: syscall.ENOENT}, "NotFound"},
		{syscall.EACCES, "PermissionDenied"},
		{syscall.EEXIST, "AlreadyExists"},
		{syscall.EINVAL, "InvalidInput"},
		{fmt.Errorf("wrapped: %w", syscall.ENOTDIR), "NotADirectory"},
		{syscall.EISDIR, "IsADirectory"},
		{syscall.EINTR, "Interrupted"},
		{syscall.ENOSPC, "StorageFull"},
		{syscall.EAGAIN, "WouldBlock"},
		{syscall.ETIMEDOUT, "TimedOut"},
		{context.DeadlineExceeded, "TimedOut"},
		{io.EOF, "UnexpectedEof"},
		{errors.New("unclassified worker failure"), "Other"},
	} {
		if got := IOErrorKind(row.err); got != row.want {
			t.Errorf("IOErrorKind(%v) = %q, want %q", row.err, got, row.want)
		}
	}
}
