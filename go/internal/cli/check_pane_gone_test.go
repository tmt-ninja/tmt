package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// TestCheckOfAMemberWhosePaneIsGoneReconcilesLikeNative pins native
// target.rs resolve_identity for a name bound on tmux (binding/observation.rs
// current_identity_presence :277-325, reconcile :124-159): a scoped listing
// that answers without the pane detaches the binding, or retires a temporary
// identity, and the name is then not found; so does a listed pane that is
// another process or carries no marker of the binding. Anything short of that proof
// writes nothing and stays the endpoint failure: rows that cannot be read
// (also when the recorded server process is gone: native has no death probe
// on this path), a server that does not answer, and a row that changed
// while the server was observed.
func TestCheckOfAMemberWhosePaneIsGoneReconcilesLikeNative(t *testing.T) {
	const endpoint = "Could not verify the recipient's tmux endpoint."
	for _, tc := range []struct {
		name     string
		lifetime core.Lifetime
		// What the fake tmux answers: the scoped list, then the server read.
		list      string
		listErr   error
		serverPID uint64
		changed   bool
		// restarted: the server answering on the socket is another process.
		restarted bool
		// socket: a file stands at the recorded socket path, so a failed
		// listing is not the proof of a server that is gone.
		socket bool
		// restore: the failure suggests restoring access to the server.
		restore bool
		// writeFails: the store refuses the reconciliation write.
		writeFails bool
		// listed: the listing answers with this pane.
		listed  *core.PaneObservation
		code    string
		message string
		status  int
		// The stored outcome.
		present, bound bool
	}{
		{name: "pane absent, saved name", lifetime: core.LifetimeSaved,
			code: "NAME_NOT_FOUND", message: "Identity 'worker' is not active.", status: 3, present: true},
		{name: "pane absent, temporary name", lifetime: core.LifetimeTemporary,
			code: "NAME_NOT_FOUND", message: "Identity 'worker' was not found.", status: 3},
		// Another server incarnation on the recorded socket is a loss too
		// (evaluate_binding :46-50).
		{name: "another server on the socket", lifetime: core.LifetimeTemporary, restarted: true,
			code: "NAME_NOT_FOUND", message: "Identity 'worker' was not found.", status: 3},
		// A reconciliation that cannot be written is not a failed read of
		// the name (binding_error.rs binding_failure), and nothing is read
		// from the pane.
		{name: "pane absent, write refused", lifetime: core.LifetimeTemporary, writeFails: true,
			code: "RECONCILIATION_FAILED", message: "Could not update identity state. Cause: fixture: the store refused the write.", status: 1, present: true, bound: true},
		// The pane is listed but is no longer the bound one: another process,
		// or no marker of this binding.
		{name: "listed pane is another process", lifetime: core.LifetimeSaved, listed: &core.PaneObservation{ID: "%9", PID: 999},
			code: "NAME_NOT_FOUND", message: "Identity 'worker' is not active.", status: 3, present: true},
		{name: "listed pane has no marker", lifetime: core.LifetimeTemporary, listed: &core.PaneObservation{ID: "%9", PID: 433},
			// A missing marker proves no end, so the binding stays (#8844).
			code: "NAME_NOT_FOUND", message: "Identity 'worker' is not active.", status: 3, present: true, bound: true},
		// Rows that cannot be read. Native parse_snapshot (tmux/evidence.rs
		// server :71-97, rows :105-160) refuses with a sentence of its own,
		// whatever became of the recorded server process, and
		// recipient_failure prints it with the suggestion. {server} stands
		// for the four server fields of a valid row.
		{name: "no server fields, server process alive", lifetime: core.LifetimeTemporary, list: "not a binding row\n",
			serverPID: uint64(os.Getpid()),
			code:      "RECONCILIATION_FAILED", message: "tmux server evidence is empty.", status: 1, restore: true,
			present: true, bound: true},
		{name: "no server fields, server process gone", lifetime: core.LifetimeTemporary, list: "not a binding row\n",
			serverPID: 2147483000,
			code:      "RECONCILIATION_FAILED", message: "tmux server evidence is empty.", status: 1, restore: true,
			present: true, bound: true},
		{name: "a row short of its fields", lifetime: core.LifetimeTemporary, list: "{server}\t%9\n",
			serverPID: uint64(os.Getpid()),
			code:      "RECONCILIATION_FAILED", message: "tmux endpoint snapshot contains inconsistent server evidence.", status: 1,
			restore: true, present: true, bound: true},
		{name: "rows that disagree on the server", lifetime: core.LifetimeTemporary,
			list:      "{server}\t%9\t433\t\n{server}0\t%9\t433\t\n",
			serverPID: uint64(os.Getpid()),
			code:      "RECONCILIATION_FAILED", message: "tmux endpoint snapshot contains inconsistent server evidence.", status: 1,
			restore: true, present: true, bound: true},
		{name: "a pane without a process", lifetime: core.LifetimeTemporary, list: "{server}\t%9\tnone\t\n",
			serverPID: 2147483000,
			code:      "RECONCILIATION_FAILED", message: "tmux endpoint snapshot contains incomplete pane evidence.", status: 1,
			restore: true, present: true, bound: true},
		{name: "one pane listed as two processes", lifetime: core.LifetimeTemporary,
			list:      "{server}\t%9\t433\t\n{server}\t%9\t434\t\n",
			serverPID: uint64(os.Getpid()),
			code:      "RECONCILIATION_FAILED", message: "tmux endpoint snapshot contains conflicting pane evidence.", status: 1,
			restore: true, present: true, bound: true},
		// Go only: a server start that is not a number
		// is refused by Go's parser and taken by native's (evidence.rs :79-83
		// asks only that it is not empty), so there is no native sentence.
		{name: "a server start that is not a number", lifetime: core.LifetimeTemporary,
			list:      "{socket}\t11111111-1111-4111-8111-111111111111\t{pid}\tboot-7\t%9\t433\t\n",
			serverPID: uint64(os.Getpid()),
			code:      "RECONCILIATION_FAILED", message: endpoint, status: 1, present: true, bound: true},
		// Go only: a valid row for a pane outside the
		// scope is refused by Go's parser and has no native sentence (native
		// accepts the row), so check keeps its own sentence.
		{name: "a row outside the scope", lifetime: core.LifetimeTemporary, list: "{server}\t%77\t433\t\n",
			serverPID: uint64(os.Getpid()),
			code:      "RECONCILIATION_FAILED", message: endpoint, status: 1, present: true, bound: true},
		// A listing that fails with no socket at the recorded path. Native
		// current_identity_presence :308-311 takes current_snapshot
		// (tmux/binding.rs :279-285, tmux/mod.rs observe_snapshot :548-570),
		// whose failed command is an endpoint error on every platform, with
		// no look at the recorded server process: recipient_failure
		// (target.rs :167-196). Each row names its server process, because a
		// fixed PID is a live process on one runner and none on another.
		{name: "server unreachable, server process alive", lifetime: core.LifetimeTemporary,
			listErr: errors.New("no server running"), serverPID: uint64(os.Getpid()),
			code: "RECONCILIATION_FAILED", message: "Could not execute tmux operation.", status: 1, restore: true,
			present: true, bound: true},
		{name: "server unreachable, server process gone", lifetime: core.LifetimeTemporary,
			listErr: errors.New("no server running"), serverPID: 2147483000,
			code: "RECONCILIATION_FAILED", message: "Could not execute tmux operation.", status: 1, restore: true,
			present: true, bound: true},
		{name: "listing timed out, no socket, server process gone", lifetime: core.LifetimeTemporary,
			listErr: context.DeadlineExceeded, serverPID: 2147483000,
			code: "RECONCILIATION_FAILED", message: "Could not execute tmux operation (ETIMEDOUT).", status: 1, restore: true,
			present: true, bound: true},
		// A listing that fails while the socket is still there is an endpoint
		// error: native recipient_failure (target.rs :167-196) keeps the
		// command's own text and names the server to restore.
		{name: "listing timed out, socket present", lifetime: core.LifetimeTemporary, listErr: context.DeadlineExceeded, socket: true,
			code: "RECONCILIATION_FAILED", message: "Could not execute tmux operation (ETIMEDOUT).", status: 1, restore: true,
			present: true, bound: true},
		// A command failure with no cause the diagnostic names.
		{name: "listing failed for another reason, socket present", lifetime: core.LifetimeTemporary,
			listErr: errors.New("no server running"), socket: true,
			code: "RECONCILIATION_FAILED", message: "Could not execute tmux operation.", status: 1, restore: true, present: true, bound: true},
		{name: "row changed during the observation", lifetime: core.LifetimeTemporary, changed: true,
			code: "NAME_NOT_FOUND", message: "Identity 'worker' is not active.", status: 3, present: true, bound: true},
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
			if tc.serverPID != 0 {
				server.PID = tc.serverPID
			}
			if tc.socket {
				if err := os.WriteFile(server.Socket, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			member := core.Identity{ID: "33333333-3333-4333-8333-333333333333", Name: "worker", CanonicalName: "worker", Lifetime: tc.lifetime}
			start := "fixture-start"
			bind := func(id core.BindingID, pane string, at uint64) core.Binding {
				t.Helper()
				binding := core.Binding{ID: id, IdentityID: member.ID, Server: server, PaneID: pane, PanePID: 433, PaneIncarnation: &start}
				reservation := core.BindingReservation{Target: binding,
					Publisher: core.ProcessIncarnation{PID: binding.PanePID, StartIdentity: start}, CreatedAtMs: at, ExpiresAtMs: at + 900}
				if err := store.Write(ctx, func(tx ports.StoreTx) error {
					if ok, err := tx.Bindings().Reserve(reservation, nil); err != nil || !ok {
						return fmt.Errorf("reserve the fixture binding: %t, %v", ok, err)
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				if err := store.Write(ctx, func(tx ports.StoreTx) error {
					if bound, err := tx.Bindings().Activate(reservation, nil, at+1); err != nil || bound == nil {
						return fmt.Errorf("activate the fixture binding: %v", err)
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				return binding
			}
			if err := store.Write(ctx, func(tx ports.StoreTx) error { return tx.Identities().Insert(member, 100) }); err != nil {
				t.Fatal(err)
			}
			bind("44444444-4444-4444-8444-444444444444", "%9", 100)
			// The rows as check reads them before it observes the host.
			var binding core.Binding
			if err := store.Read(ctx, func(tx ports.StoreTx) error {
				identity, err := tx.Identities().FindByID(member.ID)
				if err != nil || identity == nil {
					return fmt.Errorf("read the fixture identity: %v", err)
				}
				stored, err := tx.Bindings().FindByIdentity(member.ID)
				if err != nil || stored == nil {
					return fmt.Errorf("read the fixture binding: %v", err)
				}
				member, binding = *identity, *stored
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			lists := 0
			var issued []string
			client := tmux.Client{Path: "/fixture/tmux", Process: checkPaneLookupRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				if len(spec.Args) < 4 || spec.Args[1] != "-S" || spec.Args[2] != server.Socket {
					t.Fatalf("unexpected host command: %v", spec.Args)
				}
				issued = append(issued, spec.Args[3])
				switch spec.Args[3] {
				case "list-panes":
					lists++
					if scoped := slices.Contains(spec.Args, "-f") && strings.Contains(strings.Join(spec.Args, " "), binding.PaneID); scoped != (lists == 1) {
						t.Fatalf("list %d is scoped to %s: %t: %v", lists, binding.PaneID, scoped, spec.Args)
					}
					if lists == 1 && tc.changed {
						// Another command changed the row while this one
						// observed the server.
						next, err := core.ValidateName("renamed")
						if err != nil {
							t.Fatal(err)
						}
						if err := store.Write(ctx, func(tx ports.StoreTx) error {
							_, err := tx.Identities().Rename(member, next, 200)
							return err
						}); err != nil {
							t.Fatal(err)
						}
					}
					fields := fmt.Sprintf("%s\t%s\t%d\t%s", server.Socket, server.ID, server.PID, server.StartTime)
					listed := strings.NewReplacer("{server}", fields, "{socket}", server.Socket,
						"{pid}", fmt.Sprint(server.PID)).Replace(tc.list)
					return ports.Bounded{Stdout: []byte(listed)}, tc.listErr
				case "display-message":
					start := server.StartTime
					if tc.restarted {
						start = "125"
					}
					text := fmt.Sprintf("%s\t%s\t%d\t%s\n", server.Socket, server.ID, server.PID, start)
					return ports.Bounded{Stdout: []byte(text)}, nil
				default:
					t.Fatalf("a refused check attempted a host effect: %v", spec.Args)
					return ports.Bounded{}, nil
				}
			})}
			app := application{store: store, tmux: func() (tmux.Client, error) { return client, nil },
				caller: callerSelector{probe: client.ProbeBinding}}
			if tc.writeFails {
				app.store = refusedWrites{store}
			}
			if tc.listed != nil {
				// Without a tmux client the selector's pane probe stands in.
				app.tmux = nil
				app.caller.probe = func(context.Context, ports.PaneRef) (core.EndpointProbe, error) {
					return core.EndpointProbe{State: core.EndpointProbeLive, Server: server, Panes: []core.PaneObservation{*tc.listed}}, nil
				}
			}
			report := app.checkTmuxMember(ctx, home.Root{}, "worker", member, binding, 2, nil, nil)
			failure, ok := report.(*output.Failure)
			if !ok || failure.Code != tc.code || failure.Message != tc.message || failure.Status != tc.status {
				var out, diagnostic bytes.Buffer
				publish(&out, &diagnostic, report, true)
				t.Fatalf("check = %s%s, want %s %q exit %d", &out, &diagnostic, tc.code, tc.message, tc.status)
			}
			// One scoped list and, for a pane that is not listed, the list
			// without a filter that proves it (#9319) and one read of the server.
			wantIssued := []string{"list-panes", "list-panes", "display-message"}
			switch {
			case tc.listed != nil:
				wantIssued = nil
			case tc.listErr != nil || tc.list != "":
				wantIssued = []string{"list-panes"}
			}
			if !slices.Equal(issued, wantIssued) {
				t.Errorf("tmux commands = %v, want %v", issued, wantIssued)
			}
			wantSuggestion := ""
			if tc.restore {
				wantSuggestion = "Restore access to the tmux server at '" + server.Socket + "' and retry this command."
			}
			if tc.listed != nil && tc.bound {
				wantSuggestion = contestedNextStep(member, binding)
			}
			if failure.Suggestion != wantSuggestion {
				t.Errorf("suggestion = %q, want %q", failure.Suggestion, wantSuggestion)
			}
			if err := store.Read(ctx, func(tx ports.StoreTx) error {
				remaining, err := tx.Identities().FindByID(member.ID)
				if err != nil {
					return err
				}
				bound, err := tx.Bindings().FindByIdentity(member.ID)
				if err != nil {
					return err
				}
				retired, err := tx.Identities().IsRetired(member.ID)
				if err == nil && ((remaining != nil) != tc.present || (bound != nil) != tc.bound || retired == tc.present) {
					t.Errorf("stored identity = %v, binding = %v, retired = %t; want present %t, bound %t", remaining, bound, retired, tc.present, tc.bound)
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// refusedWrites is a store whose writes fail.
type refusedWrites struct{ ports.Store }

func (refusedWrites) Write(context.Context, func(ports.StoreTx) error) error {
	return errors.New("fixture: the store refused the write")
}
