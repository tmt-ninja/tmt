package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// clearOnlyHost answers the one call a committed removal makes of its host.
type clearOnlyHost struct {
	bindingHost
	err   error
	asked *int
}

func (h clearOnlyHost) ClearBinding(context.Context, core.Binding, core.Identity) (bool, error) {
	*h.asked++
	return false, h.err
}

// After the removal or the unbind has committed, native clears the marker
// and keeps the clear's error only where its endpoint says the cleanup
// failed (binding/operations.rs end_captured_binding :1252-1265;
// host.rs HostError::cleanup_failed :362-374): a tmux or process error whose
// child cleanup was not confirmed. A built-in host's Pty or Evidence error,
// a driver's refusal and any other failure are not errors of the command:
// it reports what it did, and rm goes on to close the member's kept
// terminal. Go answered CLEANUP_ERROR for every one of them, and rm then
// returned before it asked the supervisor to close (#7400).
func TestAFailedMarkerClearAfterTheCommitIsNativesCleanupClass(t *testing.T) {
	unconfirmed := errors.Join(context.DeadlineExceeded, process.ErrChildCleanupUnconfirmed)
	for _, tc := range []struct {
		name    string
		host    string
		err     error
		cleanup bool
	}{
		{"tmux, a plain failure", "tmux", errors.New("fixture: the clear failed"), false},
		{"tmux, a spent deadline with the child reaped", "tmux", context.DeadlineExceeded, false},
		{"tmux, the child's cleanup not confirmed", "tmux", unconfirmed, true},
		// The built-in member's supervisor is not there: pty.ClearMemberBinding
		// fails with the unverified terminal (HostError::Pty or Evidence).
		{"built-in host, the supervisor cannot be reached", "pty", nil, false},
	} {
		for _, command := range []string{"rm", "unbind"} {
			if command == "unbind" && tc.host == "pty" {
				// unbind takes its clear from the caller's host; the
				// built-in arm is retireIdentity's own.
				continue
			}
			t.Run(command+", "+tc.name, func(t *testing.T) {
				ctx := t.Context()
				world := t.TempDir()
				root := home.Root{Dir: filepath.Join(world, "state")}
				store, err := storage.Open(ctx, storagetest.Seed(t, root.Dir))
				if err != nil {
					t.Fatal(err)
				}
				defer store.Close()
				server := core.ServerEvidence{Host: tc.host, ID: "11111111-1111-4111-8111-111111111111",
					Socket: filepath.Join(world, "private.sock"), PID: 432, StartTime: "124"}
				pane := "%9"
				if tc.host == "pty" {
					pane = "pty_0123456789abcdef0123456789abcdef"
					server.Socket = filepath.Join(root.Dir, "pty", pane+".sock")
				}
				member := core.Identity{ID: "33333333-3333-4333-8333-333333333333", Name: "worker", CanonicalName: "worker", Lifetime: core.LifetimeSaved}
				start := "fixture-start"
				binding := core.Binding{ID: "44444444-4444-4444-8444-444444444444", IdentityID: member.ID, Server: server,
					PaneID: pane, PanePID: 433, PaneIncarnation: &start}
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
				var stored core.Binding
				if err := store.Read(ctx, func(tx ports.StoreTx) error {
					identity, err := tx.Identities().FindByID(member.ID)
					if err != nil || identity == nil {
						return fmt.Errorf("read the fixture identity: %v", err)
					}
					found, err := tx.Bindings().FindByIdentity(member.ID)
					if err != nil || found == nil {
						return fmt.Errorf("read the fixture binding: %v", err)
					}
					member, stored = *identity, *found
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				asked := 0
				cli := bindingCLI{store: store, root: root, host: clearOnlyHost{err: tc.err, asked: &asked}, now: func() uint64 { return 200 }}
				var failure *output.Failure
				switch command {
				case "rm":
					if err := cli.retireIdentity(ctx, member, &stored, true); err != nil && !errors.As(err, &failure) {
						t.Fatalf("retire = %v, not a command failure", err)
					}
				case "unbind":
					marker := stored.Marker(member)
					probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: stored.Server, Panes: []core.PaneObservation{{
						ID: stored.PaneID, PID: stored.PanePID, Incarnation: &start, Marker: &marker,
					}}}
					report := cli.unbindProbed(ctx, ports.PaneRef{Server: stored.Server.Socket, PaneID: stored.PaneID}, probe, cli.clearMarker)
					failure, _ = report.(*output.Failure)
				}
				if tc.host == "tmux" && asked != 1 {
					t.Errorf("the marker clear was asked %d times, want once", asked)
				}
				switch {
				case tc.cleanup && (failure == nil || failure.Code != "CLEANUP_ERROR" || failure.Status != 1):
					t.Fatalf("%s = %+v, want CLEANUP_ERROR", command, failure)
				case !tc.cleanup && failure != nil:
					t.Fatalf("%s = %s %q, want it done: the committed change is not undone by a failed clear", command, failure.Code, failure.Message)
				}
				// The change itself committed in every row.
				if err := store.Read(ctx, func(tx ports.StoreTx) error {
					left, err := tx.Bindings().FindByIdentity(member.ID)
					if err != nil || left != nil {
						return fmt.Errorf("the binding after %s: %+v, %v", command, left, err)
					}
					return nil
				}); err != nil {
					t.Error(err)
				}
			})
		}
	}
}
