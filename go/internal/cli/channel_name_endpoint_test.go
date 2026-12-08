package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// channel names an enrollment through native target::resolve
// (channel_command.rs :118), the same call as check. For a name bound on
// tmux that is resolve_identity (target.rs :135-168): the server's
// current_snapshot, whose error is recipient_failure (:171-197), the
// TmuxError's own Display with the server to restore; a snapshot that
// answers is reconciled. No sentence of Go's stands in for a tmux error.
func TestChannelByNameReportsATmuxErrorAsNative(t *testing.T) {
	for _, tc := range []struct {
		name    string
		list    string
		reply   ports.Bounded
		listErr error
		noTmux  error
		code    string
		message string
		status  int
		restore bool
		bound   bool
		// denied puts a real socket that refuses this user at the recorded
		// path and has tmux say it could not connect to it.
		denied bool
	}{
		{name: "the listing ran out of its deadline", listErr: context.DeadlineExceeded,
			code: "RECONCILIATION_FAILED", message: "Could not execute tmux operation (ETIMEDOUT).", status: 1, restore: true, bound: true},
		{name: "tmux exited with a status", reply: ports.Bounded{ExitCode: 1, Stderr: []byte("no server running")},
			code: "RECONCILIATION_FAILED", message: "Could not execute tmux operation (tmux exit 1).", status: 1, restore: true, bound: true},
		{name: "rows that cannot be read", list: "{server}\t%9\t433\t\n{server}\t%9\t434\t\n",
			code: "RECONCILIATION_FAILED", message: "tmux endpoint snapshot contains conflicting pane evidence.", status: 1, restore: true, bound: true},
		{name: "no tmux client", noTmux: errors.New("fixture: no tmux"),
			code: "RECONCILIATION_FAILED", message: "Could not execute tmux operation.", status: 1, restore: true, bound: true},
		// Native recipient_failure (target.rs :171-197): a denied socket is
		// its own document, with no server to restore.
		{name: "the socket refuses this user", denied: true,
			code: "TMUX_PERMISSION_DENIED", message: "TMT cannot access the tmux socket. An agent sandbox may be blocking it: rerun this same command with the provider's escalation, or allow the socket. No pane input occurred.", status: 1, bound: true},
		// The control: a snapshot that answers without the pane is the loss.
		{name: "the pane is gone", list: "",
			code: "NAME_NOT_FOUND", message: "Identity 'worker' is not active.", status: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			world := t.TempDir()
			store, err := storage.Open(ctx, storagetest.Seed(t, filepath.Join(world, "state")))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			server := core.ServerEvidence{Host: "tmux", ID: "11111111-1111-4111-8111-111111111111",
				Socket: filepath.Join(world, "private.sock"), PID: 432, StartTime: "124"}
			if tc.denied {
				// A socket address has a short limit, so this one lives in
				// its own short directory, removed entry by entry.
				short, err := os.MkdirTemp("/tmp", "tmt-denied-")
				if err != nil {
					t.Fatal(err)
				}
				server.Socket = filepath.Join(short, "s")
				listener, err := net.Listen("unix", server.Socket)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					_ = listener.Close()
					_ = os.Remove(server.Socket)
					_ = os.Remove(short)
				})
				if err := os.Chmod(server.Socket, 0); err != nil {
					t.Fatal(err)
				}
				tc.reply = ports.Bounded{ExitCode: 1, Stderr: []byte("error connecting to " + server.Socket + " (Permission denied)\n")}
			}
			member := core.Identity{ID: "33333333-3333-4333-8333-333333333333", Name: "worker", CanonicalName: "worker", Lifetime: core.LifetimeSaved}
			start := "fixture-start"
			binding := core.Binding{ID: "44444444-4444-4444-8444-444444444444", IdentityID: member.ID, Server: server,
				PaneID: "%9", PanePID: 433, PaneIncarnation: &start}
			reservation := core.BindingReservation{Target: binding,
				Publisher: core.ProcessIncarnation{PID: binding.PanePID, StartIdentity: start}, CreatedAtMs: 100, ExpiresAtMs: 1000}
			for _, write := range []func(ports.StoreTx) error{
				func(tx ports.StoreTx) error { return tx.Identities().Insert(member, 100) },
				func(tx ports.StoreTx) error {
					if ok, err := tx.Bindings().Reserve(reservation, nil); err != nil || !ok {
						return fmt.Errorf("reserve the fixture binding: %t, %v", ok, err)
					}
					return nil
				},
				func(tx ports.StoreTx) error {
					if bound, err := tx.Bindings().Activate(reservation, nil, 101); err != nil || bound == nil {
						return fmt.Errorf("activate the fixture binding: %v", err)
					}
					return nil
				},
			} {
				if err := store.Write(ctx, write); err != nil {
					t.Fatal(err)
				}
			}
			client := tmux.Client{Path: "/fixture/tmux", Process: checkPaneLookupRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				if len(spec.Args) < 4 || spec.Args[1] != "-S" || spec.Args[2] != server.Socket {
					t.Fatalf("unexpected host command: %v", spec.Args)
				}
				fields := fmt.Sprintf("%s\t%s\t%d\t%s", server.Socket, server.ID, server.PID, server.StartTime)
				switch spec.Args[3] {
				case "list-panes":
					if tc.listErr != nil || tc.reply.ExitCode != 0 {
						return tc.reply, tc.listErr
					}
					return ports.Bounded{Stdout: []byte(strings.ReplaceAll(tc.list, "{server}", fields))}, nil
				case "display-message":
					return ports.Bounded{Stdout: []byte(fields + "\n")}, nil
				default:
					t.Fatalf("channel attempted a host effect: %v", spec.Args)
					return ports.Bounded{}, nil
				}
			})}
			app := application{store: store, tmux: func() (tmux.Client, error) { return client, tc.noTmux }}
			got, failure := app.channelTargetBinding(ctx, home.Root{Dir: filepath.Join(world, "state")}, "worker")
			if failure == nil || failure.Code != tc.code || failure.Message != tc.message || failure.Status != tc.status {
				t.Fatalf("channel = %q, %+v; want %s %q exit %d", got, failure, tc.code, tc.message, tc.status)
			}
			wantSuggestion := ""
			if tc.restore {
				wantSuggestion = "Restore access to the tmux server at '" + server.Socket + "' and retry this command."
			}
			if failure.Suggestion != wantSuggestion && tc.status == 1 {
				t.Errorf("suggestion = %q, want %q", failure.Suggestion, wantSuggestion)
			}
			var stored *core.Binding
			if err := store.Read(ctx, func(tx ports.StoreTx) error {
				var err error
				stored, err = tx.Bindings().FindByIdentity(member.ID)
				return err
			}); err != nil || (stored != nil) != tc.bound {
				t.Errorf("the binding after the refusal: %+v, %v; want bound %t", stored, err, tc.bound)
			}
		})
	}
}

// A pane target is native target.rs resolve's pane branch (:95-113), for
// channel as for check: a failed lookup of the pane is endpoint_failure,
// the TmuxError's own Display with no suggestion, and a lookup tmux
// answered without the pane is PANE_NOT_FOUND. The lookup's errors are
// classified once, by the function check uses.
func TestChannelByPaneReportsATmuxLookupErrorAsCheckDoes(t *testing.T) {
	for _, tc := range []struct {
		name    string
		reply   ports.Bounded
		err     error
		code    string
		message string
		status  int
	}{
		{name: "the lookup ran out of its deadline", err: context.DeadlineExceeded,
			code: "RECONCILIATION_FAILED", message: "Could not execute tmux operation (ETIMEDOUT).", status: 1},
		{name: "the lookup timed out and cleanup was unconfirmed",
			err: errors.Join(context.DeadlineExceeded, process.ErrChildCleanupUnconfirmed), status: 1,
			code: "RECONCILIATION_FAILED", message: "Could not execute tmux operation (ETIMEDOUT) (cleanup failed)."},
		{name: "the lookup's output passed its bound", reply: ports.Bounded{Truncated: true}, err: process.ErrOutputLimit,
			code: "RECONCILIATION_FAILED", message: "Could not execute tmux operation (ENOBUFS).", status: 1},
		{name: "tmux is not there to run", err: errors.Join(process.ErrChildNotStarted, os.ErrNotExist),
			code: "RECONCILIATION_FAILED", message: "Could not execute tmux operation (ENOENT).", status: 1},
		{name: "tmux answered without the pane", reply: ports.Bounded{ExitCode: 1},
			code: "PANE_NOT_FOUND", message: "Pane target '%4' was not found.", status: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := tmux.Client{Path: "/fixture/tmux", Process: checkPaneLookupRunner(
				func(context.Context, ports.ProcessSpec) (ports.Bounded, error) { return tc.reply, tc.err })}
			app := application{tmux: func() (tmux.Client, error) { return client, nil },
				caller: callerSelector{lookup: func(string) (string, bool) { return "", false }}}
			got, failure := app.channelPaneBinding(t.Context(), nil, "%4")
			if failure == nil || failure.Code != tc.code || failure.Message != tc.message || failure.Status != tc.status || failure.Suggestion != "" {
				t.Fatalf("channel = %q, %+v; want %s %q exit %d and no suggestion", got, failure, tc.code, tc.message, tc.status)
			}
		})
	}
}
