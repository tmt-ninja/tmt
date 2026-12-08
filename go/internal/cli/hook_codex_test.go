package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestClassifyCodexLifecycleDistinguishesDeferredAndInvalidEvents(t *testing.T) {
	for _, tc := range []struct {
		body string
		want codex.HookTransition
		err  bool
	}{
		{`{"hook_event_name":"SessionStart","source":"startup","session_id":"old"}`, codex.HookStarted, false},
		{`{"hook_event_name":"SessionStart","source":"resume","session_id":"new"}`, codex.HookResumed, false},
		{`{"hook_event_name":"SessionEnd","session_id":"old"}`, codex.HookEnded, false},
		{`{"hook_event_name":"SessionStart","source":"clear","session_id":"new"}`, codex.HookCleared, false},
		{`{"hook_event_name":"SessionStart","source":"compact","session_id":"new"}`, codex.HookCompacted, false},
		{`{"hook_event_name":"SessionStart","source":"fork","session_id":"new"}`, codex.HookForked, false},
		{`{"hook_event_name":"UserPromptSubmit","session_id":"old","turn_id":"turn"}`, "", false},
		{`{"hook_event_name":"Stop","session_id":"old","turn_id":"turn","stop_hook_active":true}`, "", false},
		{`{"hook_event_name":"Interrupt"}`, "", false},
		{`{"hook_event_name":"UserPromptSubmit","session_id":"old"}`, "", false},
		{`{"hook_event_name":"UserPromptSubmit"}`, "", true},
		{`{"hook_event_name":"SessionStart","source":"unknown","session_id":"new"}`, "", true},
		{`{"hook_event_name":"SessionEnd"}`, "", true},
	} {
		got, ok, err := classifyCodexLifecycle([]byte(tc.body))
		if got.Transition != tc.want || ok != (tc.want != "") || (err != nil) != tc.err {
			t.Errorf("classify %s = %+v, %t, %v", tc.body, got, ok, err)
		}
	}
}

type codexHookProofFunc func(core.Binding, runtime.Incarnation, int) (runtime.Incarnation, error)

func (f codexHookProofFunc) ProveEmbeddedCodexHook(_ context.Context, _ core.Identity, binding core.Binding,
	_ core.EndpointProbe, owner runtime.Incarnation, caller int,
) (runtime.Incarnation, error) {
	return f(binding, owner, caller)
}

// The native provider_end_then_start_turns_over_the_same_embedded_process test
// rejects the old SessionEnd after the same process starts a different thread.
func TestPrepareCodexHookPinsEndToExactThreadAndLaunch(t *testing.T) {
	identities, identity, _ := requestIdentitiesFixture()
	server := core.ServerEvidence{Host: "tmux", ID: "test-server", Socket: "/tmp/private-test", PID: 42, StartTime: "1700000000"}
	owner := core.ProcessIncarnation{PID: 62, StartIdentity: hookStart}
	main := core.ProcessIncarnation{PID: 63, StartIdentity: hookStart}
	binding := core.Binding{ID: "test-binding", IdentityID: identity.ID, Server: server, PaneID: "%1", PanePID: 60,
		PaneIncarnation: new(hookStart),
		Session:         core.BindingSessionState{RuntimeState: "running", Runtime: &main, LaunchOwner: &owner, ProviderSessionID: new("next")},
	}
	store := callerTestStore{tx: callerTestTx{
		identityTxFake: identityTxFake{records: identities.records}, bindings: callerBindingRepo{row: binding},
	}}
	claim := callerClaim{}
	claim.pane.PaneID = binding.PaneID
	probe := core.EndpointProbe{Server: server}
	calls := 0
	proof := codexHookProofFunc(func(expected core.Binding, observedOwner runtime.Incarnation, caller int) (runtime.Incarnation, error) {
		calls++
		if expected.ID != binding.ID || observedOwner.PID != int(owner.PID) || observedOwner.Start != owner.StartIdentity || caller != 64 {
			t.Fatalf("unexpected proof inputs: %+v, %+v, %d", expected, observedOwner, caller)
		}
		return runtime.Incarnation{PID: int(main.PID), Start: main.StartIdentity}, nil
	})
	event := codex.LifecycleHook{Transition: codex.HookEnded, Session: "old"}
	if got, err := prepareCodexHook(t.Context(), store, nil, claim, probe, proof, 64, event); got != nil || !errors.Is(err, errCodexHookUnavailable) {
		t.Fatalf("stale End = %+v, %v", got, err)
	}
	event.Session = "next"
	got, err := prepareCodexHook(t.Context(), store, nil, claim, probe, proof, 64, event)
	if err != nil || got == nil || got.expected.ID != binding.ID || got.main != main || got.owner != owner || got.observedAt == 0 {
		t.Fatalf("exact End = %+v, %v", got, err)
	}
	scope := &hookCoordinates{BindingID: binding.ID, IdentityID: binding.IdentityID, Owner: owner}
	pending := store
	pending.tx.bindings.row.Session = core.BindingSessionState{RuntimeState: "unknown"}
	if got, err := prepareCodexHook(t.Context(), pending, scope, claim, probe, proof, 64, event); err != nil || got == nil || got.main != main {
		t.Fatalf("End before admission = %+v, %v", got, err)
	}
	drift := &hookCoordinates{BindingID: "replacement", IdentityID: binding.IdentityID, Owner: owner}
	if got, err := prepareCodexHook(t.Context(), store, drift, claim, probe, proof, 64, event); got != nil || err != nil || calls != 3 {
		t.Fatalf("replacement binding = %+v, %v, proof calls %d", got, err, calls)
	}
	ended := store
	ended.tx.bindings.row.Session.RuntimeState = "unknown"
	ended.tx.bindings.row.Session.LastTransition = new("ended")
	prompt := codex.LifecycleHook{Session: event.Session}
	evidence, err := prepareCodexHook(t.Context(), ended, scope, claim, probe, proof, 64, prompt)
	if err != nil || evidence == nil || exactCodexActivitySession(*evidence, prompt.Session) {
		t.Fatalf("post-end prompt evidence = %+v, %v, want a quiet non-current session", evidence, err)
	}
	start := codex.LifecycleHook{Transition: codex.HookStarted, Session: event.Session}
	if got, err := prepareCodexHook(t.Context(), ended, scope, claim, probe, proof, 64, start); got != nil || !errors.Is(err, errCodexHookUnavailable) {
		t.Fatalf("post-end lifecycle start = %+v, %v, want lifecycle refusal", got, err)
	}
}

// Native's host rejection, decode failure and turn-end refusal paths must never
// leak a veto or initialize provider state.
func TestCodexLifecycleProviderReportAndExistingStoreGate(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), hookBudget)
	defer cancel()
	dir := filepath.Join(t.TempDir(), "absent")
	root := home.Root{Dir: dir, Database: filepath.Join(dir, home.DatabaseName)}
	for _, tc := range []struct {
		name          string
		body          string
		wantErr       bool
		wantProbes    int
		codexAncestor bool
	}{
		{"invalid SessionStart", `{"hook_event_name":"SessionStart","source":"future","session_id":"fixture"}`, true, 0, false},
		{"malformed Stop", `{"hook_event_name":"Stop"}`, false, 0, false},
		{"deferred prompt", `{"hook_event_name":"UserPromptSubmit","session_id":"fixture","turn_id":"turn"}`, false, 0, false},
		{"missing store without Codex ancestor", `{"hook_event_name":"SessionStart","source":"startup","session_id":"fixture"}`, false, 1, false},
		{"missing store with Codex ancestor", `{"hook_event_name":"SessionStart","source":"startup","session_id":"fixture"}`, false, 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := map[string]string{"TMUX": "/tmp/private-test,42,0", "TMUX_PANE": "%9"}
			probes, inventoryReads, argvReads := 0, 0, 0
			self := os.Getpid()
			ancestor := self + 1
			rows := fmt.Sprintf("%d 1 tmt\n", self)
			if tc.codexAncestor {
				rows = fmt.Sprintf("%d %d tmt\n%d 1 codex\n", self, ancestor, ancestor)
			}
			app := application{caller: callerSelector{
				ancestry: digestWorkerRun(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
					switch {
					case spec.Path == "/bin/ps" && slices.Equal(spec.Args, []string{"-A", "-o", "pid=,ppid=,comm="}):
						inventoryReads++
						return ports.Bounded{Stdout: []byte(rows)}, nil
					case tc.codexAncestor && spec.Path == "/bin/ps" &&
						slices.Equal(spec.Args, []string{"-o", "args=", "-p", strconv.Itoa(ancestor)}):
						argvReads++
						return ports.Bounded{Stdout: []byte("codex --profile fixture")}, nil
					default:
						t.Fatalf("unexpected caller ancestry probe: %s %v", spec.Path, spec.Args)
						return ports.Bounded{}, nil
					}
				}),
				lookup: func(key string) (string, bool) {
					value, ok := env[key]
					return value, ok
				},
				probe: func(_ context.Context, pane ports.PaneRef) (core.EndpointProbe, error) {
					probes++
					return core.EndpointProbe{
						State:  core.EndpointProbeLive,
						Server: core.ServerEvidence{Host: "tmux", Socket: pane.Server, ID: "fixture", PID: 42, StartTime: "1700000000"},
						Panes:  []core.PaneObservation{{ID: pane.PaneID, PID: 45}},
					}, nil
				},
			}}
			var stdout, stderr bytes.Buffer
			report := app.runCodexLifecycle(ctx, root, []byte(tc.body), nil)
			status := output.Publish(&stdout, &stderr, report, false)
			want := ""
			if tc.wantErr {
				want = flavor.Binary + ": lifecycle context unavailable; continuing without context.\n"
			}
			if status != 0 || stdout.Len() != 0 || stderr.String() != want || probes != tc.wantProbes {
				t.Fatalf("status = %d, stdout = %q, stderr = %q, probes = %d", status, &stdout, &stderr, probes)
			}
			wantInventory, wantArgv := 0, 0
			if tc.wantProbes != 0 {
				wantInventory = 1
			}
			if tc.codexAncestor {
				wantArgv = 1
			}
			if inventoryReads != wantInventory || argvReads != wantArgv {
				t.Fatalf("fixture ancestry reads = %d inventory, %d argv, want %d and %d", inventoryReads, argvReads, wantInventory, wantArgv)
			}
			if _, err := os.Stat(root.Dir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("callback created the missing state root: %v", err)
			}
		})
	}
}

func TestCodexStartWarnsForEmptyScopedBinding(t *testing.T) {
	const (
		start      = `{"hook_event_name":"SessionStart","source":"startup","session_id":"fixture"}`
		resume     = `{"hook_event_name":"SessionStart","source":"resume","session_id":"fixture"}`
		end        = `{"hook_event_name":"SessionEnd","session_id":"fixture"}`
		generation = "40000000-0000-4000-8000-000000000001"
	)
	for _, row := range []struct {
		name, body string
		env        map[string]string
		warn       bool
	}{
		{"start with empty binding", start, map[string]string{codexChannelBindingEnv: "", codexChannelGenerationEnv: generation}, true},
		{"resume with both empty", resume, map[string]string{codexChannelBindingEnv: "", codexChannelGenerationEnv: ""}, true},
		{"empty binding without generation", start, map[string]string{codexChannelBindingEnv: ""}, false},
		{"generation without binding", start, map[string]string{codexChannelGenerationEnv: generation}, false},
		{"known binding with empty generation", start, map[string]string{codexChannelBindingEnv: generation, codexChannelGenerationEnv: ""}, false},
		{"end with empty binding", end, map[string]string{codexChannelBindingEnv: "", codexChannelGenerationEnv: generation}, false},
		{"start with malformed binding", start, map[string]string{codexChannelBindingEnv: "not-a-uuid", codexChannelGenerationEnv: generation}, true},
		{"start with malformed binding without generation", start, map[string]string{codexChannelBindingEnv: "not-a-uuid"}, false},
		{"end with malformed binding", end, map[string]string{codexChannelBindingEnv: "not-a-uuid", codexChannelGenerationEnv: generation}, false},
		{"start with uppercase UUID digits", start, map[string]string{codexChannelBindingEnv: "40000000-0000-4000-8000-00000000000A", codexChannelGenerationEnv: generation}, false},
		{"start with simple UUID", start, map[string]string{codexChannelBindingEnv: "4000000000004000800000000000000a", codexChannelGenerationEnv: generation}, false},
		{"start with braced UUID", start, map[string]string{codexChannelBindingEnv: "{40000000-0000-4000-8000-00000000000a}", codexChannelGenerationEnv: generation}, false},
		{"start with UUID URN", start, map[string]string{codexChannelBindingEnv: "urn:uuid:40000000-0000-4000-8000-00000000000a", codexChannelGenerationEnv: generation}, false},
		{"start with non-native UUID URN prefix", start, map[string]string{codexChannelBindingEnv: "URN:UUID:40000000-0000-4000-8000-00000000000a", codexChannelGenerationEnv: generation}, true},
	} {
		t.Run(row.name, func(t *testing.T) {
			reader, writer, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			_, writeErr := writer.WriteString(row.body)
			if err := errors.Join(writeErr, writer.Close()); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(t.TempDir(), "absent")
			t.Setenv(home.EnvHome, dir)
			root := home.Root{Dir: dir, Database: filepath.Join(dir, home.DatabaseName)}
			app := application{stdin: reader, caller: callerSelector{
				lookup: func(key string) (string, bool) { value, ok := row.env[key]; return value, ok },
				probe: func(context.Context, ports.PaneRef) (core.EndpointProbe, error) {
					t.Fatal("invalid channel scope reached a host probe")
					return core.EndpointProbe{}, nil
				},
			}}
			var stdout, stderr bytes.Buffer
			status := app.runHookParent(t.Context(), root, invocation{operands: []string{"codex"}}, &stdout, &stderr)
			want := ""
			if row.warn {
				want = flavor.Binary + ": lifecycle context unavailable; continuing without context.\n"
			}
			if status != 0 || stdout.Len() != 0 || stderr.String() != want {
				t.Fatalf("status %d, stdout %q, stderr %q, want stderr %q", status, &stdout, &stderr, want)
			}
			if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("callback created the missing state root: %v", err)
			}
		})
	}
}

func TestCodexPromptAndTurnEndRejectEmptyScopedBinding(t *testing.T) {
	for _, row := range []struct {
		name, payload, binding string
		failed, turnEnd, warns bool
	}{
		{"prompt without turn", `{"hook_event_name":"UserPromptSubmit","session_id":"thread"}`, "", true, false, true},
		{"stop without turn", `{"hook_event_name":"Stop","session_id":"thread","transcript_path":null}`, "", true, true, false},
		{"interrupt with turn", `{"hook_event_name":"Interrupt","session_id":"thread","turn_id":"turn"}`, "", true, true, false},
		{"malformed stop envelope", `{"hook_event_name":"Stop","session_id":"thread","transcript_path":42}`, "", false, true, false},
		{"prompt with malformed binding", `{"hook_event_name":"UserPromptSubmit","session_id":"thread"}`, "not-a-uuid", true, false, true},
		{"stop with malformed binding", `{"hook_event_name":"Stop","session_id":"thread","transcript_path":null}`, "not-a-uuid", true, true, false},
		{"interrupt with malformed binding", `{"hook_event_name":"Interrupt","session_id":"thread","turn_id":"turn"}`, "not-a-uuid", true, true, false},
	} {
		t.Run(row.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "absent")
			t.Setenv(home.EnvHome, dir)
			root := home.Root{Dir: dir, Database: filepath.Join(dir, home.DatabaseName)}
			reader, writer, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			_, writeErr := writer.WriteString(row.payload)
			if err := errors.Join(writeErr, writer.Close()); err != nil {
				t.Fatal(err)
			}
			env := map[string]string{
				codexChannelBindingEnv:    row.binding,
				codexChannelGenerationEnv: "40000000-0000-4000-8000-000000000001",
			}
			app := application{stdin: reader, caller: callerSelector{
				lookup: func(key string) (string, bool) { value, ok := env[key]; return value, ok },
				probe: func(context.Context, ports.PaneRef) (core.EndpointProbe, error) {
					t.Fatal("invalid channel binding reached a host probe")
					return core.EndpointProbe{}, nil
				},
			}}
			run := app.observeHook(t.Context(), root, invocation{operands: []string{"codex"}}, false)
			var stdout, stderr bytes.Buffer
			status := publish(&stdout, &stderr, run.report, false)
			want := ""
			if row.warns {
				want = flavor.Binary + ": lifecycle context unavailable; continuing without context.\n"
			}
			if run.failed != row.failed || run.turnEnd != row.turnEnd || status != 0 ||
				stdout.Len() != 0 || stderr.String() != want {
				t.Fatalf("failed=%t turnEnd=%t status=%d stdout=%q stderr=%q; want failed=%t turnEnd=%t status=0 empty stdout stderr=%q",
					run.failed, run.turnEnd, status, &stdout, &stderr, row.failed, row.turnEnd, want)
			}
			if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("callback created the missing state root: %v", err)
			}
		})
	}
}

type codexHookWriteStore struct {
	ports.Store
	ports.StoreTx
	ports.BindingRepo
	observe func(ports.CodexHookObservation) (bool, error)
}

func (s codexHookWriteStore) Write(_ context.Context, fn func(ports.StoreTx) error) error {
	return fn(s)
}

func (s codexHookWriteStore) Bindings() ports.BindingRepo { return s }

func (s codexHookWriteStore) ObserveCodexHook(observation ports.CodexHookObservation) (bool, error) {
	return s.observe(observation)
}

func TestCommitCodexHookPinsTypedObservationAndPropagatesStorageFailure(t *testing.T) {
	evidence := codexHookEvidence{
		expected:   core.Binding{ID: "fixture"},
		owner:      core.ProcessIncarnation{PID: 61, StartIdentity: hookStart},
		main:       core.ProcessIncarnation{PID: 62, StartIdentity: hookStart},
		observedAt: 1700000000123, mode: core.ResumeRuntimeEmbedded,
	}
	for _, tc := range []struct {
		event codex.HookTransition
		kind  core.CodexHookKind
	}{
		{codex.HookStarted, core.CodexHookStarted},
		{codex.HookResumed, core.CodexHookResumed},
		{codex.HookEnded, core.CodexHookEnded},
		{codex.HookCleared, core.CodexHookCleared},
		{codex.HookCompacted, core.CodexHookCompacted},
		{codex.HookForked, core.CodexHookForked},
	} {
		for _, failure := range []error{nil, errors.New("injected transaction failure")} {
			calls := 0
			store := codexHookWriteStore{observe: func(observation ports.CodexHookObservation) (bool, error) {
				calls++
				want := ports.CodexHookObservation{
					Expected: evidence.expected, Owner: evidence.owner, Runtime: evidence.main,
					Session: "thread", Model: "fixture-model", Kind: tc.kind,
					Mode: core.ResumeRuntimeEmbedded, ObservedAtMs: evidence.observedAt,
				}
				if observation != want {
					t.Fatalf("typed observation = %+v, want %+v", observation, want)
				}
				return false, failure
			}}
			event := codex.LifecycleHook{Transition: tc.event, Session: "thread", Model: new("fixture-model")}
			committed, err := commitCodexHook(t.Context(), store, event, evidence, false)
			if committed || !errors.Is(err, failure) || calls != 1 {
				t.Fatalf("%s commit = %v, writer calls = %d", tc.event, err, calls)
			}
		}
	}
}

func TestSharedCodexResumeRequiresGoneIncarnation(t *testing.T) {
	prior := runtime.Incarnation{PID: 42, Start: "ps-v1:Mon Jan 1 00:00:00 2024"}
	shared := core.ProcessIncarnation{PID: 43, StartIdentity: "ps-v1:Tue Jan 2 00:00:00 2024"}
	for _, tc := range []struct {
		name        string
		observation runtime.Observation
		wantResume  bool
	}{
		{name: "live", observation: runtime.Observation{State: runtime.Alive, Incarnation: prior}},
		{name: "stopped", observation: runtime.Observation{State: runtime.Suspended, Incarnation: prior}},
		{name: "unknown", observation: runtime.Observation{State: runtime.Unknown}},
		{name: "gone", observation: runtime.Observation{State: runtime.Gone}, wantResume: true},
		{name: "reused PID", observation: runtime.Observation{State: runtime.Alive,
			Incarnation: runtime.Incarnation{PID: prior.PID, Start: "ps-v1:Tue Jan 2 00:00:00 2024"}}, wantResume: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session := "thread"
			expected := core.BindingSessionState{RuntimeState: "unknown", LastTransition: new("ended"), ProviderSessionID: &session,
				Runtime: &core.ProcessIncarnation{PID: uint64(prior.PID), StartIdentity: prior.Start}}
			write := ports.IndependentSessionCommit{Expected: core.Binding{Session: expected}, ProviderSession: session}
			if got := proposeMovedSharedCodexStart(&write, shared, prior, tc.observation, core.LaunchTransitionResumed); got != tc.wantResume {
				t.Fatalf("resume proposal = %t, want %t", got, tc.wantResume)
			}
			if tc.wantResume {
				if write.Refusal != nil || write.Next.Runtime == nil || *write.Next.Runtime != shared ||
					write.Next.LastTransition == nil || *write.Next.LastTransition != string(core.LaunchTransitionResumed) {
					t.Fatalf("shared Resume result = %+v", write)
				}
			} else if write.Refusal == nil || *write.Refusal != ports.StartRefusalSharedRuntime ||
				write.Next != (core.BindingSessionState{}) {
				t.Fatalf("refusal did not preserve the prior key: %+v", write)
			}
		})
	}
}

func TestSameProcessSharedCodexStartProposal(t *testing.T) {
	runtime := core.ProcessIncarnation{PID: 43, StartIdentity: "ps-v1:app-server"}
	for _, transition := range []core.LaunchTransition{
		core.LaunchTransitionResumed, core.LaunchTransitionStarted, core.LaunchTransitionCleared, core.LaunchTransitionForked,
	} {
		for _, row := range []struct {
			state, last string
			want        bool
		}{
			{"running", "compacted", true},
			{"unknown", "ended", true},
			{"ended", "ended", false},
		} {
			t.Run(string(transition)+"/"+row.state, func(t *testing.T) {
				session := "thread"
				state := core.BindingSessionState{RuntimeState: row.state, LastTransition: &row.last,
					ProviderSessionID: &session, Runtime: &runtime}
				write := ports.IndependentSessionCommit{Expected: core.Binding{Session: state}, ProviderSession: session}
				if got := proposeSameProcessSharedCodexStart(&write, runtime, transition); got != row.want {
					t.Fatalf("Resume proposal = %t, want %t", got, row.want)
				}
				if row.want {
					next := write.Next
					if write.Refusal != nil || next.RuntimeState != "running" || next.LastTransition == nil ||
						*next.LastTransition != string(transition) || next.Runtime == nil || *next.Runtime != runtime ||
						next.ProviderSessionID == nil || *next.ProviderSessionID != session || next.LaunchOwner != nil {
						t.Fatalf("same-process start must keep its ownerless key: %+v", write)
					}
				} else if write.Refusal == nil || *write.Refusal != ports.StartRefusalAdmissionRefused ||
					write.Next != (core.BindingSessionState{}) {
					t.Fatalf("expected admission refusal without a replacement: %+v", write)
				}
			})
		}
	}
}

func TestOwnerlessSharedCodexStartSelectsCompactionButNotEnd(t *testing.T) {
	if !ownerlessSharedCodexStart(codex.HookCompacted) || ownerlessSharedCodexStart(codex.HookEnded) {
		t.Fatal("Compact must reach the shared start refusal path and End must stay outside it")
	}
}

func TestMovedSharedCodexStartRequiresGoneIncumbent(t *testing.T) {
	prior := runtime.Incarnation{PID: 42, Start: "ps-v1:Mon Jan 1 00:00:00 2024"}
	shared := core.ProcessIncarnation{PID: 43, StartIdentity: "ps-v1:Tue Jan 2 00:00:00 2024"}
	thread := "thread"
	expected := core.BindingSessionState{RuntimeState: "unknown", LastTransition: new("ended"), ProviderSessionID: &thread,
		Runtime: &core.ProcessIncarnation{PID: uint64(prior.PID), StartIdentity: prior.Start}}
	for _, row := range []struct {
		name        string
		transition  core.LaunchTransition
		observation runtime.Observation
		refusal     ports.StartRefusalReason
	}{
		{"Started after Gone", core.LaunchTransitionStarted, runtime.Observation{State: runtime.Gone}, ""},
		{"Started over suspended", core.LaunchTransitionStarted, runtime.Observation{State: runtime.Suspended, Incarnation: prior}, ports.StartRefusalSharedRuntime},
		{"Forked after Gone", core.LaunchTransitionForked, runtime.Observation{State: runtime.Gone}, ""},
		{"Forked over live", core.LaunchTransitionForked, runtime.Observation{State: runtime.Alive, Incarnation: prior}, ports.StartRefusalSharedRuntime},
		{"Cleared over live", core.LaunchTransitionCleared, runtime.Observation{State: runtime.Alive, Incarnation: prior}, ports.StartRefusalSharedRuntime},
		{"Cleared after Gone", core.LaunchTransitionCleared, runtime.Observation{State: runtime.Gone}, ports.StartRefusalAdmissionRefused},
		{"Compacted over live", core.LaunchTransitionCompacted, runtime.Observation{State: runtime.Alive, Incarnation: prior}, ports.StartRefusalSharedRuntime},
		{"Compacted over suspended", core.LaunchTransitionCompacted, runtime.Observation{State: runtime.Suspended, Incarnation: prior}, ports.StartRefusalSharedRuntime},
		{"Compacted with unknown liveness", core.LaunchTransitionCompacted, runtime.Observation{}, ports.StartRefusalSharedRuntime},
		{"Compacted after Gone", core.LaunchTransitionCompacted, runtime.Observation{State: runtime.Gone}, ports.StartRefusalAdmissionRefused},
	} {
		t.Run(row.name, func(t *testing.T) {
			write := ports.IndependentSessionCommit{Expected: core.Binding{Session: expected}, ProviderSession: thread}
			if got := proposeMovedSharedCodexStart(&write, shared, prior, row.observation, row.transition); got != (row.refusal == "") {
				t.Fatalf("proposal = %v, want refusal %q: %+v", got, row.refusal, write)
			}
			if row.refusal != "" {
				if write.Refusal == nil || *write.Refusal != row.refusal || write.Next != (core.BindingSessionState{}) {
					t.Fatalf("refusal did not preserve the prior key: %+v", write)
				}
			} else if write.Refusal != nil || write.Next.Runtime == nil || *write.Next.Runtime != shared ||
				write.Next.LastTransition == nil || *write.Next.LastTransition != string(row.transition) ||
				write.Next.ProviderSessionID == nil || *write.Next.ProviderSessionID != thread {
				t.Fatalf("%s did not move the exact thread: %+v", row.transition, write)
			}
		})
	}
}
