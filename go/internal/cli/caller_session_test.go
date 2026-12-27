package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

const (
	callerSessionThread  = "01234567-89ab-7cde-8fab-0123456789ab"
	callerSessionSocket  = "/tmp/tmt-go-caller-session-fixture.sock"
	callerSessionBinding = core.BindingID("33333333-3333-4333-8333-333333333333")
	callerSessionOwner   = core.IdentityID("11111111-1111-4111-8111-111111111111")
)

// Native caller_session_command.rs select_markers: one valid marker selects
// its provider; an invalid marker or two providers refuse as environment.
func TestCallerSessionMarkersSelectOneProvider(t *testing.T) {
	lookup := func(values map[string]string) func(string) (string, bool) {
		return func(name string) (string, bool) { value, ok := values[name]; return value, ok }
	}
	if candidate, refused := callerSessionCoordinates(lookup(nil)); candidate != nil || refused != "" {
		t.Fatalf("no marker = %+v %q", candidate, refused)
	}
	candidate, refused := callerSessionCoordinates(lookup(map[string]string{"CODEX_THREAD_ID": callerSessionThread}))
	if refused != "" || candidate == nil || candidate.harness != core.DriverCodex || candidate.session.Session != callerSessionThread {
		t.Fatalf("codex marker = %+v %q", candidate, refused)
	}
	if _, refused := callerSessionCoordinates(lookup(map[string]string{"CODEX_THREAD_ID": "thread"})); refused != "environment (invalid codex marker)" {
		t.Fatalf("invalid marker = %q", refused)
	}
	if _, refused := callerSessionCoordinates(lookup(map[string]string{
		"CODEX_THREAD_ID": callerSessionThread, "PI_SESSION_ID": "pi-session",
	})); refused != "environment (conflicting caller sessions)" {
		t.Fatalf("conflicting markers = %q", refused)
	}
}

// Internal callbacks and protocol workers must not trigger ambient session learning.
func TestCallerSessionLearningExemptsNativeWorkers(t *testing.T) {
	if learnsCallerSession(invocation{path: []string{"host", "ls"}}) {
		t.Fatal("host ls must never start session discovery")
	}
	for _, path := range []string{"__hook", "__rule-hook", "__digest-hook", "__flush", "__reply-notice-worker", "__request-observer", "mcp", "api"} {
		if learnsCallerSession(invocation{path: []string{path}}) {
			t.Fatalf("%s learns", path)
		}
	}
	if learnsCallerSession(invocation{path: []string{"ls"}, help: true}) || learnsCallerSession(invocation{version: true, path: []string{"ls"}}) {
		t.Fatal("help or version learns")
	}
	for _, path := range []string{"ls", "whoami", "talk", "__channel-server", "learn"} {
		if !learnsCallerSession(invocation{path: []string{path}}) {
			t.Fatalf("%s does not learn", path)
		}
	}
}

type callerSessionRunner struct {
	runs   int
	result ports.Bounded
	err    error
	spec   ports.ProcessSpec
}

func (r *callerSessionRunner) Run(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	r.runs++
	r.spec = spec
	return r.result, r.err
}

func callerSessionRoot(t *testing.T) home.Root {
	t.Helper()
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "home"))
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	start := "pane-start"
	reservation := core.BindingReservation{Target: core.Binding{ID: callerSessionBinding, IdentityID: callerSessionOwner,
		PaneID: "%1", PanePID: 20, PaneIncarnation: &start,
		Server: core.ServerEvidence{Host: "tmux", ID: "55555555-5555-4555-8555-555555555555", Socket: callerSessionSocket, PID: 10, StartTime: "server-start"}},
		Publisher: core.ProcessIncarnation{PID: 20, StartIdentity: start}, CreatedAtMs: 2000, ExpiresAtMs: 3000}
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		if err := tx.Identities().Insert(core.Identity{ID: callerSessionOwner, Name: "Direct", CanonicalName: "direct",
			Lifetime: core.LifetimeSaved}, 1000); err != nil {
			return err
		}
		if ok, err := tx.Bindings().Reserve(reservation, nil); err != nil || !ok {
			return fmt.Errorf("reserve: %t %v", ok, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		bound, err := tx.Bindings().Activate(reservation, nil, 2100)
		if bound == nil || err != nil {
			return fmt.Errorf("activate: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return root
}

// Native observe_candidate: the pane locator selects the binding, one
// verified worker runs, its fixed diagnostic names the layer, and a fresh
// hint suppresses the next attempt without a worker.
func TestCallerSessionWorkerRefusalsAreHintedAndSuppressed(t *testing.T) {
	root := callerSessionRoot(t)
	tmux, pane := callerSessionSocket+",10,0", "%1"
	caller := func() callerSessionEnvironment {
		return callerSessionEnvironment{tmux: &tmux, pane: &pane, driverEnv: map[string]string{}}
	}
	observe := func(runner *callerSessionRunner, session string, caller func() callerSessionEnvironment) string {
		t.Helper()
		// This unit pins the refusal logic, not -race store timing: the
		// store reads take the test's context and the discovery deadline is
		// far. The exhausted-budget path has its own case below, and the
		// direct-session e2e rows exercise the production 500 ms budget.
		return observeCallerSessionCandidate(t.Context(), runner,
			callerSessionCandidate{harness: core.DriverCodex, session: core.CallerSession{Session: session}},
			callerSessionDiscovery{root: root, executable: "/fixture/tmt-go", deadline: time.Now().Add(time.Minute), nowMs: 5000},
			caller)
	}
	// Open the private store once before any timed call, so each 500 ms
	// production budget below measures the refusal path, not a cold open
	// (slow under -race).
	if observed, err := storage.ObservesProviderSession(t.Context(), root, core.DriverCodex, callerSessionThread); err != nil || observed {
		t.Fatalf("warm read = %t, %v", observed, err)
	}
	refused := &callerSessionRunner{result: ports.Bounded{ExitCode: 1, Stderr: []byte("warning: caller session not recorded: main-provider\n")}}
	if layer := observe(refused, callerSessionThread, caller); layer != "main-provider" || refused.runs != 1 {
		t.Fatalf("worker refusal = %q after %d runs", layer, refused.runs)
	}
	if args := refused.spec.Args; len(args) != 6 || args[0] != "__hook" || args[1] != "codex" || args[3] != "--caller-session" || refused.spec.MaxOut != 256 {
		t.Fatalf("worker spec = %+v", refused.spec)
	}
	if layer := observe(refused, callerSessionThread, caller); layer != "main-provider" || refused.runs != 1 {
		t.Fatalf("hinted attempt = %q after %d runs", layer, refused.runs)
	}
	key := runtime.BindingRefusalKey(core.DriverCodex, callerSessionThread, nil, mustCallerSessionBinding(t, root))
	if layer, ok := runtime.CallerRefusalsIn(root.Dir).Lookup(key, 5001); !ok || layer != "main-provider" {
		t.Fatalf("stored hint = %q %v", layer, ok)
	}

	for _, tc := range []struct {
		session string
		runner  *callerSessionRunner
		want    string
	}{
		{"11111111-1111-4111-8111-111111111111", &callerSessionRunner{err: context.DeadlineExceeded}, "budget"},
		{"22222222-2222-4222-8222-222222222222", &callerSessionRunner{result: ports.Bounded{ExitCode: 1, Stderr: []byte("provider said something\n")}}, "worker"},
		{"33333333-3333-4333-8333-333333333333", &callerSessionRunner{result: ports.Bounded{ExitCode: 0}}, ""},
	} {
		if layer := observe(tc.runner, tc.session, caller); layer != tc.want || tc.runner.runs != 1 {
			t.Fatalf("%s = %q after %d runs", tc.session, layer, tc.runner.runs)
		}
	}

	// Only a refusal for the caller is hinted: after time that ran out, the
	// next command runs a worker again.
	late := &callerSessionRunner{err: context.DeadlineExceeded}
	for runs := 1; runs <= 2; runs++ {
		if layer := observe(late, "11111111-1111-4111-8111-111111111111", caller); layer != "budget" || late.runs != runs {
			t.Fatalf("attempt %d without time = %q after %d runs", runs, layer, late.runs)
		}
	}
	again := &callerSessionRunner{}
	if layer := observe(again, "22222222-2222-4222-8222-222222222222", caller); layer != "worker" || again.runs != 0 {
		t.Fatalf("hinted worker failure = %q after %d runs", layer, again.runs)
	}

	// A discovery whose budget is already spent schedules no worker.
	spent := &callerSessionRunner{}
	if layer := observeCallerSessionCandidate(t.Context(), spent,
		callerSessionCandidate{harness: core.DriverCodex, session: core.CallerSession{Session: "44444444-4444-4444-8444-444444444444"}},
		callerSessionDiscovery{root: root, executable: "/fixture/tmt-go", deadline: time.Now().Add(-time.Millisecond), nowMs: 5000},
		caller); layer != "budget" || spent.runs != 0 {
		t.Fatalf("spent budget = %q after %d runs", layer, spent.runs)
	}

	other := "%9"
	unbound := &callerSessionRunner{}
	if layer := observe(unbound, callerSessionThread, func() callerSessionEnvironment {
		return callerSessionEnvironment{tmux: &tmux, pane: &other, driverEnv: map[string]string{}}
	}); layer != "binding" || unbound.runs != 0 {
		t.Fatalf("unbound pane = %q after %d runs", layer, unbound.runs)
	}
	if layer := observe(unbound, callerSessionThread, func() callerSessionEnvironment {
		return callerSessionEnvironment{driverEnv: map[string]string{}}
	}); layer != "binding" || unbound.runs != 0 {
		t.Fatalf("no locator = %q after %d runs", layer, unbound.runs)
	}
	missing := home.Root{Dir: filepath.Join(t.TempDir(), "missing")}
	missing.Database = home.DatabaseIn(missing.Dir)
	ctx, cancel := context.WithTimeout(t.Context(), callerSessionBudget)
	defer cancel()
	if layer := observeCallerSessionCandidate(ctx, unbound,
		callerSessionCandidate{harness: core.DriverCodex, session: core.CallerSession{Session: callerSessionThread}},
		callerSessionDiscovery{root: missing, executable: "/fixture/tmt-go", deadline: time.Now().Add(callerSessionBudget)}, caller); layer != "storage" {
		t.Fatalf("missing store = %q", layer)
	}
}

func mustCallerSessionBinding(t *testing.T, root home.Root) core.Binding {
	t.Helper()
	socket := callerSessionSocket
	binding, err := storage.CallerSessionBinding(t.Context(), root, []storage.CallerLocator{{Host: "tmux", Pane: "%1", Socket: &socket}})
	if err != nil || binding == nil {
		t.Fatalf("fixture binding = %+v, %v", binding, err)
	}
	return *binding
}

// Native main.rs: after dispatch and extension hooks, caller-session
// discovery runs before the workspace refresh.
func TestCallerSessionDiscoveryPrecedesTheWorkspaceRefresh(t *testing.T) {
	steps := postCommandSteps(true, true)
	if len(steps) != 2 || steps[0] != postCommandCallerSession || steps[1] != postCommandWorkspace {
		t.Fatalf("post-command order = %v", steps)
	}
	if steps := postCommandSteps(false, true); len(steps) != 1 || steps[0] != postCommandWorkspace {
		t.Fatalf("refresh only = %v", steps)
	}
	if steps := postCommandSteps(true, false); len(steps) != 1 || steps[0] != postCommandCallerSession {
		t.Fatalf("discovery only = %v", steps)
	}
}

// Only ProcessMain spawns the worker; an in-process application never does,
// even with an executable and a provider marker.
func TestCallerSessionWorkerSpawnsOnlyFromTheProcessEntry(t *testing.T) {
	for _, name := range []string{"CLAUDE_CODE_SESSION_ID", "CLAUDE_PID", "ANTIGRAVITY_CONVERSATION_ID", "PI_SESSION_ID"} {
		t.Setenv(name, "") // restores the caller's value afterwards
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CODEX_THREAD_ID", callerSessionThread)
	runner := &callerSessionRunner{}
	app := application{hookFlusherExecutable: "/fixture/tmt-go"}
	if layer := app.observeCallerSessionWith(t.Context(), runner); layer != "worker" || runner.runs != 0 {
		t.Fatalf("in-process discovery = %q after %d runs", layer, runner.runs)
	}
}

// Native binding_command/session.rs complete: after the bind's own caller
// admission, the same binding is read back whatever context the bind ran
// under. A bind command's context has no deadline; the reread must still
// find the row, or the bind reports session.unbound null for a session it
// just recorded (hand-resume.e2e 'completes its own session before any hook').
func TestBindCompletionRereadsWithoutACallerDeadline(t *testing.T) {
	root := callerSessionRoot(t)
	binding := mustCallerSessionBinding(t, root)
	if _, bounded := t.Context().Deadline(); bounded {
		t.Fatal("the fixture context must have no deadline")
	}
	current, err := (application{}).readBoundResume(t.Context(), root, binding)
	if err != nil || current == nil || current.PriorBinding == nil || current.PriorBinding.ID != binding.ID {
		t.Fatalf("reread of the bound row = %+v, %v", current, err)
	}
	other := binding
	other.ID = "7c57fcc9-96b1-4022-b071-870b81288814"
	if current, err := (application{}).readBoundResume(t.Context(), root, other); err != nil || current != nil {
		t.Fatalf("another binding was read back: %+v, %v", current, err)
	}
}

func replaceBoundStoreOpen(t *testing.T, open func(context.Context, home.Root) (*storage.Storage, error)) {
	t.Helper()
	original := openBoundStore
	t.Cleanup(func() { openBoundStore = original })
	openBoundStore = open
}

// The reread has no time limit of its own: only the store's lock wait bounds
// it. The clock is synthetic, so the stall costs no real time (#8574).
func TestBindCompletionRereadSurvivesAStalledOpen(t *testing.T) {
	root := callerSessionRoot(t)
	binding := mustCallerSessionBinding(t, root)
	replaceBoundStoreOpen(t, func(ctx context.Context, root home.Root) (*storage.Storage, error) {
		time.Sleep(2 * callerSessionBudget)
		return storage.Open(ctx, root)
	})
	synctest.Test(t, func(t *testing.T) {
		started := time.Now()
		current, err := (application{}).readBoundResume(t.Context(), root, binding)
		if err != nil || current == nil || current.PriorBinding.ID != binding.ID {
			t.Fatalf("reread after a stall = %+v, %v", current, err)
		}
		if time.Since(started) < 2*callerSessionBudget {
			t.Fatal("the open did not stall")
		}
	})
}

// A failed reread must not look like a session nobody knows about.
func TestBindCompletionReportsAFailedReread(t *testing.T) {
	root := callerSessionRoot(t)
	binding := mustCallerSessionBinding(t, root)
	replaceBoundStoreOpen(t, func(context.Context, home.Root) (*storage.Storage, error) {
		return nil, errors.New("fixture open failure")
	})
	app := application{caller: callerSelector{lookup: callerKindLookup(nil)}}
	completion := app.completeBinding(t.Context(), root, binding)
	warning := completion.jsonWarning()
	if completion.unbound != nil || warning == nil || warning.Code != "SESSION_NOT_READ" || !strings.Contains(warning.Reason, "The pane is bound") {
		t.Fatalf("failed reread = %+v, %+v", completion, warning)
	}
	identity := core.Identity{ID: binding.IdentityID, Name: "Member", Lifetime: core.LifetimeSaved}
	report := bindingSuccess(bindingEntry{identity: &identity, binding: &binding})
	var stdout, stderr bytes.Buffer
	if status := app.presentBinding(t.Context(), root, &stdout, &stderr, report, true); status != 0 {
		t.Fatalf("status = %d, stderr %q", status, stderr.String())
	}
	if text := stdout.String(); !strings.Contains(text, `"bound":true`) || !strings.Contains(text, `"session":{"unbound":null},"warnings":[{"code":"SESSION_NOT_READ"`) {
		t.Fatalf("bound document = %s", text)
	}
}
