package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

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
	}{
		{name: "the listing ran out of its deadline", listErr: context.DeadlineExceeded,
			code: "RECONCILIATION_FAILED", message: "Could not execute tmux operation (ETIMEDOUT).", status: 1, restore: true, bound: true},
		{name: "tmux exited with a status", reply: ports.Bounded{ExitCode: 1, Stderr: []byte("no server running")},
			code: "RECONCILIATION_FAILED", message: "Could not execute tmux operation (tmux exit 1).", status: 1, restore: true, bound: true},
		{name: "rows that cannot be read", list: "{server}\t%9\t433\t\n{server}\t%9\t434\t\n",
			code: "RECONCILIATION_FAILED", message: "tmux endpoint snapshot contains conflicting pane evidence.", status: 1, restore: true, bound: true},
		{name: "no tmux client", noTmux: errors.New("fixture: no tmux"),
			code: "RECONCILIATION_FAILED", message: "Could not execute tmux operation.", status: 1, restore: true, bound: true},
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
