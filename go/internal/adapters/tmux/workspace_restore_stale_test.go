package tmux

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Native tmux/workspace_restore/tests.rs:447
// stale_socket_requires_kernel_refusal_and_leaves_live_and_closed_inodes_untouched:
// a socket is stale only when the kernel refuses the connection inside the
// deadline. A listening socket, a spent deadline, a missing path and a file
// that is no socket are not stale, and the inode is never touched.
func TestWorkspaceRestoreStaleSocketNeedsAKernelRefusalInsideTheDeadline(t *testing.T) {
	dir, err := os.MkdirTemp("", "tmt-stale-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "s")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	// The closed socket's inode stays, as a dead tmux server leaves it.
	listener.SetUnlinkOnClose(false)
	closed := false
	t.Cleanup(func() {
		if !closed {
			_ = listener.Close()
		}
	})
	before, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	same := func(what string) {
		t.Helper()
		after, err := os.Lstat(path)
		if err != nil || !os.SameFile(before, after) {
			t.Fatalf("%s: the socket's inode was touched: %v", what, err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if staleRestoreSocket(ctx, path) {
		t.Error("a listening socket is stale")
	}
	same("a listening socket")
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	closed = true
	same("the close")
	spent, stop := context.WithCancel(t.Context())
	stop()
	if staleRestoreSocket(spent, path) {
		t.Error("a refused socket is stale after the deadline is spent")
	}
	if !staleRestoreSocket(ctx, path) {
		t.Error("a socket nobody listens on is not stale")
	}
	same("a refused socket")
	if staleRestoreSocket(ctx, filepath.Join(dir, "missing")) {
		t.Error("a missing path is stale")
	}
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if staleRestoreSocket(ctx, file) {
		t.Error("a regular file is stale")
	}
	// The kernel's answer alone, without the kind check in front of it: a
	// path that is not there is not refused. A regular file has no such
	// row: Linux answers a connect to it with ECONNREFUSED (macOS with
	// ENOTSOCK), so there the kind check above is its only guard.
	if staleSocket(ctx, filepath.Join(dir, "missing")) {
		t.Error("a missing path counts as a kernel refusal")
	}
}
