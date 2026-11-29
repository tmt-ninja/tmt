//go:build darwin || linux

package pty

import (
	"bufio"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Native pty_supervisor.rs keeps the endpoint and its lock after the program
// exits. A second supervisor may not claim the live member's socket.
func TestMemberSocketAndOwnedChildHaveSeparateLifetimes(t *testing.T) {
	root := shortMemberRoot(t)
	const id = "pty_test"
	member, err := startMemberProcess(t.Context(), root, id, ptyprotocol.Size{Cols: 80, Rows: 24},
		ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", "printf 'ready\\n'; read line; exit 7"}})
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	t.Cleanup(func() {
		if !closed {
			_ = member.close()
		}
	})
	socket := filepath.Join(root.Dir, "pty", id+".sock")
	lock := filepath.Join(root.Dir, "pty", id+".lock")
	assertEndpoint := func() {
		t.Helper()
		if !privateTerminalPath(socket, os.ModeSocket) || !privateTerminalPath(lock, 0) {
			t.Fatal("member socket or lock is not private")
		}
		conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: socket, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		uid, pid, err := sys.UnixPeer(conn)
		if err != nil || uid != uint32(os.Geteuid()) || pid != os.Getpid() {
			t.Fatalf("socket peer = uid %d, pid %d, %v", uid, pid, err)
		}
	}
	assertEndpoint()
	if err := member.master.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(member.master)
	if line, err := reader.ReadString('\n'); err != nil || strings.TrimSpace(line) != "ready" {
		t.Fatalf("owned child readiness = %q, %v", line, err)
	}
	if _, err := member.master.WriteString("done\r"); err != nil {
		t.Fatal(err)
	}
	// The actual supervisor drains terminal output while it waits. Darwin can
	// hold terminal exit while the master's echoed output remains unread.
	if line, err := reader.ReadString('\n'); err != nil || strings.TrimSpace(line) != "done" {
		t.Fatalf("owned child terminal echo = %q, %v", line, err)
	}
	select {
	case <-member.child.exited:
	case <-time.After(3 * time.Second):
		t.Fatal("owned child was not reaped")
	}
	if got := member.child.exit; got != (ptyprotocol.Exit{Kind: ptyprotocol.ExitCode, Value: 7}) || member.child.waitErr != nil {
		t.Fatalf("owned child exit = %+v, %v", got, member.child.waitErr)
	}
	assertEndpoint()
	if replacement, err := openMemberSocket(root, id); replacement != nil || !errors.Is(err, ErrMemberOccupied) {
		t.Fatalf("duplicate member admission = %v, %v", replacement, err)
	}
	assertEndpoint()
	closed = true
	if err := member.close(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{socket, lock} {
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("member entry %s remains after close: %v", path, err)
		}
	}
}

func TestMemberFailedSpawnAndUnexpectedSocketPreserveOwnership(t *testing.T) {
	root := shortMemberRoot(t)
	const id = "pty_test"
	_, err := startMemberProcess(t.Context(), root, id, ptyprotocol.Size{Cols: 80, Rows: 24},
		ports.ProcessSpec{Path: filepath.Join(root.Dir, "absent")})
	if err == nil {
		t.Fatal("missing executable unexpectedly started")
	}
	dir := filepath.Join(root.Dir, "pty")
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("failed spawn left member state: %v, %v", entries, err)
	}
	socket := filepath.Join(dir, id+".sock")
	if err := os.WriteFile(socket, []byte("unowned"), 0600); err != nil {
		t.Fatal(err)
	}
	if opened, err := openMemberSocket(root, id); opened != nil || !errors.Is(err, ErrTerminalUnverified) {
		t.Fatalf("unexpected socket entry was accepted: %v, %v", opened, err)
	}
	if got, err := os.ReadFile(socket); err != nil || string(got) != "unowned" {
		t.Fatalf("unexpected socket entry was modified: %q, %v", got, err)
	}
}

func shortMemberRoot(t *testing.T) home.Root {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "go2-pty-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return home.Root{Dir: dir}
}
