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

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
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
	identity := core.Identity{ID: "identity", Name: "Member", CanonicalName: "member"}
	old := core.Binding{ID: "binding", IdentityID: identity.ID, PaneID: pane, PanePID: 1,
		Server: core.ServerEvidence{Host: "pty", ID: "server", Socket: socket, PID: uint64(os.Getpid())}}
	supervisor, err := (runtime.Observer{Process: process.Runner{}}).Observe(t.Context(), os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	const open = "Member has moved here, but its old built-in terminal " + pane + " did not close."
	kill := " End it with: kill " + strconv.Itoa(os.Getpid())
	for _, test := range []struct {
		name, start, want string
	}{
		{"the recorded supervisor", supervisor.Incarnation.Start, open + kill},
		{"its number without its start", "", strings.TrimSuffix(open, ".")},
	} {
		t.Run(test.name, func(t *testing.T) {
			var told bytes.Buffer
			old.Server.StartTime = test.start
			bindings := bindingCLI{root: home.Root{Dir: dir}, stderr: &told}
			if bindings.closeLeftTerminal(t.Context(), identity, old) {
				t.Fatal("a terminal that did not answer counts as closed")
			}
			if got := strings.TrimSpace(told.String()); !strings.HasSuffix(got, test.want) {
				t.Fatalf("told %q, want %q", got, test.want)
			}
		})
	}
	// Another program has the number now, so the old supervisor is gone.
	first, err := (runtime.Observer{Process: process.Runner{}}).Observe(t.Context(), 1)
	if err != nil || first.Incarnation.Start == supervisor.Incarnation.Start {
		t.Fatalf("no other process start to compare: %+v, %v", first, err)
	}
	old.Server.StartTime = first.Incarnation.Start
	var told bytes.Buffer
	bindings := bindingCLI{root: home.Root{Dir: dir}, stderr: &told}
	if !bindings.closeLeftTerminal(t.Context(), identity, old) || told.Len() != 0 {
		t.Fatalf("a terminal whose supervisor is gone: told %q", told.String())
	}
}
