//go:build darwin || linux

package cli

import (
	"context"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// moveWorld is one member whose move from tmux to headless is recorded.
func moveWorld(t *testing.T, change func(*core.MemberOperation)) *restartWorker {
	t.Helper()
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	app := systemApplication()
	app.store = store
	worker := &restartWorker{app: app, root: root, operationID: "operation", self: ownNoticeProcess(t.Context()), id: core.IdentityID(talkUUID())}
	operation := &core.MemberOperation{ID: "operation", Kind: core.MemberRestart, State: core.OperationStarting, WhenIdle: true,
		Driver: core.DriverCodex, From: core.DriverCodex, Host: core.HeadlessHost, FromHost: "tmux", Stopped: true}
	change(operation)
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		if err := tx.Identities().Insert(core.Identity{ID: worker.id, Name: "worker", CanonicalName: "worker", Lifetime: core.LifetimeSaved}, 1); err != nil {
			return err
		}
		return writeOperation(tx, worker.id, operation)
	}); err != nil {
		t.Fatal(err)
	}
	return worker
}

// A new place that did not answer may still start its agent. Starting the old
// one again as well would put two agents into one conversation.
func TestAMemberDoesNotGoBackWhileItsNewStartMayStillCome(t *testing.T) {
	worker := moveWorld(t, func(o *core.MemberOperation) { o.Launched, o.Owner = true, ownNoticeProcess(t.Context()) })
	failure := worker.goBack(t.Context(), bindingFailure("LAUNCH_FAILED", "No new agent was started.", 1))
	if !strings.Contains(failure.Message, "may still come") || !strings.HasSuffix(failure.Message, " restart -- worker") {
		t.Fatal(failure.Message)
	}
	if view, err := worker.view(t.Context()); err != nil || view.operation.Back {
		t.Fatalf("it went back: %+v, %v", view, err)
	}
}

// A start takes the move before it launches an agent. A second one, or one
// that comes after the member began to go back, starts nothing.
func TestOneStartTakesAMove(t *testing.T) {
	worker := moveWorld(t, func(o *core.MemberOperation) { o.Launched = true })
	take := func(place string) *output.Failure {
		app := worker.app
		app.operationLaunch = &operationLaunch{place: place}
		return app.takeLaunch(t.Context(), worker.root, invocation{operands: []string{string(worker.id)}, options: map[string]string{"operation": "operation"}})
	}
	for _, id := range []string{"another", ""} {
		var next *core.MemberOperation
		if id != "" {
			next = &core.MemberOperation{ID: id, Kind: core.MemberRestart, State: core.OperationStarting}
		}
		late := moveWorld(t, func(*core.MemberOperation) {})
		if err := late.app.store.Write(t.Context(), func(tx ports.StoreTx) error { return writeOperation(tx, late.id, next) }); err != nil {
			t.Fatal(err)
		}
		app, launched := late.app, false
		app.operationLaunch = &operationLaunch{}
		var refused strings.Builder
		status := app.runMemberLaunch(t.Context(), late.root, invocation{operands: []string{string(late.id)}, headless: true,
			options: map[string]string{"operation": "operation", "host": core.BuiltinHost}}, io.Discard, &refused,
			func(application, context.Context, home.Root, invocation, io.Writer, io.Writer) int {
				launched = true
				return 0
			})
		if launched || status == 0 || !strings.Contains(refused.String(), "No agent was started") {
			t.Fatalf("record %q: launched %t, exit %d, %s", id, launched, status, refused.String())
		}
	}
	if take("pty") == nil {
		t.Fatal("a start for another place took it")
	}
	if failure := take(core.HeadlessHost); failure != nil {
		t.Fatal(failure.Message)
	}
	if take(core.HeadlessHost) == nil {
		t.Fatal("two starts took it")
	}

	worker = moveWorld(t, func(o *core.MemberOperation) { o.Launched = true })
	var back []string
	worker.start = func(_ context.Context, view restartView, _ *core.Binding, _ bool) *output.Failure {
		back = append(back, view.operation.Host)
		if take(core.HeadlessHost) == nil {
			t.Error("a late start took it")
		}
		return bindingFailure("LAUNCH_FAILED", "No.", 1)
	}
	_ = worker.goBack(t.Context(), bindingFailure("LAUNCH_FAILED", "No new agent was started.", 1))
	if !slices.Equal(back, []string{"tmux"}) {
		t.Fatal(back)
	}
}

// A worker can end at any step of a move. The next one goes on from the
// record, and starts nothing that may have been started already.
func TestAMoveGoesOnAfterItsWorkerEnded(t *testing.T) {
	gone := &core.ProcessIncarnation{PID: 1 << 21, StartIdentity: "ps-v1:Sun Nov 29 10:30:00 2026"}
	refused := func() *output.Failure { return bindingFailure("LAUNCH_FAILED", "The place refused it.", 1) }
	for _, tc := range []struct {
		name   string
		change func(*core.MemberOperation)
		alive  bool
		places []string // where a start was asked for, in turn
		state  core.MemberOperationState
	}{
		{"before the stop was recorded", func(o *core.MemberOperation) { o.Stopped, o.Runtime = false, gone }, false,
			[]string{core.HeadlessHost, "tmux"}, core.OperationFailed},
		{"after the stop", func(*core.MemberOperation) {}, false, []string{core.HeadlessHost, "tmux"}, core.OperationFailed},
		{"on the way back", func(o *core.MemberOperation) { o.Host, o.FromHost, o.Back = "tmux", core.HeadlessHost, true }, false,
			[]string{"tmux"}, core.OperationFailed},
		{"before the start was asked for", func(o *core.MemberOperation) { o.Launched = true }, false,
			[]string{core.HeadlessHost, "tmux"}, core.OperationFailed},
		{"before the start back was asked for", func(o *core.MemberOperation) {
			o.Host, o.FromHost, o.Back, o.Launched = "tmux", core.HeadlessHost, true, true
		}, false, []string{"tmux"}, core.OperationFailed},
		{"before the stop", func(o *core.MemberOperation) { o.Stopped = false }, true, nil, core.OperationWaiting},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := moveWorld(t, func(o *core.MemberOperation) {
				tc.change(o)
				o.Worker = gone
				if tc.alive {
					o.Runtime = ownNoticeProcess(t.Context())
				}
			})
			w.was = &core.MemberPlace{Operation: "operation", Host: "tmux", PaneID: "%7", Folder: "/work"}
			if failure := w.keepPlace(t.Context()); failure != nil {
				t.Fatal(failure.Message)
			}
			w.was = nil
			var places []string
			w.start = func(_ context.Context, view restartView, binding *core.Binding, _ bool) *output.Failure {
				if !view.operation.Moves() || w.was == nil || w.was.Folder != "/work" {
					t.Errorf("started without its place: %+v", w.was)
				}
				if now, err := readRestartView(t.Context(), w.app.store, w.id); err != nil || !now.operation.Launched {
					t.Errorf("the start is not on record: %v", err)
				}
				if view.operation.Host == "tmux" && view.operation.Back && (binding == nil || binding.PaneID != "%7") {
					t.Errorf("back to %+v", binding)
				}
				places = append(places, view.operation.Host)
				return refused()
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if tc.alive {
				view, err := w.view(ctx)
				if err != nil {
					t.Fatal(err)
				}
				// Only the first step: the rest is an ordinary restart.
				cancel()
				_ = w.goOn(context.WithoutCancel(ctx), *view)
			} else if failure := w.run(ctx); failure == nil {
				t.Fatal("the refusal is lost")
			} else {
				failure = w.goBack(ctx, failure)
				if err := w.app.failOperation(ctx, w.id, w.operationID, failure.Message); err != nil {
					t.Fatal(err)
				}
				if strings.Contains(failure.Message, "is back") {
					t.Fatal("it says that the member is back: " + failure.Message)
				}
			}
			view, err := readRestartView(t.Context(), w.app.store, w.id)
			if err != nil || !slices.Equal(places, tc.places) || !tc.alive && view.operation.State != tc.state {
				t.Fatalf("started in %v, want %v; %+v, %v", places, tc.places, view.operation, err)
			}
		})
	}
}

func TestAMoveSaysOnlyWhatIsConfirmed(t *testing.T) {
	if said := backMessage("No.", "codex", "worker", "without a terminal", startedThere); strings.Contains(said, "is back") {
		t.Error(said)
	}
	if said := backMessage("No.", "codex", "worker", "without a terminal", confirmedThere); !strings.Contains(said, "is back") {
		t.Error(said)
	}
}

func TestMoveShowsTheOldShellInMemberDetails(t *testing.T) {
	const reason = "The member now runs without a terminal. tmux pane %7 is left at its shell."
	row := bindingPresence{
		identity: &core.Identity{Name: "worker", Lifetime: core.LifetimeSaved},
		presence: "active", headless: true,
		operation: &memberOperationDocument{Kind: core.MemberRestart, State: core.OperationDone, Reason: reason},
	}
	var out strings.Builder
	if err := row.writeDetail(&out); err != nil || !strings.HasSuffix(out.String(), "The last restart is done. "+strings.TrimSuffix(reason, ".")+"\n") {
		t.Fatalf("member details: %q, %v", out.String(), err)
	}
}

func TestReturnNeedsTheVerifiedChildExit(t *testing.T) {
	ended := pty.TerminalState{Ended: &ptyprotocol.Exit{}}
	reads := 0
	err := waitForReturnTerminal(t.Context(), func(context.Context) (pty.TerminalState, error) {
		reads++
		switch reads {
		case 1:
			return pty.TerminalState{}, nil // The launcher still runs.
		case 2:
			return ended, pty.ErrTerminalUnverified
		}
		return ended, nil
	})
	if err != nil || reads != 3 {
		t.Fatalf("return after %d reads: %v", reads, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := waitForReturnTerminal(ctx, func(context.Context) (pty.TerminalState, error) {
		cancel()
		return pty.TerminalState{}, pty.ErrTerminalUnverified
	}); err == nil {
		t.Fatal("unverified child allowed a return")
	}
	if err := waitForReturnTerminal(t.Context(), func(context.Context) (pty.TerminalState, error) {
		return pty.TerminalState{Shell: true}, nil
	}); err == nil {
		t.Fatal("a shell allowed a return")
	}
}

func TestReturnFailureNamesTheWayBack(t *testing.T) {
	worker := moveWorld(t, func(o *core.MemberOperation) { o.FromHost = core.BuiltinHost })
	view, err := worker.view(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// A refused start has flipped the destination back, but the old
	// terminal has not confirmed exit and no return was submitted.
	o := *view.operation
	o.Back, o.State, o.Host, o.FromHost = true, core.OperationFailed, o.FromHost, o.Host
	o.Reason = "The terminal did not confirm the previous program ended."
	view.operation = &o
	row := bindingPresence{identity: &view.identity, operation: settledOperation(t.Context(), worker.app.store, *view)}
	want := flavor.Binary + " restart --host pty -- worker"
	if !strings.HasSuffix(row.operation.Reason, want) {
		t.Fatalf("board reason %q, want %q", row.operation.Reason, want)
	}
	if got := projectOperation(o).command(view.identity.Name); got != want {
		t.Fatalf("restart suggestion %q, want %q", got, want)
	}
	var out strings.Builder
	if err := row.writeDetail(&out); err != nil || strings.Count(out.String(), want) != 1 || strings.Contains(out.String(), "--host headless") {
		t.Fatalf("member details: %q, %v", out.String(), err)
	}
}
