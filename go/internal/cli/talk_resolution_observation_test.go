package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// TestTalkResolutionRefusesWhatItCannotObserve pins native target.rs
// resolve_identity (:147-153) as talk preparation runs it for a recipient
// that is not offline (preparation.rs :79-97): its own read is
// current_snapshot (tmux/binding.rs :279-285), where a failed command and
// rows that cannot be read are an endpoint error, so the recipient is refused
// with recipient_failure (:167-196) before the handoff recheck, the caller,
// the delay and anything stored. Go's resolution used the probe of the
// status reads, which answers those without an error, and went on to store
// a request for a recipient it could not observe.
func TestTalkResolutionRefusesWhatItCannotObserve(t *testing.T) {
	_, recipient, _ := requestIdentitiesFixture()
	for _, tc := range []struct {
		name string
		// What the fake tmux answers the scoped listing; {server} stands for
		// the four server fields of a valid row.
		list      string
		listErr   error
		serverPID uint64
		message   string
	}{
		// The shape a user can meet: the server answers, its rows cannot be
		// read, and its process lives, so the status reads were Unknown.
		{"rows without server fields, server process alive", "not a binding row\n", nil, uint64(os.Getpid()),
			"tmux server evidence is empty."},
		{"a pane without a process, server process alive", "{server}\t%7\tnone\t\n", nil, uint64(os.Getpid()),
			"tmux endpoint snapshot contains incomplete pane evidence."},
		// Reached only when the server is lost between the status read and
		// the resolution: the probe would answer Dead without the error.
		{"listing fails, no socket, server process gone", "", errors.New("no server running"), 2147483000,
			"Could not execute tmux operation."},
		{"rows without server fields, server process gone", "not a binding row\n", nil, 2147483000,
			"tmux server evidence is empty."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := core.ServerEvidence{Host: "tmux", ID: "11111111-1111-4111-8111-111111111111",
				Socket: filepath.Join(t.TempDir(), "private.sock"), PID: tc.serverPID, StartTime: "124"}
			binding := core.Binding{ID: "owned-binding", IdentityID: recipient.ID, PaneID: "%7", PanePID: 20,
				PaneIncarnation: new("pane-start"), Server: server, Session: core.BindingSessionState{RuntimeState: "unknown"}}
			var issued []string
			client := tmux.Client{Path: "/fixture/tmux", Process: checkPaneLookupRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				for _, arg := range spec.Args {
					if arg == "list-panes" || arg == "display-message" {
						issued = append(issued, arg)
					}
				}
				fields := fmt.Sprintf("%s\t%s\t%d\t%s", server.Socket, server.ID, server.PID, server.StartTime)
				return ports.Bounded{Stdout: []byte(strings.ReplaceAll(tc.list, "{server}", fields))}, tc.listErr
			})}
			// No store: a refusal reads and writes nothing.
			app := application{tmux: func() (tmux.Client, error) { return client, nil }}
			resolved, _, failure := app.resolveTalkRecipient(t.Context(), home.Root{}, string(recipient.Name), *recipient, &binding)
			want := &output.Failure{Code: "RECONCILIATION_FAILED", Message: tc.message, Status: 1,
				Suggestion: "Restore access to the tmux server at '" + server.Socket + "' and retry this command."}
			if resolved != nil || failure == nil || failure.Code != want.Code || failure.Message != want.Message ||
				failure.Status != want.Status || failure.Suggestion != want.Suggestion {
				t.Fatalf("resolved %+v, failure %+v, want %+v", resolved, failure, want)
			}
			// The commands and count of the probe: one scoped listing.
			if len(issued) != 1 || issued[0] != "list-panes" {
				t.Fatalf("tmux commands = %v, want one list-panes", issued)
			}
		})
	}
}

// Go only: when no tmux client can be built, resolution's read proves
// nothing and is no error. Native has no such state (its host session
// always exists). Talk goes on with the recorded binding and the send-time
// checks decide; an open PORTING line.
func TestTalkResolutionWithoutATmuxClientProvesNothing(t *testing.T) {
	_, recipient, _ := requestIdentitiesFixture()
	binding := core.Binding{ID: "owned-binding", IdentityID: recipient.ID, PaneID: "%7", PanePID: 20,
		PaneIncarnation: new("pane-start"), Session: core.BindingSessionState{RuntimeState: "unknown"},
		Server: core.ServerEvidence{Host: "tmux", Socket: "/private/tmp/go-talk-fixture.sock", ID: "server", PID: 10, StartTime: "start"}}
	app := application{tmux: func() (tmux.Client, error) { return tmux.Client{}, errors.New("no tmux") }}
	resolved, _, failure := app.resolveTalkRecipient(t.Context(), home.Root{}, string(recipient.Name), *recipient, &binding)
	if failure != nil || resolved == nil || resolved.ID != binding.ID {
		t.Fatalf("resolved %+v, failure %+v", resolved, failure)
	}
}
