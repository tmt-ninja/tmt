package cli

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// A failed observation of a built-in member prints the host error's own
// text (native host.rs HostError Display :418-437). Resolved by name it is
// recipient_failure, with the server to restore (target.rs :171-197); for a
// pane target it is binding_failure, with no suggestion. An error that
// carries no cause of the host's keeps Go's sentence.
func TestBuiltInEndpointFailureIsTheHostErrorsText(t *testing.T) {
	server := core.ServerEvidence{Host: "pty", Socket: "/private/tmp/world/pty/pty_1.sock"}
	restore := "Restore access to the pty server at '/private/tmp/world/pty/pty_1.sock' and retry this command."
	goOnly := &output.Failure{Code: "RECONCILIATION_FAILED", Status: 1, Message: "Could not verify the recipient's built-in terminal endpoint."}
	for _, tc := range []struct {
		name   string
		err    error
		server *core.ServerEvidence
		want   output.Failure
	}{
		{"a reason, by name", &pty.HostFailure{Reason: "the supervisor incarnation changed"}, &server,
			output.Failure{Code: "RECONCILIATION_FAILED", Status: 1, Message: "Host driver pty: the supervisor incarnation changed.", Suggestion: restore}},
		{"a reason, pane target", &pty.HostFailure{Reason: "a relaunched launcher has not bound yet"}, nil,
			output.Failure{Code: "RECONCILIATION_FAILED", Status: 1, Message: "Host driver pty: a relaunched launcher has not bound yet."}},
		{"the connection, by name", &pty.HostFailure{IO: context.DeadlineExceeded}, &server,
			output.Failure{Code: "RECONCILIATION_FAILED", Status: 1, Message: "Built-in host: timed out", Suggestion: restore}},
		{"a failed process read", &pty.HostFailure{Process: &process.CommandFailure{Kind: "Timeout"}}, nil,
			output.Failure{Code: "RECONCILIATION_FAILED", Status: 1, Message: "External command failed: Timeout"}},
		{"no cause of the host's", pty.ErrTerminalUnverified, &server, *goOnly},
		{"another error", errors.New("fixture"), nil, *goOnly},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := builtInEndpointFailure(tc.err, tc.server, goOnly)
			if got == nil || got.Code != tc.want.Code || got.Status != tc.want.Status || got.Message != tc.want.Message || got.Suggestion != tc.want.Suggestion {
				t.Fatalf("failure = %+v (suggestion %q), want %+v", got, got.Suggestion, tc.want)
			}
		})
	}
}

func TestTalkBeforeRestore(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	dir := filepath.Join(root.Dir, "pty")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "p.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	listener.SetUnlinkOnClose(false)
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(socket, 0600); err != nil {
		t.Fatal(err)
	}
	bound := &core.Binding{ID: "binding", PaneID: "p", PanePID: 1, Server: core.ServerEvidence{Host: "pty", ID: "supervisor", PID: 1, Socket: socket}}
	active, contested, failed := application{}.resolveTalkRecipient(t.Context(), root, "worker", core.Identity{Name: "worker", Lifetime: core.LifetimeSaved}, bound)
	if active != nil || contested != nil || failed == nil || failed.Code != "RECONCILIATION_FAILED" || !strings.Contains(failed.Message, flavor.Binary+" workspace restore") || !strings.Contains(failed.Message, "Nothing was sent") || strings.Contains(failed.Message, "os error") {
		t.Fatalf("before restore: %+v", failed)
	}
}
