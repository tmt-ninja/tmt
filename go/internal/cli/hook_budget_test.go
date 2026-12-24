package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func TestClaudeStartupRefusalStorageDiagnostic(t *testing.T) {
	for _, tc := range []struct {
		name, class string
		deadline    time.Time
	}{
		{"within budget", "refused", time.Now().Add(time.Minute)},
		{"past deadline", "deadline", time.Now().Add(-time.Minute)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithDeadline(t.Context(), tc.deadline)
			defer cancel()
			ctx, state := withHookBudget(ctx)
			noteHookWriteFailure(ctx, errors.New("must not disclose this error"))
			noteHookWriteFailure(ctx, claude.ErrLifecycleRefused)
			var stderr bytes.Buffer
			writeHookStorageDiagnostic(&stderr, state.writeFailure)
			want := "tmt: hook storage failure session-start-transaction - " + tc.class + " - -\n"
			if stderr.String() != want {
				t.Fatalf("diagnostic = %q, want %q", stderr.String(), want)
			}
		})
	}
}

func TestHookStorageDiagnosticPrintsOnlyTheFirstFailure(t *testing.T) {
	ctx, state := withHookBudget(t.Context())
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	cause := &os.PathError{Op: "write", Path: "/private/path\nprivate-message", Err: errors.New("denial")}
	fail := func(ctx context.Context, err error) {
		noteHookWriteFailure(ctx, store.Write(ctx, func(ports.StoreTx) error { return err }))
	}
	fail(ctx, cause)
	if state.writeFailure != "" {
		t.Fatal("a write without diagnostic opt-in captured a packet")
	}
	ctx = storage.WithHookWritePhase(ctx)
	fail(ctx, cause)
	fail(ctx, errors.New("second failure"))
	var stderr bytes.Buffer
	writeHookStorageDiagnostic(&stderr, state.writeFailure)
	const want = "tmt: hook storage failure session-start-transaction - io - unspent\n"
	if stderr.String() != want {
		t.Fatalf("diagnostic = %q, want %q", stderr.String(), want)
	}
}

type codexDiagnosticWriteStore struct{ codexHookWriteStore }

func (s codexDiagnosticWriteStore) Write(ctx context.Context, fn func(ports.StoreTx) error) error {
	return s.Store.Write(ctx, func(ports.StoreTx) error { return fn(s.codexHookWriteStore) })
}

func TestCodexAdmittedStartupStorageDiagnostic(t *testing.T) {
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	db, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	cause := &os.PathError{Op: "write", Path: "/private/path\nprivate-message", Err: errors.New("denial")}
	store := codexDiagnosticWriteStore{codexHookWriteStore{
		Store: db, observe: func(ports.CodexHookObservation) (bool, error) { return false, cause },
	}}
	owner := core.ProcessIncarnation{PID: 62, StartIdentity: hookStart}
	main := core.ProcessIncarnation{PID: 63, StartIdentity: hookStart}
	evidence := codexHookEvidence{owner: owner, main: main, mode: core.ResumeRuntimeEmbedded,
		expected: core.Binding{Session: core.BindingSessionState{RuntimeState: "running", Runtime: &main, LaunchOwner: &owner}}}
	for _, tc := range []struct {
		name       string
		transition codex.HookTransition
		debug      bool
		evidence   codexHookEvidence
		want       string
	}{
		{"debug startup", codex.HookStarted, true, evidence, "tmt: hook storage failure session-start-transaction - io - unspent\n"},
		{"ordinary startup", codex.HookStarted, false, evidence, ""},
		{"debug shutdown", codex.HookEnded, true, evidence, ""},
		{"debug pending startup", codex.HookStarted, true, codexHookEvidence{owner: owner, main: main, mode: core.ResumeRuntimeEmbedded}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, state := withHookBudget(t.Context())
			got, err := commitCodexHook(ctx, store, codex.LifecycleHook{Transition: tc.transition, Session: "thread"}, tc.evidence, tc.debug)
			if got || !errors.Is(err, cause) {
				t.Fatalf("faulted Codex callback = %t, %v", got, err)
			}
			var stderr bytes.Buffer
			writeHookStorageDiagnostic(&stderr, state.writeFailure)
			if stderr.String() != tc.want {
				t.Fatalf("diagnostic = %q, want %q", stderr.String(), tc.want)
			}
		})
	}
}

// Native provider_hook_command.rs::execute: BUDGET (2000 ms, or the Codex
// channel's 1500 ms work duration) from the callback start, less the 200 ms
// parent reserve (line 84).
func TestHookWorkDeadlineMatchesNative(t *testing.T) {
	started := time.Unix(1_800_000_000, 0)
	if got := hookWorkDeadline(started, false).Sub(started); got != 1800*time.Millisecond {
		t.Fatalf("work budget = %v", got)
	}
	if got := hookWorkDeadline(started, true).Sub(started); got != 1300*time.Millisecond {
		t.Fatalf("Codex channel work budget = %v", got)
	}
	env := map[string]string{codexChannelBindingEnv: "binding"}
	lookup := func(key string) (string, bool) { value, ok := env[key]; return value, ok }
	if codexChannelHook(lookup) {
		t.Fatal("a partial channel locator selected the channel budget")
	}
	env[codexChannelGenerationEnv] = ""
	if !codexChannelHook(lookup) {
		t.Fatal("a present channel locator kept the default budget")
	}
}

// Native commit_observation (line 2964) refuses when now + 100 ms reaches the
// deadline; the render reserve is 200 ms (lines 1943, 2613).
func TestHookCommitReserveMatchesNative(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	for _, tc := range []struct {
		left time.Duration
		open bool
	}{{time.Second, true}, {101 * time.Millisecond, true}, {100 * time.Millisecond, false}, {50 * time.Millisecond, false}, {-time.Millisecond, false}} {
		ctx, cancel := context.WithDeadline(context.Background(), now.Add(tc.left))
		if got := commitWindowOpen(ctx, now); got != tc.open {
			t.Fatalf("%v left: commit open = %v", tc.left, got)
		}
		cancel()
	}
	if commitWindowOpen(context.Background(), now) {
		t.Fatal("an unbounded context opened the callback commit window")
	}
	deadline := time.Now().Add(time.Hour)
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	render, stop := renderContext(ctx)
	defer stop()
	if got, _ := render.Deadline(); !got.Equal(deadline.Add(-200 * time.Millisecond)) {
		t.Fatalf("render deadline = %v", got)
	}

	writes := 0
	store := countingStore{writes: &writes}
	short, cancelShort := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancelShort()
	short, state := withHookBudget(short)
	if err := hookCommit(short, store, func(ports.StoreTx) error { return nil }); !errors.Is(err, errHookCommitBudget) || writes != 0 || !state.refused {
		t.Fatalf("commit inside the reserve = %v after %d writes, refused %v", err, writes, state.refused)
	}
	if err := hookCommit(ctx, store, func(ports.StoreTx) error { return nil }); err != nil || writes != 1 {
		t.Fatalf("commit with budget = %v after %d writes", err, writes)
	}
	if err := hookCommit(context.Background(), store, func(ports.StoreTx) error { return nil }); err != nil || writes != 2 {
		t.Fatalf("commit outside a callback budget = %v after %d writes", err, writes)
	}
}

type countingStore struct {
	ports.Store
	writes *int
}

func (s countingStore) Write(context.Context, func(ports.StoreTx) error) error {
	*s.writes++
	return nil
}

// A callback whose process start is already past the work deadline produces
// native's failure output: the empty hook output ("{}" for Pi), the
// budget-spent line under TMT_HOOK_DEBUG=1 and the lifecycle error line. The
// input read fails first, as native read_stdin_bounded does, so even a turn
// end is not yet known and reports the error line.
func TestHookBudgetSpentOutputMatchesNative(t *testing.T) {
	const errorLine = ": lifecycle context unavailable; continuing without context.\n"
	const spentLine = ": hook budget spent.\n"
	for _, tc := range []struct {
		name, provider, body string
		debug                bool
		stdout, stderr       string
	}{
		{"pi start", "pi", `{"event":"session_start","session_id":"s","reason":"startup"}`, false, "{}", flavor.Binary + errorLine},
		{"pi debug", "pi", `{"event":"session_start","session_id":"s","reason":"startup"}`, true, "{}", flavor.Binary + spentLine + flavor.Binary + errorLine},
		{"pi turn end unread", "pi", `{"event":"agent_settled","session_id":"s"}`, false, "{}", flavor.Binary + errorLine},
		{"claude start", "claude", `{"hook_event_name":"SessionStart","source":"startup","session_id":"s"}`, false, "", flavor.Binary + errorLine},

		{"codex debug", "codex", `{"hook_event_name":"SessionStart","source":"startup","session_id":"s"}`, true, "", flavor.Binary + spentLine + flavor.Binary + errorLine},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader, writer, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			if _, err := writer.WriteString(tc.body); err != nil || writer.Close() != nil {
				t.Fatal(err)
			}
			env := map[string]string{}
			if tc.debug {
				env["TMT_HOOK_DEBUG"] = "1"
			}
			app := application{stdin: reader, hookStarted: time.Now().Add(-3 * time.Second), caller: callerSelector{
				lookup: func(key string) (string, bool) { value, ok := env[key]; return value, ok },
				probe: func(context.Context, ports.PaneRef) (core.EndpointProbe, error) {
					t.Fatal("a spent callback probed a host")
					return core.EndpointProbe{}, nil
				},
			}}
			report := app.runHook(t.Context(), home.Root{}, invocation{operands: []string{tc.provider}})
			var stdout, stderr bytes.Buffer
			status := output.Publish(&stdout, &stderr, report, false)
			if diagnostic, ok := report.(interface{ HumanDiagnostic(io.Writer) error }); ok {
				_ = diagnostic.HumanDiagnostic(&stderr)
			}
			if status != 0 || stdout.String() != tc.stdout || stderr.String() != tc.stderr {
				t.Fatalf("status %d stdout %q stderr %q", status, stdout.String(), stderr.String())
			}
		})
	}
}

// Native write_unavailable_context_error stays silent for a decoded turn end
// (Claude Stop, Codex Stop or Interrupt, Pi agent_settled) once the budget is
// spent after the input was read; the empty hook output is still written.
func TestHookBudgetSpentTurnEndIsSilentLikeNative(t *testing.T) {
	env := map[string]string{"TMT_HOOK_DEBUG": "1"}
	app := application{caller: callerSelector{lookup: func(key string) (string, bool) { value, ok := env[key]; return value, ok }}}
	for _, tc := range []struct{ provider, body, stdout string }{
		{"claude", `{"hook_event_name":"Stop","session_id":"s"}`, ""},
		{"codex", `{"hook_event_name":"Stop","session_id":"s","turn_id":"t"}`, ""},
		{"codex", `{"hook_event_name":"Interrupt","session_id":"s"}`, ""},
		{"pi", `{"event":"agent_settled","session_id":"s"}`, "{}"},
	} {
		report := app.hookFailed(tc.provider, []byte(tc.body), true)
		var stdout, stderr bytes.Buffer
		status := output.Publish(&stdout, &stderr, report, false)
		_ = report.(interface{ HumanDiagnostic(io.Writer) error }).HumanDiagnostic(&stderr)
		if status != 0 || stdout.String() != tc.stdout || stderr.Len() != 0 {
			t.Fatalf("%s %s: stdout %q stderr %q", tc.provider, tc.body, stdout.String(), stderr.String())
		}
	}
}

// A commit refused inside the reserve fails like native's Err with
// Reason::WorkerError: the error line, but no budget-spent line, because the
// work deadline itself has not passed.
func TestHookCommitRefusalIsNotBudgetSpentLikeNative(t *testing.T) {
	env := map[string]string{"TMT_HOOK_DEBUG": "1"}
	app := application{caller: callerSelector{lookup: func(key string) (string, bool) { value, ok := env[key]; return value, ok }}}
	report := app.hookFailed("pi", []byte(`{"event":"session_start","session_id":"s","reason":"startup"}`), false)
	var stdout, stderr bytes.Buffer
	_ = output.Publish(&stdout, &stderr, report, false)
	_ = report.(interface{ HumanDiagnostic(io.Writer) error }).HumanDiagnostic(&stderr)
	if stdout.String() != "{}" || stderr.String() != flavor.Binary+": lifecycle context unavailable; continuing without context.\n" {
		t.Fatalf("stdout %q stderr %q", stdout.String(), stderr.String())
	}
}

// Native provider_hook_command.rs caller resolution for an unscoped starting
// callback: once a caller pane is claimed, a failed probe is Err and prints
// the provider's failure output ("{}" for Pi, then the lifecycle error line);
// a callback with no pane to observe is Caller::Unobserved and silent.
func TestUnboundCallerFailureOutputMatchesNative(t *testing.T) {
	const errorLine = ": lifecycle context unavailable; continuing without context.\n"
	payloads := map[string]string{
		"claude": `{"hook_event_name":"SessionStart","source":"startup","session_id":"22222222-2222-4222-8222-222222222222"}`,
		"codex":  `{"hook_event_name":"SessionStart","source":"startup","session_id":"22222222-2222-4222-8222-222222222222"}`,
		"pi":     `{"event":"session_start","session_id":"22222222-2222-4222-8222-222222222222","reason":"startup"}`,
	}
	dir := t.TempDir()
	root := home.Root{Dir: dir, Database: filepath.Join(dir, home.DatabaseName)}
	if err := os.WriteFile(root.Database, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, provider string
		inTmux         bool
		stdout, stderr string
	}{
		{"claude probe failure", "claude", true, "", flavor.Binary + errorLine},
		{"codex probe failure", "codex", true, "", flavor.Binary + errorLine},
		{"pi probe failure", "pi", true, "{}", flavor.Binary + errorLine},
		{"claude unobserved", "claude", false, "", ""},
		{"codex unobserved", "codex", false, "", ""},
		{"pi unobserved", "pi", false, "{}", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader, writer, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			if _, err := writer.WriteString(payloads[tc.provider]); err != nil || writer.Close() != nil {
				t.Fatal(err)
			}
			env := map[string]string{}
			if tc.inTmux {
				env["TMUX"], env["TMUX_PANE"] = "/tmp/private-test,42,0", "%9"
			}
			ancestryReads := 0
			app := application{stdin: reader, hookStarted: time.Now(), caller: callerSelector{
				ancestry: digestWorkerRun(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
					ancestryReads++
					if tc.provider != "codex" || spec.Path != "/bin/ps" || !slices.Equal(spec.Args, []string{"-A", "-o", "pid=,ppid=,comm="}) {
						t.Fatalf("unexpected ancestry read for %s: %s %v", tc.provider, spec.Path, spec.Args)
					}
					return ports.Bounded{Stdout: fmt.Appendf(nil, "%d 1 tmt\n", os.Getpid())}, nil
				}),
				lookup: func(key string) (string, bool) { value, ok := env[key]; return value, ok },
				probe: func(context.Context, ports.PaneRef) (core.EndpointProbe, error) {
					return core.EndpointProbe{}, errors.New("tmux refused the selection")
				},
			}}
			report := app.runHook(t.Context(), root, invocation{operands: []string{tc.provider}})
			var stdout, stderr bytes.Buffer
			status := output.Publish(&stdout, &stderr, report, false)
			if diagnostic, ok := report.(interface{ HumanDiagnostic(io.Writer) error }); ok {
				_ = diagnostic.HumanDiagnostic(&stderr)
			}
			if tc.provider == "codex" && ancestryReads != 1 {
				t.Fatalf("ancestry reads = %d, want 1", ancestryReads)
			}
			if status != 0 || stdout.String() != tc.stdout || stderr.String() != tc.stderr {
				t.Fatalf("status %d stdout %q stderr %q", status, stdout.String(), stderr.String())
			}
		})
	}
}

// The no-store Claude startup still runs native's bounded caller discovery.
// Its result can produce a warning, but cannot supply a pane or create storage.
func TestClaudeStartupDiscoversDefaultCallerWithoutStore(t *testing.T) {
	for _, tc := range []struct {
		name     string
		source   string
		locators map[string]string
		err      error
		discover bool
		warn     bool
	}{
		{name: "stalled discovery", source: "startup", err: context.DeadlineExceeded, discover: true, warn: true},
		{name: "no pane", source: "startup", err: errors.New("no default server"), discover: true},
		{name: "observed pane cannot supply context", source: "startup", discover: true},
		{name: "tmux locator", source: "startup", locators: map[string]string{"TMUX": "/tmp/private-test,42,0"}},
		{name: "pty locator", source: "startup", locators: map[string]string{"TMT_PTY_PANE": "member"}},
		{name: "resume", source: "resume"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			root := home.Root{Dir: dir, Database: filepath.Join(dir, home.DatabaseName)}
			reader, writer, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			payload := `{"hook_event_name":"SessionStart","source":"` + tc.source + `","session_id":"fixture-session"}`
			if _, err := writer.WriteString(payload); err != nil {
				writer.Close()
				t.Fatal(err)
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}

			calls := 0
			app := application{stdin: reader, hookStarted: time.Now(), caller: callerSelector{
				lookup: func(key string) (string, bool) { value, ok := tc.locators[key]; return value, ok },
				discover: func(ctx context.Context, socket string, serverPID uint64, pane string, pid int) (tmux.PaneSnapshot, error) {
					calls++
					deadline, bounded := ctx.Deadline()
					if !bounded || !deadline.After(time.Now()) || socket != "" || serverPID != 0 || pane != "" || pid != os.Getpid() {
						t.Fatalf("default discovery arguments: bounded=%v socket=%q serverPID=%d pane=%q pid=%d", bounded, socket, serverPID, pane, pid)
					}
					return tmux.PaneSnapshot{Pane: ports.PaneRef{Server: "/tmp/private-test-probe", PaneID: "%9"}}, tc.err
				},
				probe: func(context.Context, ports.PaneRef) (core.EndpointProbe, error) {
					t.Fatal("unexpected pane probe without a database")
					return core.EndpointProbe{}, nil
				},
			}}
			var stdout, stderr bytes.Buffer
			status := app.runHookParent(t.Context(), root, invocation{operands: []string{"claude"}}, &stdout, &stderr)
			wantWarning := ""
			if tc.warn {
				wantWarning = flavor.Binary + ": lifecycle context unavailable; continuing without context.\n"
			}
			wantCalls := 0
			if tc.discover {
				wantCalls = 1
			}
			if calls != wantCalls || status != 0 || stdout.Len() != 0 || stderr.String() != wantWarning {
				t.Fatalf("discovery=%d want %d, exit=%d, stdout=%q, stderr=%q want %q", calls, wantCalls, status, stdout.String(), stderr.String(), wantWarning)
			}
			if _, err := os.Lstat(root.Database); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("database should be absent, stat error = %v", err)
			}
		})
	}
}

// Hold the flusher's writer past the ordinary 500 ms busy timeout. Both
// commits must take their wait from the callback's deadline instead. That
// deadline is far away here, so a slow machine cannot spend it between them;
// TestHookWorkDeadlineMatchesNative owns its real length.
func TestEmbeddedCodexResumeWaitsForFlusher(t *testing.T) {
	root := callerSessionRoot(t)
	flusher, err := storage.OpenHookFlusher(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer flusher.Close()
	owner := core.ProcessIncarnation{PID: 601, StartIdentity: "owner"}
	main := core.ProcessIncarnation{PID: 602, StartIdentity: "child"}
	intent := ports.LaunchIntent{Expected: mustCallerSessionBinding(t, root), Driver: core.DriverCodex, Owner: owner, CreatedAtMs: 2500, ExpiresAtMs: 3000}
	err = flusher.Write(t.Context(), func(tx ports.StoreTx) error {
		if ok, err := tx.Bindings().CreateLaunchIntent(intent); err != nil || !ok {
			return fmt.Errorf("intent = %t, %v", ok, err)
		}
		if b, err := tx.Bindings().AdmitLaunch(ports.LaunchAdmission{Intent: intent, Runtime: main, ObservedAtMs: 2800}); err != nil || b == nil {
			return fmt.Errorf("admission = %v, %v", b, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	evidence := codexHookEvidence{owner: owner, main: main, mode: core.ResumeRuntimeEmbedded}
	for i, transition := range []codex.HookTransition{codex.HookStarted, codex.HookEnded} {
		evidence.expected = mustCallerSessionBinding(t, root)
		evidence.observedAt = uint64(2850 + 50*i)
		if ok, err := commitCodexHook(t.Context(), flusher, codex.LifecycleHook{Transition: transition, Session: "first"}, evidence, false); err != nil || !ok {
			t.Fatalf("%s = %t, %v", transition, ok, err)
		}
	}
	evidence.observedAt = 3010
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	store, err := openExistingHookStore(ctx, root)
	if err != nil || store == nil {
		t.Fatalf("open hook store: %v", err)
	}
	defer store.Close()
	var snap *core.ResumeSnapshot
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		snap, err = tx.Bindings().ReadResume(intent.Expected.IdentityID)
		return err
	}); err != nil || snap == nil || snap.PriorBinding == nil || snap.PriorBinding.Session.RuntimeState != "unknown" {
		t.Fatalf("ended snapshot = %+v, %v", snap, err)
	}
	adoption := ports.InitialSessionAdoption{Expected: *snap.PriorBinding, Fence: snap.Fence, Driver: core.DriverCodex,
		Runtime: main, ProviderSession: "next", ObservedAtMs: 3000}
	done := make(chan error, 1)
	err = flusher.Write(ctx, func(ports.StoreTx) error {
		go func() {
			ok, err := commitVerifiedHookSession(ctx, store, adoption, true)
			if err == nil && !ok {
				err = errors.New("verified resume refused")
			}
			done <- err
		}()
		select {
		case err := <-done:
			return fmt.Errorf("learning finished under writer lock: %v", err)
		case <-time.After(650 * time.Millisecond):
			return nil
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	evidence.expected = mustCallerSessionBinding(t, root)
	if evidence.expected.Session.RuntimeState != "running" {
		t.Fatal("verified session did not restore lifecycle admission")
	}
	resume := codex.LifecycleHook{Transition: codex.HookResumed, Session: "next"}
	if ok, err := commitCodexHook(ctx, store, resume, evidence, true); err != nil || !ok {
		t.Fatalf("resume = %t, %v", ok, err)
	}
	state := mustCallerSessionBinding(t, root).Session
	if state.RuntimeState != "running" || state.LastTransition == nil || *state.LastTransition != "resumed" || state.ProviderSessionID == nil || *state.ProviderSessionID != "next" {
		t.Fatalf("after resume: %+v", state)
	}
}
