//go:build darwin || linux

package cli

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// What cannot be read may be a program at work: a start never takes such a
// terminal for a free one while its supervisor runs (#9080).
func TestATerminalThatCannotBeReadIsNotFree(t *testing.T) {
	self, err := (runtime.Observer{Process: process.Runner{}}).Observe(t.Context(), os.Getpid())
	if err != nil || !self.Incarnation.Valid() {
		t.Fatalf("own process: %+v, %v", self, err)
	}
	dir := t.TempDir()
	identity := core.Identity{ID: "60000000-0000-4000-8000-000000000010", Name: "worker", CanonicalName: "worker"}
	for name, start := range map[string]string{"running": self.Incarnation.Start, "gone": "ps-v1:Sat Jan 01 00:00:00 2000"} {
		t.Run(name, func(t *testing.T) {
			binding := &core.Binding{IdentityID: identity.ID, PaneID: "pty_0123456789abcdef0123456789abcdef",
				Server: core.ServerEvidence{Host: "pty", Socket: dir + "/none.sock", PID: uint64(os.Getpid()), StartTime: start}}
			free, failure := application{}.terminalOccupant(t.Context(), home.Root{Dir: dir}, identity, binding, "tmt restart -- worker",
				func(string) personAnswer { t.Error("asked about a terminal that was not read"); return saidYes })
			if free != nil || (failure != nil) != (name == "running") {
				t.Fatalf("free %t, failure %+v", free != nil, failure)
			}
			if failure != nil && (failure.Code != "TERMINAL_UNREADABLE" || !strings.Contains(failure.Message, "could not be read. Nothing was ended.")) {
				t.Fatalf("failure %+v", failure)
			}
		})
	}
}

func TestRestartReportsAKnownFailureEvenAfterTheOldAgentEnds(t *testing.T) {
	store, err := storage.Open(t.Context(), storagetest.Seed(t, filepath.Join(t.TempDir(), "state")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	self, err := (runtime.Observer{Process: process.Runner{}}).Observe(t.Context(), os.Getpid())
	if err != nil || !self.Incarnation.Valid() {
		t.Fatalf("own process: %+v, %v", self, err)
	}
	stays := &core.ProcessIncarnation{PID: uint64(os.Getpid()), StartIdentity: self.Incarnation.Start}
	gone := &core.ProcessIncarnation{PID: uint64(os.Getpid()), StartIdentity: "ps-v1:Sat Jan 01 00:00:00 2000"}
	app := application{store: store}
	operation := core.MemberOperation{ID: "d092a9fe-c775-455d-9217-135450d5061a", Kind: core.MemberRestart, State: core.OperationFailed,
		Driver: core.DriverClaude, From: core.DriverClaude, Reason: "It failed.", RequestedAtMs: 1789000000000, SinceMs: 1789000000000}
	id := core.IdentityID("60000000-0000-4000-8000-000000000010")
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		if err := tx.Identities().Insert(core.Identity{ID: id, Name: "worker", CanonicalName: "worker", Lifetime: core.LifetimeSaved}, 1000); err != nil {
			return err
		}
		return writeOperation(tx, id, &operation)
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		old  *core.ProcessIncarnation
		want string
	}{{"stays", stays, "It failed."}, {"gone", gone, "It failed."}, {"none", nil, "It failed."}} {
		operation.Runtime = tc.old
		got := ""
		if failed := app.refusedRestart(t.Context(), id, operation); failed != nil {
			got = failed.Reason
		}
		if got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	operation.ID = "another"
	if got := app.refusedRestart(t.Context(), id, operation); got != nil {
		t.Fatalf("borrowed another restart's failure: %+v", got)
	}
}

// A listing reads the record first and looks for its worker later.
func TestAWorkerThatFinishedSinceTheReadIsNoInterruption(t *testing.T) {
	store, err := storage.Open(t.Context(), storagetest.Seed(t, filepath.Join(t.TempDir(), "state")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	identity := core.Identity{ID: "60000000-0000-4000-8000-000000000010", Name: "worker", CanonicalName: "worker", Lifetime: core.LifetimeSaved}
	operation := core.MemberOperation{ID: "d092a9fe-c775-455d-9217-135450d5061a", Kind: core.MemberRestart, State: core.OperationStarting,
		Driver: core.DriverClaude, From: core.DriverClaude, RequestedAtMs: 1789000000000, SinceMs: 1789000000000,
		Worker: &core.ProcessIncarnation{PID: uint64(os.Getpid()), StartIdentity: "ps-v1:Sat Jan 01 00:00:00 2000"}}
	read := operation
	record := func(insert bool) {
		t.Helper()
		if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
			if insert {
				if err := tx.Identities().Insert(identity, 1000); err != nil {
					return err
				}
			}
			return writeOperation(tx, identity.ID, &operation)
		}); err != nil {
			t.Fatal(err)
		}
	}
	record(true)
	view := restartView{identity: identity, operation: &read}
	if got := settledOperation(t.Context(), store, view); got.State != core.OperationFailed || got.Reason != "The restart was interrupted." {
		t.Fatalf("a worker that left its work: %+v", got)
	}
	operation.State = core.OperationDone
	record(false)
	// The view has the member from before, so the record has to be from before too.
	if got := settledOperation(t.Context(), store, view); got.State != core.OperationStarting || got.Reason != "" {
		t.Fatalf("a worker that finished: %+v", got)
	}
}

func TestRestartRequestDoesNotClaimCompletion(t *testing.T) {
	for _, state := range []core.MemberOperationState{core.OperationQueued, core.OperationWaiting} {
		report := restartReport{Identity: stopIdentity{Name: "Test Worker"}, Operation: &memberOperationDocument{State: state}}
		var out strings.Builder
		if err := report.Human(&out); err != nil {
			t.Fatal(err)
		}
		line := out.String()
		if !strings.HasPrefix(line, "Restart requested for Test Worker") || !strings.Contains(line, "follow it with: "+flavor.Binary+" ls -- 'Test Worker'") ||
			strings.Contains(line, "--cancel") != (state == core.OperationWaiting) {
			t.Fatal(line)
		}
	}
}

func TestRestartRefusesAnUnverifiedFirstLaunch(t *testing.T) {
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	observer := runtime.Observer{Process: process.Runner{}}
	b := &core.Binding{IdentityID: "60000000-0000-4000-8000-000000000010", Server: core.ServerEvidence{Host: "pty"}}
	b.Session.Runtime = proofProgram(t, observer)
	b.Session.LaunchOwner = proofProcess(t, observer, os.Getpid())
	view := restartView{identity: core.Identity{ID: b.IdentityID, Name: "worker"}, binding: b}
	op := core.MemberOperation{Kind: core.MemberRestart, Runtime: b.Session.Runtime, Fresh: true}
	app := application{store: store}
	// A live launcher and child alone do not prove the binding.
	f := app.checkRestartSource(t.Context(), root, view, &op)
	if f == nil || f.Code != "RESTART_FAILED" || !strings.Contains(f.Suggestion, flavor.Binary+" restart --new -- worker") {
		t.Fatalf("unverified program: %+v", f)
	}
	op.Runtime = b.Session.LaunchOwner
	if f := app.checkRestartSource(t.Context(), root, view, &op); f == nil || f.Code != "IDENTITY_CONFLICT" {
		t.Fatalf("different program: %+v", f)
	}
}

func TestRestartChecksAnEndedConversationBeforeQueueing(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "projects", "test"), 0700); err != nil {
		t.Fatal(err)
	}
	app := systemApplication()
	app.caller.lookup = func(key string) (string, bool) { return dir, key == "CLAUDE_CONFIG_DIR" }
	id := core.Identity{Name: "Test Worker"}
	const session = "ed3e0815-19b0-468f-897d-c4217150d2df"
	// Its terminal is gone, so this command's own folder decides.
	view := restartView{identity: id, binding: &core.Binding{Server: core.ServerEvidence{Host: "pty", PID: uint64(os.Getpid()), StartTime: "ps-v1:Sat Jan 01 00:00:00 2000"}}, resume: core.ResumeSnapshot{Identity: id, Selected: &core.ResumeSession{Driver: core.DriverClaude, ProviderSession: session}}}
	op := core.MemberOperation{Kind: core.MemberRestart, From: core.DriverClaude, Driver: core.DriverClaude}
	check := func(missing bool) {
		t.Helper()
		f := app.checkRestartSource(t.Context(), home.Root{Dir: dir}, view, &op)
		if !missing {
			if f != nil {
				t.Fatal(f)
			}
		} else if f == nil || f.Status != 1 || f.Reason != "session_missing" || !strings.Contains(f.Suggestion, flavor.Binary+" restart --new -- 'Test Worker'") {
			t.Fatalf("missing conversation: %+v", f)
		}
	}
	check(true)
	op.Fresh = true
	check(false)
	op.Fresh = false
	view.resume.ReplayPreset = &core.ResumeLaunchPreset{Executable: "/test/wrapper"}
	check(false)
	view.resume.ReplayPreset = nil
	if err := os.WriteFile(filepath.Join(dir, "projects", "test", session+".jsonl"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	check(false)
}

// A listing reads the store, looks at the terminals and reads again. A restart
// that ends in between is not done yet in a row without its new place (#9620).
func TestAListingSaysDoneOnlyWithThePlace(t *testing.T) {
	const pane = "pty_0123456789abcdef0123456789abcdef"
	for name, reads := range map[string]int{"while it looks at the terminals": 1, "after its last look at the member": 2} {
		t.Run(name, func(t *testing.T) {
			root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
			store, err := storage.Open(t.Context(), root)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })
			db, err := sql.Open("sqlite", "file:"+root.Database+"?mode=rw&_pragma=busy_timeout(5000)")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			id := core.IdentityID("60000000-0000-4000-8000-000000000010")
			operation := core.MemberOperation{ID: "d092a9fe-c775-455d-9217-135450d5061a", Kind: core.MemberRestart, State: core.OperationStarting,
				Driver: core.DriverClaude, From: core.DriverClaude, RequestedAtMs: 1789000000000, SinceMs: 1789000000000,
				Worker: &core.ProcessIncarnation{PID: uint64(os.Getpid()), StartIdentity: "ps-v1:Sat Jan 01 00:00:00 2000"}}
			if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
				if err := tx.Identities().Insert(core.Identity{ID: id, Name: "worker", CanonicalName: "worker", Lifetime: core.LifetimeSaved}, 1000); err != nil {
					return err
				}
				return writeOperation(tx, id, &operation)
			}); err != nil {
				t.Fatal(err)
			}
			seen := 0
			b := bindingCLI{root: root, lookup: func(string) (string, bool) { return "", false }, now: func() uint64 { return 1789000001000 }}
			b.store = readThenChanged{store, func() {
				if seen++; seen != reads {
					return
				}
				// The new agent is bound, and only then the restart is done.
				if _, err := db.ExecContext(t.Context(), `INSERT INTO bindings(id,identity_id,transport,pane_id,server_id,socket_path,server_pid,server_start_time,
						pane_pid,pane_incarnation,bound_at,last_verified_at,runtime_state,runtime_pid,runtime_start_identity)
					VALUES('70000000-0000-4000-8000-000000000010',?1,'pty',?2,'80000000-0000-4000-8000-000000000010',?3,7,'1',8,'1','1','1','running',9,'1');
					INSERT INTO host_servers(server_id,host,socket_path,server_pid,server_start_time,first_seen_at_ms)
					VALUES('80000000-0000-4000-8000-000000000010','pty',?3,7,'1',1);
					UPDATE identity_metadata SET value = json_set(value, '$.state', 'done') WHERE key = 'member.operation'`,
					string(id), pane, filepath.Join(root.Dir, "none.sock")); err != nil {
					t.Error(err)
				}
			}}
			_, entries, err := b.readListEntries(t.Context(), invocation{})
			if err != nil {
				t.Fatal(err)
			}
			rows, err := b.listRows(t.Context(), invocation{}, nil, entries, listWithSupport)
			if err != nil || len(rows) != 1 || rows[0].operation == nil {
				t.Fatalf("rows %+v, %v", rows, err)
			}
			if view, err := readRestartView(t.Context(), store, id); err != nil || view.binding == nil || view.operation.State != core.OperationDone {
				t.Fatalf("the restart did not end during the listing: %+v, %v", view, err)
			}
			if row := rows[0]; row.pane != nil || row.operation.State != core.OperationStarting || row.operation.Reason != "" {
				t.Fatalf("pane %+v beside %+v", row.pane, row.operation)
			}
		})
	}
}

// The foreground launcher settles the resume and records the binding's exit
// in separate transactions. Let the worker read exactly between the two.
func TestRestartRequiresALiveReplacement(t *testing.T) {
	for _, tc := range []struct {
		name          string
		report, alive bool
	}{
		{"exit before the hook", false, false},
		{"exit just after the hook", true, false},
		{"exit after the answer", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			worker := resumedClaudeWorker(t, tc.report, tc.alive)
			store := worker.app.store
			want := core.OperationFailed
			if tc.alive {
				want = core.OperationDone
			}
			view, err := worker.view(ctx)
			if err != nil || !view.replaced() || view.reported() != tc.report || view.resume.Selected == nil || view.resume.Selected.PendingAtMs != nil {
				t.Fatalf("after exit: %+v, %v", view, err)
			}
			// Listings can also settle an operation after its worker exits.
			for _, state := range []core.MemberOperationState{core.OperationNeedsYou, core.OperationStarting} {
				op := *view.operation
				op.State = state
				op.Worker = &core.ProcessIncarnation{PID: uint64(os.Getpid()), StartIdentity: "ps-v1:Sat Jan 01 00:00:00 2000"}
				listing := *view
				listing.operation = &op
				if got := settledOperation(ctx, store, listing); got.State != want {
					t.Errorf("listing %s: %+v, want %s", state, got, want)
				}
			}
			failure := worker.watch(ctx)
			if tc.alive {
				if failure != nil {
					t.Fatal(failure)
				}
				if err := settleForeground(ctx, store, *view.binding, core.DriverClaude); err != nil {
					t.Fatal(err)
				}
				worker.app.settleOperationLaunch(ctx, worker.root, worker.id, worker.operationID, 1)
			} else if failure == nil || failure.Code != "LAUNCH_FAILED" {
				t.Errorf("expected launch failure, got %+v", failure)
			} else if err := worker.app.failOperation(ctx, worker.id, worker.operationID, failure.Message); err != nil {
				t.Fatal(err)
			}
			after, err := readRestartView(ctx, store, worker.id)
			if err != nil {
				t.Fatal(err)
			}
			if tc.alive && after.binding.Session.RuntimeState != "ended" {
				t.Fatalf("late exit not recorded: %+v", after.binding.Session)
			}
			if after.operation.State != want {
				t.Fatalf("after exit: operation %+v, want %s", after.operation, want)
			}
		})
	}
}

// Admit a real stored resume. Model an exited child by a PID that now
// belongs to another incarnation, without racing a process or a timer.
func resumedClaudeWorker(t *testing.T, report, alive bool) restartWorker {
	t.Helper()
	ctx := t.Context()
	root := callerSessionRoot(t)
	binding := mustCallerSessionBinding(t, root)
	db, err := sql.Open("sqlite", "file:"+root.Database+"?mode=rw")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const session = "ed3e0815-19b0-468f-897d-c4217150d2df"
	if _, err := db.Exec(`INSERT INTO identity_session_preferences
		(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id)
		VALUES(?,'claude','claude','default',?)`, binding.IdentityID, session); err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	worker := restartWorker{app: application{store: store}, root: root, id: binding.IdentityID, operationID: "operation", self: ownNoticeProcess(ctx)}
	child := core.ProcessIncarnation{PID: uint64(os.Getpid()), StartIdentity: "ps-v1:Sat Jan 01 00:00:00 2000"}
	if worker.self == nil {
		t.Fatal("could not observe test process")
	}
	if alive {
		child = *worker.self
	}
	owner := core.ProcessIncarnation{PID: 701, StartIdentity: "fixture-launcher"}
	var pending *ports.LaunchIntent
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		saved, err := tx.Bindings().ReadResume(worker.id)
		if err != nil {
			return err
		}
		pending, err = tx.Bindings().BeginResumeLaunch(ports.LaunchIntent{
			Expected: binding, Driver: core.DriverClaude, Owner: owner, CreatedAtMs: 2500, ExpiresAtMs: 3000,
			Resume: &core.ResumeExpectation{IdentityID: worker.id, Driver: core.DriverClaude, ProviderSession: session, Fence: saved.Fence},
		})
		if err != nil || pending == nil {
			t.Fatalf("begin: %v, %v", pending, err)
		}
		return writeOperation(tx, worker.id, &core.MemberOperation{ID: worker.operationID, Kind: core.MemberRestart,
			State: core.OperationStarting, Driver: core.DriverClaude, From: core.DriverClaude, Worker: worker.self})
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		admitted, err := tx.Bindings().AdmitLaunch(ports.LaunchAdmission{Intent: *pending, Runtime: child, ObservedAtMs: 2600})
		if err != nil || admitted == nil {
			t.Fatalf("admission: %v, %v", admitted, err)
		}
		if report {
			ok, err := tx.Bindings().ObserveLaunchActivity(ports.LaunchActivityObservation{
				Expected: *admitted, Owner: owner, Runtime: child, ProviderSession: session,
				Transition: core.LaunchTransitionResumed, InitialIdle: true, ObservedAtMs: 2650,
			})
			if !ok || err != nil {
				t.Fatalf("hook: %v, %v", ok, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !report {
		if err := store.Write(ctx, func(tx ports.StoreTx) error {
			stale, err := tx.Bindings().SettleResumeLaunch(ports.ResumeLaunchExit{
				Intent: *pending, Runtime: child, ObservedAtMs: 2700, ExitStatus: 1, HooksInstalled: true,
			})
			if err != nil || !stale {
				t.Fatalf("settlement: stale %v, %v", stale, err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}

	return worker
}
