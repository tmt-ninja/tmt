//go:build darwin || linux

package sys

import (
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

func TestShellLifelinePeeksWithoutReadingAndDetectsSocketHalfClose(t *testing.T) {
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	reader := os.NewFile(uintptr(pair[0]), "shell-lifeline")
	peer := os.NewFile(uintptr(pair[1]), "client")
	defer reader.Close()
	defer peer.Close()
	if err := unix.SetNonblock(pair[0], true); err != nil {
		t.Fatal(err)
	}
	if _, err := peer.WriteString("next\n"); err != nil {
		t.Fatal(err)
	}
	if ShellLifelineClosed(reader) {
		t.Fatal("pending request bytes are not a disconnect")
	}
	var data [5]byte
	if got, retry, err := StdioRead(reader, data[:]); err != nil || retry || got != len(data) || string(data[:]) != "next\n" {
		t.Fatalf("peek consumed the queued request: %q, %v", data, err)
	}
	if err := controlFile(peer, func(fd int) error { return unix.Shutdown(fd, unix.SHUT_WR) }); err != nil {
		t.Fatal(err)
	}
	if !ShellLifelineClosed(reader) {
		t.Fatal("socket EOF did not cancel the lifeline")
	}
}
