//go:build darwin || linux

package sys

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// The text of a failed flock is nix's Errno Display, whose descriptions are
// nix's own and the same on macOS and Linux for the errnos flock documents
// (nix 0.31.3 errno.rs desc). EWOULDBLOCK is EAGAIN's number on both.
func TestFlockErrorTextIsNixsErrnoDisplay(t *testing.T) {
	if syscall.EWOULDBLOCK != syscall.EAGAIN {
		t.Fatalf("EWOULDBLOCK is %d and EAGAIN %d on this platform: the table assumes one number", syscall.EWOULDBLOCK, syscall.EAGAIN)
	}
	for _, row := range []struct {
		err  error
		want string
	}{
		{syscall.EAGAIN, "EAGAIN: Try again"},
		{syscall.EWOULDBLOCK, "EAGAIN: Try again"},
		{fmt.Errorf("flock: %w", syscall.EAGAIN), "EAGAIN: Try again"},
		{syscall.EINTR, "EINTR: Interrupted system call"},
		{syscall.EBADF, "EBADF: Bad file number"},
		{syscall.EINVAL, "EINVAL: Invalid argument"},
		{syscall.ENOLCK, "ENOLCK: No record locks available"},
		// Outside the list: the name with Go's own description.
		{syscall.ENOENT, "ENOENT: no such file or directory"},
		{errors.New("not an errno"), "not an errno"},
	} {
		if got := FlockErrorText(row.err); got != row.want {
			t.Errorf("FlockErrorText(%v) = %q, want %q", row.err, got, row.want)
		}
	}
	if got := FlockContentionText(); got != "EAGAIN: Try again" {
		t.Errorf("FlockContentionText() = %q", got)
	}
}

// A held lock is reported without an error, so its text is the contention
// text; this pins that the primitive still reports it that way.
func TestHeldFlockIsContentionWithoutAnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	open := func() *os.File {
		file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = file.Close() })
		return file
	}
	if held, err := TryLockExclusive(open()); err != nil || !held {
		t.Fatalf("first holder: %t, %v", held, err)
	}
	if held, err := TryLockExclusive(open()); err != nil || held {
		t.Fatalf("second holder: %t, %v; want false without an error", held, err)
	}
}
