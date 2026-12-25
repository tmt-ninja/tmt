//go:build darwin || linux

package cli

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// A terminal whose supervisor lives but does not answer is not closed, and the
// person who moved the member gets its name and the command that ends it.
func TestAMoveNamesTheOldTerminalThatDidNotClose(t *testing.T) {
	dir, err := os.MkdirTemp("", "tmt-lt-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	const pane = "pty_00000000000000000000000000000001"
	socket := filepath.Join(dir, "pty", pane+".sock")
	if err := os.Mkdir(filepath.Dir(socket), 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			peer, err := listener.Accept()
			if err != nil {
				return
			}
			_ = peer.Close()
		}
	}()
	var told bytes.Buffer
	bindings := bindingCLI{root: home.Root{Dir: dir}, stderr: &told}
	identity := core.Identity{ID: "identity", Name: "Member", CanonicalName: "member"}
	old := core.Binding{ID: "binding", IdentityID: identity.ID, PaneID: pane, PanePID: 1,
		Server: core.ServerEvidence{Host: "pty", ID: "server", Socket: socket, PID: uint64(os.Getpid())}}
	if bindings.closeLeftTerminal(t.Context(), identity, old) {
		t.Fatal("a terminal that did not answer counts as closed")
	}
	want := "Member has moved here, but its old built-in terminal " + pane + " did not close. End it with: kill " + strconv.Itoa(os.Getpid())
	if !strings.Contains(told.String(), want) {
		t.Fatalf("told %q, want %q", told.String(), want)
	}
}
