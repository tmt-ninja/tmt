package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/digest"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type hookCaptureFixture struct {
	input      ports.HookCapturePreparation
	event      *core.HookCaptureEvent
	commit     *core.HookCaptureEvent
	prepareErr error
}

func (f *hookCaptureFixture) PrepareHookCapture(_ context.Context, input ports.HookCapturePreparation) (*core.HookCaptureEvent, error) {
	f.input = input
	return f.event, f.prepareErr
}

func (f *hookCaptureFixture) CommitCapture(_ context.Context, event core.HookCaptureEvent) (core.HookCaptureReceipt, error) {
	f.commit = &event
	return core.HookCaptureReceipt{EventID: event.ID, Outcome: core.HookCaptureCommitted}, nil
}

func TestClaudeContinuedStopCommitsOnlyThePreparedExactCapture(t *testing.T) {
	capture := claude.StartupCapture{
		Binding: core.Binding{ID: "binding", IdentityID: "worker"},
		Owner:   core.ProcessIncarnation{PID: 42, StartIdentity: hookStart}, ObservedAtMs: 74,
	}
	runtime := core.ProcessIncarnation{PID: 44, StartIdentity: hookStart}
	stop := claude.Stop{Continuation: true, Session: "this-session", Final: &core.HookFinalText{Text: "the continuation", OriginalBytes: 16}}
	want := ports.HookCapturePreparation{
		Expected: capture.Binding, Owner: capture.Owner, Runtime: runtime, Driver: core.DriverClaude,
		ProviderSession: stop.Session, Continuation: true, Final: stop.Final, ObservedAtMs: capture.ObservedAtMs,
	}

	prepareFailure := errors.New("private capture preparation failed")
	for _, tc := range []struct {
		prepared bool
		err      error
	}{{}, {prepared: true}, {err: prepareFailure}} {
		store := &hookCaptureFixture{prepareErr: tc.err}
		if tc.prepared {
			store.event = &core.HookCaptureEvent{ID: "exact-prepared-event"}
		}
		dir := filepath.Join(t.TempDir(), "state")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		root := home.Root{Dir: dir, Database: filepath.Join(dir, flavor.DatabaseName)}
		got, err := (application{}).recordClaudeStop(t.Context(), root, store, capture, stop, runtime, false)
		if !errors.Is(err, tc.err) || got != tc.prepared || store.input != want {
			t.Fatalf("capture result = %t, %v, input = %+v, want %t, %v, %+v", got, err, store.input, tc.prepared, tc.err, want)
		}
		if tc.prepared {
			if store.commit == nil || *store.commit != *store.event {
				t.Fatalf("commit = %+v, want exact prepared event", store.commit)
			}
		} else if store.commit != nil {
			t.Fatalf("changed launch committed %+v", store.commit)
		}
	}
}

// Native provider_hook_command.rs::caller_check, caller_failure_detail and
// verified_digest_launch name only a confirmed failed verification check.
func TestClaudeDigestNamesOnlyProvedCallerAndBindingRefusals(t *testing.T) {
	identities, identity, _ := requestIdentitiesFixture()
	server := core.ServerEvidence{Host: "tmux", ID: "fixture", Socket: "/tmp/private-test", PID: 42, StartTime: "1700000000"}
	owner := core.ProcessIncarnation{PID: 43, StartIdentity: hookStart}
	bound := core.Binding{ID: "bound", IdentityID: identity.ID, Server: server, PaneID: "%9",
		Session: core.BindingSessionState{LaunchOwner: &owner}}
	scope := &core.HookCaptureLaunch{IdentityID: identity.ID, BindingID: "different", OwnerPID: owner.PID, OwnerStart: owner.StartIdentity}
	for _, tc := range []struct {
		name                                 string
		envPane, reported                    string
		full, marked, incomplete, noProcess  bool
		processErr, expireOnProcess          bool
		wantProcessProbes                    int
		binding                              core.Binding
		scope                                *core.HookCaptureLaunch
		probeErr                             error
		exhausted, ordinary, command, pinned bool
		failures, expireOnProbe, wantProbes  int
		wantRead                             bool
		refusal                              hookDigestRefusal
	}{
		{name: "unbound exact endpoint", envPane: "%9", wantProbes: 1, wantRead: true, refusal: "launch:caller"},
		{name: "full proof unmarked", envPane: "%9", full: true, reported: "+90000003", wantProbes: 1,
			wantRead: true, wantProcessProbes: 2, refusal: "launch:caller"},
		{name: "full proof marked", envPane: "%9", full: true, marked: true, wantProbes: 1,
			wantRead: true, wantProcessProbes: 2, refusal: "launch:caller"},
		{name: "full proof wrong reported PID", envPane: "%9", full: true, reported: "90000004", wantProbes: 1,
			wantRead: true, wantProcessProbes: 2, refusal: "launch:caller:process"},
		{name: "full proof explicit process error", envPane: "%9", full: true, processErr: true, wantProbes: 1,
			wantRead: true, wantProcessProbes: 1, refusal: "launch:caller:process"},
		{name: "full proof expired process probe", envPane: "%9", full: true, processErr: true, expireOnProcess: true,
			wantProbes: 1, wantRead: true, wantProcessProbes: 1, refusal: "launch:deadline"},
		{name: "full proof incomplete pane", envPane: "%9", full: true, incomplete: true, wantProbes: 1, wantRead: true},
		{name: "full proof no process evidence", envPane: "%9", full: true, noProcess: true, wantProbes: 1,
			wantRead: true, wantProcessProbes: 1, refusal: "launch:caller:process"},
		{name: "ordinary exact unbound endpoint stays one shot", envPane: "%9", ordinary: true, wantProbes: 1,
			wantRead: true, refusal: "launch:caller"},
		{name: "supplied binding differs", envPane: "%9", binding: bound, scope: scope, wantProbes: 1, wantRead: true, refusal: "launch:binding"},
		{name: "discovery found no owner", envPane: "%9", binding: core.Binding{ID: bound.ID, IdentityID: identity.ID, Server: server, PaneID: "%9"}, wantProbes: 1, wantRead: true, refusal: "launch:binding"},
		{name: "exhausted endpoint probe", envPane: "%9", probeErr: context.DeadlineExceeded, exhausted: true, wantProbes: 1, refusal: "launch:deadline"},
		{name: "collapsed selector at deadline", envPane: "malformed", exhausted: true},
		{name: "explicit nonretryable probe failure", envPane: "%9", probeErr: errors.New("private probe failure"),
			wantProbes: 1, refusal: "launch:caller_probe"},
		{name: "later session proof unavailable", envPane: "%9", binding: bound, wantProbes: 1, wantRead: true},
		{name: "missing pane then recovery", envPane: "%9", failures: 1, wantProbes: 2, wantRead: true, refusal: "launch:caller"},
		{name: "command failure then recovery", envPane: "%9", command: true, failures: 1, wantProbes: 2, wantRead: true, refusal: "launch:caller"},
		{name: "command retry exhausts deadline", envPane: "%9", command: true, failures: 2, expireOnProbe: 2,
			wantProbes: 2, refusal: "launch:deadline"},
		{name: "missing pane retry exhausts deadline", envPane: "%9", failures: 2, expireOnProbe: 2, wantProbes: 2, refusal: "launch:deadline"},
		{name: "pinned caller pane PID changes", pinned: true, wantProbes: 1, refusal: "launch:caller:pane"},
		{name: "expired pinned pane PID change", pinned: true, expireOnProbe: 1, wantProbes: 1, refusal: "launch:deadline"},
		{name: "ordinary missing pane is one shot", envPane: "%9", ordinary: true, failures: 1, wantProbes: 1},
		{name: "ordinary command failure is one shot", envPane: "%9", ordinary: true, command: true, failures: 1, wantProbes: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deadline := time.Now().Add(time.Second)
			if tc.exhausted {
				deadline = time.Now().Add(-time.Second)
			}
			ctx := &agyDigestProbeDeadline{Context: t.Context(), deadline: deadline}
			probes, resolutions, discoveries := 0, 0, 0
			claimChecks := 0
			env := map[string]string{"TMUX": server.Socket + ",42,0", "TMUX_PANE": tc.envPane}
			if tc.reported != "" {
				env["CLAUDE_PID"] = tc.reported
			}
			if tc.pinned {
				delete(env, "TMUX_PANE")
			}
			ref := ports.PaneRef{Server: server.Socket, PaneID: "%9"}
			app := application{caller: callerSelector{
				lookup: func(key string) (string, bool) {
					if key == "TMUX" {
						resolutions++
					}
					value, ok := env[key]
					return value, ok
				},
				discover: func(_ context.Context, socket string, pid uint64, pane string, _ int) (tmux.PaneSnapshot, error) {
					// The callback's one check of its supplied claim (native
					// observed_hook_pane :1153, one display-message) is answered
					// with the claimed pane, once; every other discovery is still
					// refused below.
					if pane == ref.PaneID && socket == server.Socket && pid == server.PID {
						if claimChecks++; claimChecks > 1 {
							t.Fatalf("the supplied claim was checked %d times", claimChecks)
						}
						return tmux.PaneSnapshot{Pane: ref, Server: server}, nil
					}
					discoveries++
					if !tc.pinned || discoveries != 1 || socket != server.Socket || pid != server.PID || pane != "" {
						t.Fatalf("unexpected discovery for socket %q, PID %d, pane %q", socket, pid, pane)
					}
					return tmux.PaneSnapshot{Pane: ref, Server: server, Process: core.ProcessIncarnation{PID: 43, StartIdentity: hookStart}}, nil
				},
				probe: func(probeCtx context.Context, actual ports.PaneRef) (core.EndpointProbe, error) {
					probes++
					gotDeadline, _ := probeCtx.Deadline()
					if actual != ref || probes > tc.wantProbes || !gotDeadline.Equal(deadline) {
						t.Fatalf("unexpected probe %d for %+v with deadline %v", probes, actual, gotDeadline)
					}
					if probes == tc.expireOnProbe {
						ctx.deadline = time.Now().Add(-time.Second)
					}
					if probes <= tc.failures && tc.command {
						client := tmux.Client{Path: "/fixture/tmux", Process: digestWorkerRun(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
							return ports.Bounded{ExitCode: 1}, nil
						})}
						_, err := client.ProbeBinding(probeCtx, ref)
						if !tmux.IsCommandFailure(err) {
							t.Fatalf("expected tmux command failure, got %v", err)
						}
						return core.EndpointProbe{}, err
					}
					probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: server}
					if probes > tc.failures {
						pane := core.PaneObservation{ID: ref.PaneID, PID: 44}
						if !tc.incomplete {
							pane.Incarnation = new(hookStart)
						}
						if tc.marked {
							pane.Marker = &core.BindingMarker{IdentityID: identity.ID, BindingID: bound.ID, ServerID: server.ID, PanePID: pane.PID}
						}
						probe.Panes = []core.PaneObservation{pane}
					}
					return probe, tc.probeErr
				},
			}}
			var store ports.Store = refusingHookStore{t: t}
			if tc.wantRead {
				store = callerTestStore{tx: callerTestTx{
					identityTxFake: identityTxFake{records: identities.records},
					bindings:       callerBindingRepo{row: tc.binding},
				}}
			}
			processProbes := 0
			runner := digestWorkerRun(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				processProbes++
				if processProbes <= tc.wantProcessProbes {
					switch {
					case slices.Equal(spec.Args, []string{"-A", "-o", "pid=,ppid=,comm="}):
						if tc.expireOnProcess {
							ctx.deadline = time.Now().Add(-time.Second)
						}
						if tc.processErr {
							return ports.Bounded{}, errors.New("private process probe failed")
						}
						if tc.noProcess {
							return ports.Bounded{Stdout: []byte("44 1 sh\n")}, nil
						}
						return ports.Bounded{Stdout: fmt.Appendf(nil, "%d 90000003 tmt-go\n90000003 44 claude\n44 1 sh\n", os.Getpid())}, nil
					case len(spec.Args) == 6 && spec.Args[1] == "90000003":
						return ports.Bounded{Stdout: []byte(strings.TrimPrefix(hookStart, "ps-v1:") + " S\n")}, nil
					}
				}
				t.Fatalf("unexpected process probe: %v", spec.Args)
				return ports.Bounded{}, nil
			})
			mode := claudeDigestBeforeCapture
			if tc.ordinary {
				mode = claudeOrdinaryStop
			} else if tc.full {
				mode = claudeDigestFullProof
			}
			_, main, err := app.proveClaudeStop(ctx, home.Root{}, store, claude.Stop{Session: "session"}, tc.scope, runner, mode)
			if resolutions != 1 || (discoveries == 1) != tc.pinned {
				t.Fatalf("caller resolved %d times, discoveries = %d", resolutions, discoveries)
			}
			var stderr bytes.Buffer
			if err != nil {
				if status := reportDigestWorkerFailure(&stderr, err); status != 1 {
					t.Fatalf("worker refusal status = %d", status)
				}
			}
			if main.PID != 0 || probes != tc.wantProbes || processProbes != tc.wantProcessProbes ||
				stderr.String() != string(tc.refusal) || (err != nil) != (tc.refusal != "") {
				t.Fatalf("main = %+v after %d pane and %d process probes, error = %v, stderr = %q, want %q",
					main, probes, processProbes, err, stderr.String(), tc.refusal)
			}
		})
	}
}

type claudeRememberedFixture struct {
	ports.Store
	callerTestTx
	callerBindingRepo
	t                      *testing.T
	inRead                 bool
	reads, rememberedReads int
	remembered             *core.ResumeSnapshot
	rememberedErr          error
	boundSnapshot          *core.ResumeSnapshot
	boundSession           string
	boundReads             int
	readFailure            func() error
	continued              int
}

func (f *claudeRememberedFixture) Read(_ context.Context, fn func(ports.StoreTx) error) error {
	f.reads++
	if f.readFailure != nil {
		return f.readFailure()
	}
	f.inRead = true
	defer func() { f.inRead = false }()
	return fn(f)
}

func (f *claudeRememberedFixture) Write(_ context.Context, fn func(ports.StoreTx) error) error {
	return fn(f)
}

func (f *claudeRememberedFixture) ContinueClaudeSession(event ports.OwnedSessionContinuation) (bool, error) {
	f.t.Helper()
	if f.inRead || f.reads != 1 || f.rememberedReads != 1 || !reflect.DeepEqual(event.Expected, f.row) ||
		f.remembered.Fence != event.PreferencesFence || f.continued != 0 ||
		*f.row.Session.LaunchOwner != event.Owner || *f.row.Session.Runtime != event.Runtime {
		f.t.Fatalf("unexpected continuation %+v after %d/%d reads and %d writes",
			event, f.reads, f.rememberedReads, f.continued)
	}
	f.continued++
	f.row.Session.RuntimeState, f.row.Session.ProviderSessionID = "running", &event.Session
	f.remembered.PriorBinding = &f.row
	f.remembered.Selected = &core.ResumeSession{Driver: core.DriverClaude, Mode: "default", ProviderSession: event.Session}
	return true, nil
}

func (f *claudeRememberedFixture) Bindings() ports.BindingRepo { return f }

func (f *claudeRememberedFixture) ReadResume(id core.IdentityID) (*core.ResumeSnapshot, error) {
	f.t.Helper()
	if !f.inRead || id != f.row.IdentityID {
		f.t.Fatalf("remembered lookup outside exact binding snapshot: %q", id)
	}
	f.rememberedReads++
	return f.remembered, f.rememberedErr
}

func (f *claudeRememberedFixture) ReadBoundResumeBySession(driver core.DriverName, session string) (*core.ResumeSnapshot, error) {
	f.t.Helper()
	if !f.inRead || driver != core.DriverCodex || session != f.boundSession || f.boundSession == "" {
		f.t.Fatalf("unexpected bound session lookup %q/%q", driver, session)
	}
	f.boundReads++
	return f.boundSnapshot, nil
}

type claudeContinuationFixture struct {
	ports.Store
	ports.StoreTx
	ports.BindingRepo

	t        *testing.T
	steps    *[]string
	event    ports.OwnedSessionContinuation
	fresh    *core.ResumeSnapshot
	changed  bool
	writeErr error
	readErr  error
}

func (f *claudeContinuationFixture) Bindings() ports.BindingRepo { return f }

func (f *claudeContinuationFixture) Write(_ context.Context, fn func(ports.StoreTx) error) error {
	*f.steps = append(*f.steps, "write")
	return fn(f)
}

func (f *claudeContinuationFixture) Read(_ context.Context, fn func(ports.StoreTx) error) error {
	*f.steps = append(*f.steps, "read")
	return fn(f)
}

func (f *claudeContinuationFixture) ContinueClaudeSession(event ports.OwnedSessionContinuation) (bool, error) {
	return f.recordContinuation(event)
}

func (f *claudeContinuationFixture) recordContinuation(event ports.OwnedSessionContinuation) (bool, error) {
	f.t.Helper()
	if !reflect.DeepEqual(event.Expected, f.event.Expected) ||
		event.Owner != f.event.Owner || event.Runtime != f.event.Runtime ||
		event.Session != f.event.Session || event.PreferencesFence != f.event.PreferencesFence || event.ObservedAtMs == 0 {
		f.t.Fatalf("continuation event = %+v, want %+v with observed time", event, f.event)
	}
	return f.changed, f.writeErr
}

func (f *claudeContinuationFixture) ReadResume(id core.IdentityID) (*core.ResumeSnapshot, error) {
	if id != f.event.Expected.IdentityID {
		f.t.Fatalf("continuation read identity = %q", id)
	}
	return f.fresh, f.readErr
}

type codexContinuationFixture struct {
	claudeContinuationFixture
}

func (f *codexContinuationFixture) Bindings() ports.BindingRepo { return f }

func (f *codexContinuationFixture) Write(_ context.Context, fn func(ports.StoreTx) error) error {
	*f.steps = append(*f.steps, "write")
	return fn(f)
}

func (*codexContinuationFixture) ContinueClaudeSession(ports.OwnedSessionContinuation) (bool, error) {
	panic("Codex must use the Codex continuation writer")
}

func (f *codexContinuationFixture) ContinueCodexSession(event ports.OwnedSessionContinuation) (bool, error) {
	return f.recordContinuation(event)
}

func TestCodexDigestContinuationOrdersEffectsAndFreshProof(t *testing.T) {
	const session = "next-session"
	_, identity, _ := requestIdentitiesFixture()
	server := core.ServerEvidence{Host: "tmux", ID: "fixture", Socket: "/tmp/private-test", PID: 42, StartTime: "1700000000"}
	main := core.ProcessIncarnation{PID: 45, StartIdentity: hookStart}
	owner := core.ProcessIncarnation{PID: 46, StartIdentity: hookStart}
	awaiting := core.Binding{ID: "00000000-0000-4000-8000-000000000003", IdentityID: identity.ID,
		Server: server, PaneID: "%9", PanePID: 44, PaneIncarnation: new(hookStart),
		Session: core.BindingSessionState{RuntimeState: "unknown", LastTransition: new("cleared"),
			ProviderSessionID: new("old-session"), Runtime: &main, LaunchOwner: &owner}}
	marker := awaiting.Marker(*identity)
	probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: server, Panes: []core.PaneObservation{
		{ID: awaiting.PaneID, PID: awaiting.PanePID, Incarnation: new(hookStart), Marker: &marker},
	}}
	evidence := codexHookEvidence{expected: awaiting, owner: owner, main: main, probe: probe, mode: core.ResumeRuntimeEmbedded}
	fence := core.ResumeFence{Version: 2, Digest: [32]byte{1}}
	event := ports.OwnedSessionContinuation{Expected: awaiting, PreferencesFence: fence, Owner: owner, Runtime: main, Session: session}
	scope := core.HookCaptureLaunch{IdentityID: identity.ID, BindingID: awaiting.ID,
		OwnerPID: owner.PID, OwnerStart: owner.StartIdentity, StartupInput: true}
	failure := errors.New("fixture error")
	busy := &storage.BusyError{}
	for _, tc := range []struct {
		name, steps, refusal                                   string
		openErr, writeErr, closeErr, readErr                   error
		drift                                                  func(*core.ResumeSnapshot)
		casMiss, staleInitial, ownerGone, ownerError, deadline bool
	}{
		{name: "fresh evidence reaches claim", steps: "open write close read owner claim"},
		{name: "initial snapshot drift", staleInitial: true, refusal: "launch:binding"},
		{name: "writer open busy", steps: "open", openErr: busy, refusal: "launch:continuation:open:busy"},
		{name: "write error wins over close", steps: "open write close", writeErr: failure, closeErr: busy, refusal: "launch:continuation:write:error"},
		{name: "CAS miss wins over close", steps: "open write close", casMiss: true, closeErr: busy, refusal: "launch:binding"},
		{name: "close error prevents fresh read", steps: "open write close", closeErr: busy, refusal: "launch:continuation:close:busy"},
		{name: "fresh read error", steps: "open write close read", readErr: failure, refusal: "launch:continuation:read:error"},
		{name: "fresh binding drift", steps: "open write close read", refusal: "launch:binding",
			drift: func(s *core.ResumeSnapshot) { s.PriorBinding.Session.LaunchOwner = nil }},
		{name: "fresh runtime drift", steps: "open write close read", refusal: "launch:session",
			drift: func(s *core.ResumeSnapshot) { s.PriorBinding.Session.Runtime = nil }},
		{name: "fresh remembered thread drift", steps: "open write close read", refusal: "launch:remembered",
			drift: func(s *core.ResumeSnapshot) { s.Selected.ProviderSession = "different" }},
		{name: "fresh endpoint drift", steps: "open write close read", refusal: "launch:endpoint",
			drift: func(s *core.ResumeSnapshot) { s.PriorBinding.PaneIncarnation = nil }},
		{name: "final owner gone", steps: "open write close read owner", ownerGone: true, refusal: "launch:owner_not_live"},
		{name: "final owner probe failure", steps: "open write close read owner", ownerError: true, refusal: "launch:owner_probe"},
		{name: "final deadline", steps: "open write close read owner", deadline: true, refusal: "launch:deadline"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := &agyDigestProbeDeadline{Context: t.Context(), deadline: time.Now().Add(time.Minute)}
			snapshot := &core.ResumeSnapshot{Identity: *identity, PriorBinding: &awaiting, Fence: fence}
			if tc.staleInitial {
				snapshot.PriorBinding = nil
			}
			var steps []string
			continued := awaiting
			continued.Session.RuntimeState, continued.Session.ProviderSessionID = "running", new(session)
			fresh := &core.ResumeSnapshot{Identity: *identity, PriorBinding: &continued,
				Selected: &core.ResumeSession{Driver: core.DriverCodex, Mode: core.ResumeRuntimeEmbedded, ProviderSession: session}}
			if tc.drift != nil {
				tc.drift(fresh)
			}
			readStore := &claudeContinuationFixture{t: t, steps: &steps, event: event, fresh: fresh, readErr: tc.readErr}
			writer := &codexContinuationFixture{claudeContinuationFixture{
				t: t, steps: &steps, event: event, changed: !tc.casMiss, writeErr: tc.writeErr,
			}}
			open := func(context.Context) (ports.Store, func() error, error) {
				steps = append(steps, "open")
				if tc.openErr != nil {
					return nil, nil, tc.openErr
				}
				return writer, func() error {
					steps = append(steps, "close")
					return tc.closeErr
				}, nil
			}
			runner := digestWorkerRun(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				steps = append(steps, "owner")
				if len(spec.Args) != 6 || spec.Args[1] != "46" {
					t.Fatalf("unexpected probe %v", spec.Args)
				}
				if tc.ownerError {
					return ports.Bounded{}, failure
				}
				if tc.deadline {
					ctx.deadline = time.Now().Add(-time.Second)
				}
				state := "S"
				if tc.ownerGone {
					state = "Z"
				}
				return ports.Bounded{Stdout: []byte(strings.TrimPrefix(hookStart, "ps-v1:") + " " + state + "\n")}, nil
			})
			err := continueCodexDigest(ctx, readStore, open, snapshot, evidence, session, &scope, runtime.Observer{Process: runner},
				func(launch core.HookCaptureLaunch, got codexHookEvidence) error {
					steps = append(steps, "claim")
					want := evidence
					want.expected = continued
					if launch != scope || !reflect.DeepEqual(got, want) {
						t.Fatalf("claim launch/evidence = %+v / %+v, want %+v / %+v", launch, got, scope, want)
					}
					return nil
				})
			if joined := strings.Join(steps, " "); joined != tc.steps {
				t.Fatalf("steps = %q, want %q", joined, tc.steps)
			}
			if tc.refusal == "" && err != nil || tc.refusal != "" && !errors.Is(err, hookDigestRefusal(tc.refusal)) {
				t.Fatalf("refusal = %v, want %q", err, tc.refusal)
			}
		})
	}
}

func TestClaudeDigestContinuationOrdersEffectsAndFreshProof(t *testing.T) {
	const panePID, mainPID, ownerPID = 90000001, 90000002, 90000003
	const session = "new-session"
	_, identity, _ := requestIdentitiesFixture()
	server := core.ServerEvidence{Host: "tmux", ID: "fixture", Socket: "/tmp/private-test", PID: 42, StartTime: "1700000000"}
	main := core.ProcessIncarnation{PID: mainPID, StartIdentity: hookStart}
	owner := core.ProcessIncarnation{PID: ownerPID, StartIdentity: hookStart}
	awaiting := core.Binding{ID: "00000000-0000-4000-8000-000000000003", IdentityID: identity.ID,
		Server: server, PaneID: "%9", PanePID: panePID, PaneIncarnation: new(hookStart),
		Session: core.BindingSessionState{RuntimeState: "unknown", LastTransition: new("cleared"),
			ProviderSessionID: new("old-session"), Runtime: &main, LaunchOwner: &owner}}
	marker := awaiting.Marker(*identity)
	probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: server, Panes: []core.PaneObservation{
		{ID: awaiting.PaneID, PID: panePID, Incarnation: new(hookStart), Marker: &marker},
	}}
	claim := callerClaim{pane: ports.PaneRef{Server: server.Socket, PaneID: awaiting.PaneID}, serverPID: server.PID}
	capture := claude.StartupCapture{Identity: *identity, Binding: awaiting, Probe: probe, Owner: owner}
	fence := core.ResumeFence{Version: 2, Digest: [32]byte{1}}
	event := ports.OwnedSessionContinuation{Expected: awaiting, PreferencesFence: fence, Owner: owner, Runtime: main, Session: session}
	spyError := errors.New("fixture error")
	busy := &storage.BusyError{}
	for _, tc := range []struct {
		name, stages, want                                       string
		openErr, writeErr, closeErr, readErr                     error
		declined, ownerErr, ownerGone, expireOwner, finalExpired bool
		drift                                                    func(*core.ResumeSnapshot)
	}{
		{name: "success", stages: "caller owner open write close read owner"},
		{name: "initial owner error", stages: "caller owner", ownerErr: true, want: "launch:continuation:owner_probe"},
		{name: "initial owner error after deadline", stages: "caller owner", ownerErr: true, expireOwner: true, want: "launch:deadline"},
		{name: "initial owner gone", stages: "caller owner", ownerGone: true, want: "launch:binding"},
		{name: "open busy", stages: "caller owner open", openErr: busy, want: "launch:continuation:open:busy"},
		{name: "open error", stages: "caller owner open", openErr: spyError, want: "launch:continuation:open:error"},
		{name: "write wins over close", stages: "caller owner open write close", writeErr: busy, closeErr: spyError, want: "launch:continuation:write:busy"},
		{name: "declined write ignores close", stages: "caller owner open write close", declined: true, closeErr: spyError, want: "launch:binding"},
		{name: "committed close busy", stages: "caller owner open write close", closeErr: busy, want: "launch:continuation:close:busy"},
		{name: "fresh read error", stages: "caller owner open write close read", readErr: spyError, want: "launch:continuation:read:error"},
		{name: "fresh binding drift", stages: "caller owner open write close read", want: "launch:binding",
			drift: func(s *core.ResumeSnapshot) { s.PriorBinding.Session.RuntimeState = "unknown" }},
		{name: "fresh session drift", stages: "caller owner open write close read", want: "launch:session",
			drift: func(s *core.ResumeSnapshot) { s.PriorBinding.Session.ProviderSessionID = new("drift") }},
		{name: "fresh selection drift", stages: "caller owner open write close read", want: "launch:remembered",
			drift: func(s *core.ResumeSnapshot) { s.Selected = nil }},
		{name: "fresh endpoint drift", stages: "caller owner open write close read", want: "launch:endpoint",
			drift: func(s *core.ResumeSnapshot) { s.PriorBinding.PaneIncarnation = new("ps-v1:Sun Jan 2 00:00:00 2000") }},
		{name: "final deadline", stages: "caller owner open write close read owner", finalExpired: true, want: "launch:deadline"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := &agyDigestProbeDeadline{Context: t.Context(), deadline: time.Now().Add(time.Minute)}
			var steps []string
			continued := awaiting
			continued.Session.RuntimeState, continued.Session.ProviderSessionID = "running", new(session)
			fresh := &core.ResumeSnapshot{Identity: *identity, PriorBinding: &continued,
				Selected: &core.ResumeSession{Driver: core.DriverClaude, Mode: "default", ProviderSession: session}}
			if tc.drift != nil {
				tc.drift(fresh)
			}
			writer := &claudeContinuationFixture{t: t, steps: &steps, event: event, fresh: fresh,
				changed: !tc.declined, writeErr: tc.writeErr, readErr: tc.readErr}
			openWriter := func(context.Context) (ports.Store, func() error, error) {
				steps = append(steps, "open")
				if tc.openErr != nil {
					return nil, nil, tc.openErr
				}
				return writer, func() error {
					steps = append(steps, "close")
					return tc.closeErr
				}, nil
			}
			ownerProbes := 0
			runner := digestWorkerRun(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				switch {
				case slices.Equal(spec.Args, []string{"-A", "-o", "pid=,ppid=,comm="}):
					steps = append(steps, "caller")
					return ports.Bounded{Stdout: fmt.Appendf(nil, "%d %d tmt-go\n%d %d claude\n%d 1 sh\n",
						os.Getpid(), mainPID, mainPID, panePID, panePID)}, nil
				case len(spec.Args) == 6 && spec.Args[1] == fmt.Sprint(mainPID):
					return ports.Bounded{Stdout: []byte(strings.TrimPrefix(hookStart, "ps-v1:") + " S\n")}, nil
				case len(spec.Args) == 6 && spec.Args[1] == fmt.Sprint(ownerPID):
					steps = append(steps, "owner")
					ownerProbes++
					if tc.expireOwner || tc.finalExpired && ownerProbes == 2 {
						ctx.deadline = time.Now().Add(-time.Second)
					}
					if tc.ownerErr {
						return ports.Bounded{}, spyError
					}
					if tc.ownerGone {
						return ports.Bounded{ExitCode: 1}, nil
					}
					return ports.Bounded{Stdout: []byte(strings.TrimPrefix(hookStart, "ps-v1:") + " S\n")}, nil
				default:
					t.Fatalf("unexpected process probe: %v", spec.Args)
					return ports.Bounded{}, nil
				}
			})
			got, proved, err := continueClaudeDigest(ctx, writer, openWriter, capture, fence, claim, runtime.Observer{Process: runner}, mainPID, session)
			if strings.Join(steps, " ") != tc.stages {
				t.Fatalf("continuation stages = %v, want %s", steps, tc.stages)
			}
			if tc.want == "" {
				if err != nil || proved != main || !reflect.DeepEqual(got.Binding, continued) {
					t.Fatalf("continued proof = %+v / %+v, %v", got.Binding, proved, err)
				}
			} else if !errors.Is(err, hookDigestRefusal(tc.want)) || proved.PID != 0 || got.Binding.ID != "" {
				t.Fatalf("refusal = %+v / %+v, %v, want %s", got.Binding, proved, err, tc.want)
			}
		})
	}
}

type claudeDigestWorkerFixture struct {
	*claudeRememberedFixture
	hookCaptureFixture
	digestWorkerBoundaryStore
	fittingReads  int
	launch        *core.DigestLaunchFence
	publishErr    error
	driftOnCommit bool
}

func (f *claudeDigestWorkerFixture) ReadDigestPromptHandoff(context.Context, core.DigestChecklistQuery) (core.DigestPromptHandoffPage, error) {
	f.t.Fatal("Stop worker attempted to read a prompt handoff")
	return core.DigestPromptHandoffPage{}, nil
}

func (f *claudeDigestWorkerFixture) ReadChecklist(ctx context.Context, q core.DigestChecklistQuery) (core.DigestChecklistPage, error) {
	return f.digestWorkerBoundaryStore.ReadChecklist(ctx, q)
}

func (f *claudeDigestWorkerFixture) Settle(ctx context.Context, q core.DigestSettlement) (bool, error) {
	return f.digestWorkerBoundaryStore.Settle(ctx, q)
}

func (f *claudeDigestWorkerFixture) ConfirmDigestPromptHandoff(context.Context, core.DigestPromptHandoff) (bool, error) {
	f.t.Fatal("Stop worker attempted to confirm a prompt handoff")
	return false, nil
}

func (f *claudeDigestWorkerFixture) PrepareHookCapture(ctx context.Context, p ports.HookCapturePreparation) (*core.HookCaptureEvent, error) {
	f.t.Helper()
	if f.reads != 1 || f.rememberedReads != 0 {
		f.t.Fatalf("reads at capture preparation = %d/%d, want one unscoped proof", f.reads, f.rememberedReads)
	}
	return f.hookCaptureFixture.PrepareHookCapture(ctx, p)
}

func (f *claudeDigestWorkerFixture) CommitCapture(ctx context.Context, event core.HookCaptureEvent) (core.HookCaptureReceipt, error) {
	f.t.Helper()
	if f.reads != 1 || f.rememberedReads != 0 {
		f.t.Fatalf("reads at capture publication = %d/%d, want one unscoped proof", f.reads, f.rememberedReads)
	}
	if f.driftOnCommit {
		f.remembered.Selected = nil
	}
	if f.publishErr != nil {
		f.commit = &event
		return core.HookCaptureReceipt{}, f.publishErr
	}
	return f.hookCaptureFixture.CommitCapture(ctx, event)
}

func (f *claudeDigestWorkerFixture) ClaimableItems(ctx context.Context, q core.DigestClaimableQuery) (core.DigestChecklistPage, error) {
	f.fittingReads++
	return f.digestWorkerBoundaryStore.ClaimableItems(ctx, q)
}

func (f *claudeDigestWorkerFixture) Claim(ctx context.Context, q core.DigestClaim) (*core.DigestChecklist, error) {
	f.launch = q.Launch
	return f.digestWorkerBoundaryStore.Claim(ctx, q)
}

func TestClaudeDigestCallerProcessRefusals(t *testing.T) {
	const session = "exact-session"
	const panePID, mainPID, ownerPID = 90000001, 90000002, 90000003
	// Digest must use the injected locator, even when the ambient value differs.
	t.Setenv("CLAUDE_PID", fmt.Sprint(ownerPID))
	identities, identity, _ := requestIdentitiesFixture()
	server := core.ServerEvidence{Host: "tmux", ID: "fixture", Socket: "/tmp/private-test", PID: 42, StartTime: "1700000000"}
	owner := core.ProcessIncarnation{PID: ownerPID, StartIdentity: hookStart}
	main := core.ProcessIncarnation{PID: mainPID, StartIdentity: hookStart}
	binding := core.Binding{
		ID: "00000000-0000-4000-8000-000000000002", IdentityID: identity.ID, Server: server, PaneID: "%9", PanePID: panePID, PaneIncarnation: new(hookStart),
		Session: core.BindingSessionState{RuntimeState: "running", ProviderSessionID: new(session), Runtime: &main, LaunchOwner: &owner},
	}
	marker := binding.Marker(*identity)
	probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: server, Panes: []core.PaneObservation{{
		ID: binding.PaneID, PID: panePID, Incarnation: new(hookStart), Marker: &marker,
	}}}
	failure := errors.New("private spy error")
	for _, tc := range []struct {
		name, state                                             string
		callerErr, launcherErr                                  error
		ancestryExit, probes                                    int
		expired, ordinary, rechecking                           bool
		reported                                                string
		noReportedPID, wantProof                                bool
		reusedPID, differentPID                                 bool
		storedSession, runtimeState, lastTransition             string
		noStoredSession, noRuntime, noRememberedRead            bool
		parent, noSelection                                     bool
		noSnapshot, mismatchedBinding, noOwner                  bool
		rememberedDriver                                        core.DriverName
		rememberedSession                                       string
		rememberedErr                                           error
		worker, setupObserver, wantClaim, unbound, wantContinue bool
		preparedCapture, driftOnCommit                          bool
		scopeKind                                               string
		capturePrepareErr, capturePublishErr, captureProofErr   error
		ownerState                                              string
		markerState                                             string
		reusedOwner, expireOnOwner                              bool
		want                                                    hookDigestRefusal
	}{
		{name: "caller lookup fails", callerErr: failure, probes: 1, want: "launch:caller:process"},
		{name: "caller lookup expires", callerErr: failure, probes: 1, expired: true, want: "launch:deadline"},
		{name: "ancestry command exits nonzero", ancestryExit: 1, probes: 1, want: "launch:caller:process"},
		{name: "stopped caller during claimed recheck", state: "T", probes: 2, rechecking: true, want: "launch:caller:process"},
		{name: "gone caller", state: "Z", probes: 2, want: "launch:caller:process"},
		{name: "BeforeDigest unknown caller stays quiet", state: "?", probes: 2, reported: "90000004"},
		{name: "ordinary unknown caller stays quiet", state: "?", probes: 2, ordinary: true},
		{name: "full proof unknown caller settles claimed recheck unsent", state: "?", probes: 2, rechecking: true, want: "launch:caller:process"},
		{name: "full proof unknown caller after deadline", state: "?", probes: 2, parent: true, expired: true, want: "launch:deadline"},
		{name: "valid PID mismatch during claimed recheck", state: "S", reported: "90000004", probes: 2, rechecking: true, want: "launch:caller:process"},
		{name: "u32 above OS process range cannot match", state: "S", reported: "4294967295", probes: 2, want: "launch:caller:process"},
		{name: "PID mismatch at deadline", state: "S", reported: "90000004", probes: 2, expired: true, want: "launch:deadline"},
		{name: "reused runtime PID during claimed recheck", state: "S", reusedPID: true, rechecking: true,
			probes: 2, want: "launch:session"},
		{name: "different observed PID without a locator", state: "S", differentPID: true, noReportedPID: true,
			probes: 2, want: "launch:session"},
		{name: "runtime drift precedes deadline", state: "S", reusedPID: true, expired: true,
			probes: 2, want: "launch:session"},
		{name: "caller locator mismatch precedes runtime drift", state: "S", differentPID: true,
			probes: 2, want: "launch:caller:process"},
		{name: "missing provider session after caller proof", state: "S", noStoredSession: true,
			probes: 2, want: "launch:session"},
		{name: "different provider session during claimed recheck", state: "S", storedSession: "other-session", rechecking: true,
			probes: 2, want: "launch:session"},
		{name: "caller probe error precedes provider session mismatch", callerErr: failure, noStoredSession: true,
			probes: 1, want: "launch:caller:process"},
		{name: "unknown caller with missing session stays quiet", state: "?", noStoredSession: true, probes: 2},
		{name: "missing recorded runtime stays quiet", noRuntime: true, noStoredSession: true},
		{name: "ordinary Stop missing session stays quiet without probing", ordinary: true, noStoredSession: true},
		{name: "ordinary Stop different session stays quiet without probing", ordinary: true, storedSession: "other-session"},
		{name: "matching plus-prefixed locator", state: "S", reported: "+90000002", probes: 3, wantProof: true},
		{name: "no reported PID accepts exact caller", state: "S", noReportedPID: true, probes: 3, wantProof: true},
		{name: "launcher observation failure stays raw", state: "S", launcherErr: failure, probes: 3},
		{name: "parent accepts matching current selection", parent: true, state: "S", probes: 3, wantProof: true},
		{name: "parent confirmed empty marker settles claimed recheck unsent", rechecking: true, markerState: "empty",
			state: "S", probes: 2, want: "launch:endpoint"},
		{name: "parent refuses exact competing marker", parent: true, markerState: "competing", state: "S", probes: 2, want: "launch:endpoint"},
		{name: "parent caller failure precedes marker refusal", parent: true, markerState: "competing", callerErr: failure,
			probes: 1, want: "launch:caller:process"},
		{name: "parent session mismatch precedes marker refusal", parent: true, markerState: "competing", noStoredSession: true,
			state: "S", probes: 2, want: "launch:session"},
		{name: "parent remembered mismatch precedes marker refusal", parent: true, markerState: "empty", noSelection: true,
			state: "S", probes: 2, want: "launch:remembered"},
		{name: "parent unproved caller on empty marker reports caller process failure", parent: true, markerState: "empty", state: "?", probes: 2, want: "launch:caller:process"},
		{name: "parent unobserved marker stays quiet", parent: true, markerState: "unknown"},
		{name: "parent malformed marker stays quiet", parent: true, markerState: "malformed"},
		{name: "parent foreign marker stays quiet", parent: true, markerState: "foreign"},
		{name: "parent pane incarnation drift stays quiet", parent: true, markerState: "drift"},
		{name: "worker still refuses empty marker without caller probe", markerState: "empty"},
		{name: "ordinary Stop still refuses empty marker without caller probe", ordinary: true, markerState: "empty"},
		{name: "parent reused owner still wins after deadline", parent: true, state: "S", reusedOwner: true, expireOnOwner: true,
			probes: 3, want: "launch:owner"},
		{name: "parent stopped owner", parent: true, state: "S", ownerState: "T", probes: 3, want: "launch:owner_not_live"},
		{name: "parent gone owner settles claimed recheck unsent", rechecking: true, state: "S", ownerState: "Z",
			probes: 3, want: "launch:owner_not_live"},
		{name: "parent unknown owner", parent: true, state: "S", ownerState: "?", probes: 3, want: "launch:owner_probe"},
		{name: "parent expired unknown owner", parent: true, state: "S", ownerState: "?", expireOnOwner: true,
			probes: 3, want: "launch:deadline"},
		{name: "parent launcher error", parent: true, state: "S", launcherErr: failure, probes: 3, want: "launch:owner_probe"},
		{name: "parent expired exact owner", parent: true, state: "S", expireOnOwner: true, probes: 3, want: "launch:deadline"},
		{name: "remembered refusal precedes launcher error", parent: true, noSelection: true, state: "S", launcherErr: failure,
			probes: 2, want: "launch:remembered"},
		{name: "parent recheck refuses missing selection", rechecking: true, noSelection: true, state: "S", probes: 2, want: "launch:remembered"},
		{name: "parent recheck refuses selected different driver", rechecking: true, rememberedDriver: core.DriverCodex,
			state: "S", probes: 2, want: "launch:remembered"},
		{name: "parent refuses selected different session", parent: true, rememberedSession: "other-session",
			state: "S", probes: 2, want: "launch:remembered"},
		{name: "session refusal precedes remembered refusal", parent: true, noStoredSession: true, noSelection: true,
			state: "S", probes: 2, want: "launch:session"},
		{name: "unavailable caller precedes remembered refusal", parent: true, noSelection: true, callerErr: failure,
			probes: 1, want: "launch:caller:process"},
		{name: "parent missing snapshot stays quiet", parent: true, noSnapshot: true},
		{name: "parent inconsistent snapshot stays quiet", parent: true, mismatchedBinding: true},
		{name: "parent remembered snapshot busy", parent: true, rememberedErr: &storage.BusyError{}, want: "launch:caller:storage_busy"},
		{name: "capture proof makes no extra query with a stale selection", noSelection: true, state: "S", probes: 3, wantProof: true},
		{name: "launch-only worker refuses a proved unbound caller before claim", worker: true, unbound: true,
			state: "S", probes: 2, want: "launch:caller"},
		{name: "launch-only worker proves caller before missing owner and skips claim", worker: true,
			noOwner: true, noStoredSession: true, noSelection: true, state: "S", probes: 2, want: "launch:binding"},
		{name: "parent missing owner yields to process failure", parent: true, noOwner: true,
			callerErr: failure, probes: 1, want: "launch:caller:process"},
		{name: "parent missing owner yields to reported PID mismatch", parent: true, noOwner: true,
			reported: "90000004", state: "S", probes: 2, want: "launch:caller:process"},
		{name: "parent missing owner yields to expired process probe", parent: true, noOwner: true,
			callerErr: failure, expired: true, probes: 1, want: "launch:deadline"},
		{name: "parent missing owner and unproved process reports caller process failure", parent: true, noOwner: true,
			state: "?", probes: 2, want: "launch:caller:process"},
		{name: "parent missing owner and changed pane stays quiet", parent: true, noOwner: true,
			markerState: "drift"},
		{name: "parent missing owner and empty marker stays quiet", parent: true, noOwner: true,
			markerState: "empty"},
		{name: "ordinary Stop missing owner keeps early refusal", noOwner: true, ordinary: true, want: "launch:binding"},
		{name: "unscoped capture missing owner keeps early refusal", noOwner: true, want: "launch:binding"},
		{name: "proved caller precedes supplied identity mismatch", parent: true, scopeKind: "identity",
			noStoredSession: true, noSelection: true, state: "S", probes: 2, want: "launch:binding"},
		{name: "supplied binding mismatch yields to process failure", parent: true, scopeKind: "binding",
			callerErr: failure, probes: 1, want: "launch:caller:process"},
		{name: "supplied identity mismatch yields to expired process probe", parent: true, scopeKind: "identity",
			callerErr: failure, expired: true, probes: 1, want: "launch:deadline"},
		{name: "supplied binding mismatch yields to reported PID mismatch", parent: true, scopeKind: "binding",
			reported: "90000004", state: "S", probes: 2, want: "launch:caller:process"},
		{name: "supplied binding mismatch with inconclusive caller reports caller process failure", parent: true, scopeKind: "binding",
			state: "?", probes: 2, want: "launch:caller:process"},
		{name: "supplied identity mismatch with drift stays quiet", parent: true, scopeKind: "identity", markerState: "drift"},
		{name: "ordinary supplied binding mismatch keeps early refusal", ordinary: true, scopeKind: "binding", want: "launch:binding"},
		{name: "worker proves caller before refusing different supplied owner PID", worker: true, scopeKind: "owner PID",
			state: "S", probes: 2, noStoredSession: true, noSelection: true, want: "launch:binding"},
		{name: "claimed recheck refuses same owner PID with a different start", rechecking: true, scopeKind: "owner start",
			state: "S", probes: 2, want: "launch:binding"},
		{name: "parent refuses absent stored owner for supplied matching IDs", parent: true, scopeKind: "same", noOwner: true,
			state: "S", probes: 2, want: "launch:binding"},
		{name: "parent owner mismatch yields to process error", parent: true, scopeKind: "owner PID",
			callerErr: failure, probes: 1, want: "launch:caller:process"},
		{name: "parent owner mismatch yields to PID mismatch at deadline", parent: true, scopeKind: "owner start",
			reported: "90000004", expired: true, state: "S", probes: 2, want: "launch:deadline"},
		{name: "parent owner mismatch with drift stays quiet", parent: true, scopeKind: "owner start", markerState: "drift"},
		{name: "running competing marker reports supplied identity conflict before claim", worker: true,
			scopeKind: "identity", markerState: "competing", noSelection: true, noStoredSession: true, state: "S", probes: 2, want: "launch:binding"},
		{name: "running empty marker reports supplied binding conflict during claimed recheck", rechecking: true,
			scopeKind: "binding", markerState: "empty", state: "S", probes: 2, want: "launch:binding"},
		{name: "running competing marker reports supplied owner conflict", parent: true,
			scopeKind: "owner start", markerState: "competing", state: "S", probes: 2, want: "launch:binding"},
		{name: "running inactive scope conflict yields to caller process error", parent: true,
			scopeKind: "owner PID", markerState: "empty", callerErr: failure, probes: 1, want: "launch:caller:process"},
		{name: "running inactive scope conflict yields to expired reported PID mismatch", parent: true,
			scopeKind: "identity", markerState: "competing", reported: "90000004", expired: true, state: "S", probes: 2, want: "launch:deadline"},
		{name: "running inactive scope conflict with unknown caller reports caller process failure", parent: true,
			scopeKind: "binding", markerState: "empty", state: "?", probes: 2, want: "launch:caller:process"},
		{name: "running malformed marker and conflicting scope stay quiet", parent: true, scopeKind: "binding", markerState: "malformed"},
		{name: "running exact inactive marker and malformed scope stay quiet", parent: true, scopeKind: "malformed", markerState: "empty"},
		{name: "running scope conflict with incomplete runtime stays quiet", parent: true, scopeKind: "identity", markerState: "empty", noRuntime: true},
		{name: "running discovery with inactive marker and no owner stays quiet", parent: true, markerState: "empty", noOwner: true},
		{name: "running matching scope still checks session before inactive endpoint", parent: true, scopeKind: "same",
			markerState: "competing", noStoredSession: true, state: "S", probes: 2, want: "launch:session"},
		{name: "running matching scope still checks remembered selection before inactive endpoint", parent: true, scopeKind: "same",
			markerState: "competing", noSelection: true, state: "S", probes: 2, want: "launch:remembered"},
		{name: "running matching scope reports inactive endpoint", parent: true, scopeKind: "same",
			markerState: "competing", state: "S", probes: 2, want: "launch:endpoint"},
		{name: "parent matching supplied owner still proves the launch", parent: true, scopeKind: "same",
			state: "S", probes: 3, wantProof: true},
		{name: "ordinary Stop supplied owner mismatch stays quiet", ordinary: true, scopeKind: "owner PID"},
		{name: "unscoped capture proof supplied owner mismatch stays quiet", scopeKind: "owner start"},
		{name: "ended binding refuses worker before claim", worker: true, runtimeState: "ended",
			noRememberedRead: true, noStoredSession: true, noSelection: true, state: "S", probes: 2, want: "launch:binding"},
		{name: "unknown nonawaiting binding refuses claimed recheck", rechecking: true, runtimeState: "unknown",
			noRememberedRead: true, state: "S", probes: 2, want: "launch:binding"},
		{name: "unknown cleared binding remains awaiting", parent: true, runtimeState: "unknown", lastTransition: "cleared", state: "S", ownerState: "?", probes: 3, want: "launch:binding"},
		{name: "unknown resumed binding remains awaiting", parent: true, runtimeState: "unknown", lastTransition: "resumed", state: "S", ownerState: "?", probes: 3, want: "launch:binding"},
		{name: "unknown ended transition remains awaiting", parent: true, runtimeState: "unknown", lastTransition: "ended", state: "S", ownerState: "?", probes: 3, want: "launch:binding"},
		{name: "awaiting worker rejects conflicting supplied identity before claim", worker: true, runtimeState: "unknown",
			lastTransition: "cleared", scopeKind: "identity", state: "S", probes: 2, want: "launch:binding"},
		{name: "awaiting claimed recheck rejects conflicting supplied binding", rechecking: true, runtimeState: "unknown",
			lastTransition: "resumed", scopeKind: "binding", state: "S", probes: 2, want: "launch:binding"},
		{name: "awaiting parent rejects conflicting supplied owner", parent: true, runtimeState: "unknown",
			lastTransition: "ended", scopeKind: "owner start", state: "S", probes: 2, want: "launch:binding"},
		{name: "awaiting scope conflict yields to process failure", parent: true, runtimeState: "unknown",
			lastTransition: "cleared", scopeKind: "identity", callerErr: failure, probes: 1, want: "launch:caller:process"},
		{name: "awaiting scope conflict yields to expired reported PID mismatch", parent: true, runtimeState: "unknown",
			lastTransition: "cleared", scopeKind: "owner PID", reported: "90000004", expired: true, state: "S", probes: 2, want: "launch:deadline"},
		{name: "awaiting scope conflict with a missing caller reports caller process failure", parent: true, runtimeState: "unknown",
			lastTransition: "cleared", scopeKind: "identity", state: "?", probes: 2, want: "launch:caller:process"},
		{name: "awaiting scope conflict with exact competing marker stops before owner probe", parent: true, runtimeState: "unknown",
			lastTransition: "cleared", scopeKind: "binding", markerState: "competing", state: "S", probes: 2, want: "launch:binding"},
		{name: "awaiting scope conflict with pane drift stays quiet", parent: true, runtimeState: "unknown",
			lastTransition: "cleared", scopeKind: "binding", markerState: "drift"},
		{name: "malformed awaiting supplied scope stays quiet", parent: true, runtimeState: "unknown",
			lastTransition: "cleared", scopeKind: "malformed"},
		{name: "awaiting scope conflict without a recorded owner stays quiet", parent: true, runtimeState: "unknown",
			lastTransition: "cleared", scopeKind: "binding", noOwner: true},
		{name: "ordinary awaiting scope conflict keeps early refusal", ordinary: true, runtimeState: "unknown",
			lastTransition: "cleared", scopeKind: "binding", want: "launch:binding"},
		{name: "BeforeDigest awaiting scope conflict keeps early refusal", runtimeState: "unknown",
			lastTransition: "cleared", scopeKind: "binding", want: "launch:binding"},
		{name: "awaiting binding refuses different proved runtime", worker: true, runtimeState: "unknown",
			lastTransition: "cleared", differentPID: true, noReportedPID: true, state: "S", probes: 2, want: "launch:binding"},
		{name: "awaiting binding refuses reused runtime during claimed recheck", rechecking: true, runtimeState: "unknown",
			lastTransition: "resumed", reusedPID: true, state: "S", probes: 2, want: "launch:binding"},
		{name: "awaiting binding with unknown observed runtime reports caller process failure", parent: true, runtimeState: "unknown",
			lastTransition: "ended", state: "?", probes: 2, want: "launch:caller:process"},
		{name: "awaiting binding yields to process failure", parent: true, runtimeState: "unknown", lastTransition: "cleared",
			callerErr: failure, probes: 1, want: "launch:caller:process"},
		{name: "awaiting binding yields to expired reported PID mismatch", parent: true, runtimeState: "unknown",
			lastTransition: "cleared", differentPID: true, expired: true, state: "S", probes: 2, want: "launch:deadline"},
		{name: "awaiting binding with pane drift stays quiet", parent: true, runtimeState: "unknown", lastTransition: "cleared",
			markerState: "drift"},
		{name: "awaiting binding with competing marker observes owner before refusal", parent: true, runtimeState: "unknown",
			lastTransition: "resumed", markerState: "competing", state: "S", probes: 3, want: "launch:binding"},
		{name: "awaiting worker with confirmed empty marker never writes or claims", worker: true, runtimeState: "unknown",
			lastTransition: "resumed", markerState: "empty", state: "S", probes: 3, want: "launch:binding"},
		{name: "awaiting reused runtime with empty marker stops before owner probe", rechecking: true, runtimeState: "unknown",
			lastTransition: "ended", markerState: "empty", reusedPID: true, state: "S", probes: 2, want: "launch:binding"},
		{name: "awaiting empty marker and owner probe error", parent: true, runtimeState: "unknown", lastTransition: "cleared",
			markerState: "empty", state: "S", launcherErr: failure, probes: 3, want: "launch:continuation:owner_probe"},
		{name: "awaiting competing marker and expired owner probe error", parent: true, runtimeState: "unknown", lastTransition: "cleared",
			markerState: "competing", state: "S", launcherErr: failure, expireOnOwner: true, probes: 3, want: "launch:deadline"},
		{name: "awaiting empty marker and unconfirmed caller reports caller process failure", parent: true, runtimeState: "unknown", lastTransition: "cleared",
			markerState: "empty", state: "?", probes: 2, want: "launch:caller:process"},
		{name: "awaiting unobserved marker stays quiet", parent: true, runtimeState: "unknown",
			lastTransition: "cleared", markerState: "unknown"},
		{name: "awaiting malformed marker stays quiet", parent: true, runtimeState: "unknown",
			lastTransition: "cleared", markerState: "malformed"},
		{name: "awaiting foreign-server marker stays quiet", parent: true, runtimeState: "unknown",
			lastTransition: "cleared", markerState: "foreign"},
		{name: "ordinary awaiting empty marker stays quiet", ordinary: true, runtimeState: "unknown",
			lastTransition: "cleared", markerState: "empty"},
		{name: "awaiting binding preserves remembered read error", parent: true, runtimeState: "unknown", lastTransition: "ended",
			rememberedErr: &storage.BusyError{}, want: "launch:caller:storage_busy"},
		{name: "ordinary awaiting binding stays quiet", ordinary: true, runtimeState: "unknown", lastTransition: "cleared"},
		{name: "BeforeDigest awaiting binding stays quiet", runtimeState: "unknown", lastTransition: "resumed"},
		{name: "ended binding yields to process failure", parent: true, runtimeState: "ended", noRememberedRead: true,
			callerErr: failure, probes: 1, want: "launch:caller:process"},
		{name: "ended binding yields to process deadline", parent: true, runtimeState: "ended", noRememberedRead: true,
			callerErr: failure, expired: true, probes: 1, want: "launch:deadline"},
		{name: "ended binding with pane drift stays quiet", parent: true, runtimeState: "ended", noRememberedRead: true, markerState: "drift"},
		{name: "ended binding with mismatched supplied coordinates stays quiet", parent: true, runtimeState: "ended", scopeKind: "binding"},
		{name: "ended binding with missing runtime stays quiet", parent: true, runtimeState: "ended", noRuntime: true},
		{name: "ordinary Stop keeps ended binding refusal quiet", ordinary: true, runtimeState: "ended"},
		{name: "BeforeDigest keeps ended binding refusal quiet", runtimeState: "ended"},
		{name: "launch-only worker checks remembered selection before claim", worker: true, noSelection: true, state: "S",
			probes: 2, want: "launch:remembered"},
		{name: "launch-only worker checks inactive marker before claim", worker: true, markerState: "empty", state: "S",
			probes: 2, want: "launch:endpoint"},
		{name: "launch-only worker checks owner before claim", worker: true, ownerState: "T", state: "S",
			probes: 3, want: "launch:owner_not_live"},
		{name: "worker claims with only the freshly continued binding", worker: true, wantContinue: true, wantClaim: true,
			runtimeState: "unknown", lastTransition: "cleared", storedSession: "old-session", rememberedSession: "old-session",
			state: "S", probes: 4},
		{name: "launch-only worker claims after full proof", worker: true, state: "S", probes: 3, wantClaim: true},
		{name: "setup-owned worker still verifies remembered after no prepared event", worker: true, setupObserver: true,
			noSelection: true, state: "S", probes: 5, want: "launch:remembered"},
		{name: "setup-owned unprepared capture falls through", worker: true, setupObserver: true, state: "S", probes: 6, wantClaim: true},
		{name: "setup-owned prepare error falls through", worker: true, setupObserver: true, capturePrepareErr: failure,
			state: "S", probes: 6, wantClaim: true},
		{name: "setup-owned inconclusive first proof falls through", worker: true, setupObserver: true, captureProofErr: failure,
			state: "S", probes: 4, wantClaim: true},
		{name: "setup-owned publication error stops before fresh proof", worker: true, setupObserver: true, preparedCapture: true,
			capturePublishErr: failure, state: "S", probes: 3, want: "capture_failed"},
		{name: "setup-owned capture is followed by fresh remembered refusal", worker: true, setupObserver: true, preparedCapture: true,
			driftOnCommit: true, state: "S", probes: 5, want: "launch:remembered"},
		{name: "setup-owned capture precedes refusing a different supplied binding", worker: true, setupObserver: true, preparedCapture: true,
			scopeKind: "binding", state: "S", probes: 5, want: "launch:binding"},
		{name: "ordinary Stop caller error stays raw", callerErr: failure, ordinary: true, probes: 1},
		{name: "ordinary Stop ancestry exit stays quiet", ancestryExit: 1, ordinary: true, probes: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := &agyDigestProbeDeadline{Context: t.Context(), deadline: time.Now().Add(time.Minute)}
			env := map[string]string{"TMUX": server.Socket + ",42,0", "TMUX_PANE": binding.PaneID, "CLAUDE_PID": fmt.Sprint(mainPID)}
			if tc.noReportedPID {
				delete(env, "CLAUDE_PID")
			} else if tc.reported != "" {
				env["CLAUDE_PID"] = tc.reported
			}
			snapshot := probe
			snapshot.Panes = slices.Clone(probe.Panes)
			pane := &snapshot.Panes[0]
			competing := marker
			competing.BindingID = "00000000-0000-4000-8000-000000000003"
			switch tc.markerState {
			case "empty":
				pane.Marker = nil
				pane.MarkerEmpty = true
			case "unknown":
				pane.Marker = nil
			case "competing":
				pane.Marker = &competing
			case "malformed":
				competing.BindingID = "invalid"
				pane.Marker = &competing
			case "foreign":
				competing.ServerID = "other-server"
				pane.Marker = &competing
			case "drift":
				pane.Marker = &competing
				pane.Incarnation = new("ps-v1:Sun Jan 2 00:00:00 2000")
			}
			pidReads := 0
			app := application{caller: callerSelector{
				lookup: func(key string) (string, bool) {
					if key == "CLAUDE_PID" {
						pidReads++
					}
					value, ok := env[key]
					return value, ok
				},
				probe: func(context.Context, ports.PaneRef) (core.EndpointProbe, error) { return snapshot, nil },
			}}
			current := binding
			if tc.runtimeState != "" {
				current.Session.RuntimeState = tc.runtimeState
			}
			if tc.lastTransition != "" {
				current.Session.LastTransition = &tc.lastTransition
			}
			if tc.unbound {
				current = core.Binding{}
			}
			if tc.noOwner {
				current.Session.LaunchOwner = nil
			}
			if tc.noStoredSession {
				current.Session.ProviderSessionID = nil
			} else if tc.storedSession != "" {
				current.Session.ProviderSessionID = &tc.storedSession
			}
			if tc.noRuntime {
				current.Session.Runtime = nil
			}
			prior := current
			if tc.mismatchedBinding {
				prior.ID = "different-binding"
			}
			remembered := &core.ResumeSnapshot{Identity: *identity, PriorBinding: &prior,
				Selected: &core.ResumeSession{Driver: core.DriverClaude, ProviderSession: session}}
			if tc.rememberedDriver != "" {
				remembered.Selected.Driver = tc.rememberedDriver
			}
			if tc.rememberedSession != "" {
				remembered.Selected.ProviderSession = tc.rememberedSession
			}
			if tc.noSelection {
				remembered.Selected = nil
			}
			if tc.noSnapshot {
				remembered = nil
			}
			store := &claudeRememberedFixture{
				callerTestTx:      callerTestTx{identityTxFake: identityTxFake{records: identities.records}},
				callerBindingRepo: callerBindingRepo{row: current},
				t:                 t, remembered: remembered, rememberedErr: tc.rememberedErr,
			}
			mode, wantRememberedReads := claudeDigestBeforeCapture, 0
			wantSnapshotReads, wantPIDReads := 1, 1
			if tc.ordinary {
				mode, wantPIDReads = claudeOrdinaryStop, 0
			} else if tc.rechecking || tc.parent {
				mode, wantRememberedReads = claudeDigestFullProof, 1
			} else if tc.worker {
				wantRememberedReads = 1
				if tc.setupObserver && tc.capturePublishErr == nil {
					wantSnapshotReads, wantPIDReads = 2, 2
				}
				if tc.capturePublishErr != nil || tc.unbound {
					wantRememberedReads = 0
				}
			}
			if tc.wantContinue {
				wantSnapshotReads, wantRememberedReads = 2, 2
				app.store = store
			}
			if tc.noOwner || tc.noRememberedRead || tc.scopeKind != "" && tc.scopeKind != "same" {
				wantRememberedReads = 0
			}
			observedPID := mainPID
			if tc.differentPID {
				observedPID = 90000004
			}
			observedStart := strings.TrimPrefix(hookStart, "ps-v1:")
			if tc.reusedPID {
				observedStart = "Sun Jan 2 00:00:00 2000"
			}
			probes := 0
			runner := digestWorkerRun(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				probes++
				if probes > tc.probes || store.inRead {
					t.Fatalf("unexpected process probe: %v", spec.Args)
				}
				switch {
				case slices.Equal(spec.Args, []string{"-A", "-o", "pid=,ppid=,comm="}):
					if tc.captureProofErr != nil && store.reads == 1 {
						return ports.Bounded{}, tc.captureProofErr
					}
					if tc.expired {
						ctx.deadline = time.Now().Add(-time.Second)
					}
					return ports.Bounded{ExitCode: tc.ancestryExit, Stdout: fmt.Appendf(nil, "%d %d tmt-go\n%d %d claude\n%d 1 sh\n",
						os.Getpid(), observedPID, observedPID, panePID, panePID)}, tc.callerErr
				case len(spec.Args) == 6 && spec.Args[1] == fmt.Sprint(observedPID):
					return ports.Bounded{Stdout: []byte(observedStart + " " + tc.state + "\n")}, nil
				case len(spec.Args) == 6 && spec.Args[1] == fmt.Sprint(ownerPID):
					if tc.expireOnOwner {
						ctx.deadline = time.Now().Add(-time.Second)
					}
					if tc.launcherErr != nil {
						return ports.Bounded{}, tc.launcherErr
					}
					ownerStart := strings.TrimPrefix(hookStart, "ps-v1:")
					if tc.reusedOwner {
						ownerStart = "Sun Jan 2 00:00:00 2000"
					}
					ownerState := tc.ownerState
					if ownerState == "" {
						ownerState = "S"
					}
					return ports.Bounded{Stdout: []byte(ownerStart + " " + ownerState + "\n")}, nil
				default:
					t.Fatalf("unexpected process probe: %v", spec.Args)
					return ports.Bounded{}, nil
				}
			})
			var scope *core.HookCaptureLaunch
			if tc.scopeKind != "" {
				scope = &core.HookCaptureLaunch{BindingID: binding.ID, IdentityID: identity.ID,
					OwnerPID: owner.PID, OwnerStart: owner.StartIdentity}
				switch tc.scopeKind {
				case "binding":
					scope.BindingID = "00000000-0000-4000-8000-000000000004"
				case "malformed":
					scope.BindingID = "not-a-uuid"
				case "identity":
					scope.IdentityID = "00000000-0000-4000-8000-000000000004"
				case "owner PID":
					scope.OwnerPID++
				case "owner start":
					scope.OwnerStart = "ps-v1:Sun Jan 2 00:00:00 2000"
				}
			}
			var err error
			recheck := func(ctx context.Context) bool {
				var observed core.ProcessIncarnation
				_, observed, err = app.proveClaudeStop(ctx, home.Root{}, store, claude.Stop{Session: session}, scope, runner, mode)
				return observed.PID != 0
			}
			if tc.worker {
				worker := &claudeDigestWorkerFixture{
					claudeRememberedFixture: store,
					digestWorkerBoundaryStore: digestWorkerBoundaryStore{
						items: []core.DigestItem{{Sequence: 7}},
					},
				}
				worker.prepareErr, worker.publishErr, worker.driftOnCommit = tc.capturePrepareErr, tc.capturePublishErr, tc.driftOnCommit
				if tc.preparedCapture {
					worker.event = &core.HookCaptureEvent{ID: "private-capture"}
				}
				var root home.Root
				if tc.wantClaim || tc.preparedCapture {
					dir := filepath.Join(t.TempDir(), "state")
					if err := os.Mkdir(dir, 0o700); err != nil {
						t.Fatal(err)
					}
					root = home.Root{Dir: dir, Database: filepath.Join(dir, flavor.DatabaseName)}
				}
				closes := 0
				err = app.prepareClaudeDigestFromStore(ctx, root, nil, claude.Stop{Session: session}, scope, worker,
					func() error { closes++; return nil }, runner, tc.setupObserver)
				wantPrepare := tc.setupObserver && tc.captureProofErr == nil
				if (worker.input.Expected.ID != "") != wantPrepare || (worker.commit != nil) != tc.preparedCapture {
					t.Fatalf("capture input = %+v, commit = %+v, error = %v", worker.input, worker.commit, err)
				}
				wantClaims := 0
				if tc.wantClaim {
					wantClaims = 1
					if worker.launch == nil || worker.launch.Expected.ID != binding.ID ||
						worker.launch.ProviderSession != session || worker.launch.Driver != core.DriverClaude ||
						worker.launch.Expected.Session.RuntimeState != "running" ||
						worker.launch.Expected.Session.ProviderSessionID == nil || *worker.launch.Expected.Session.ProviderSessionID != session {
						t.Fatalf("claim launch fence = %+v, worker error = %v", worker.launch, err)
					}
				}
				if worker.fittingReads != wantClaims || worker.claims != wantClaims || closes != wantClaims {
					t.Fatalf("fitting reads = %d, claims = %d, closes = %d, want %d each",
						worker.fittingReads, worker.claims, closes, wantClaims)
				}
			} else if tc.rechecking {
				batch := core.DigestChecklist{ID: "batch", IdentityID: identity.ID, AttemptToken: "attempt", State: core.DigestStateClaimed}
				claims := &claudeDigestFixture{}
				_, publishErr := publishStopDigest(ctx, claims, digest.ClaimedChecklist{Batch: batch, Text: "held"},
					recheck, nil, func(context.Context, []byte) (int, error) {
						t.Fatal("failed caller proof wrote the handoff")
						return 0, nil
					}, func() uint64 { return 10 })
				want := core.DigestSettlement{IdentityID: batch.IdentityID, ChecklistID: batch.ID, AttemptToken: batch.AttemptToken,
					Outcome: core.DigestStateDefinitelyUnsent, NowMs: 10}
				if publishErr != nil || !slices.Equal(claims.settled, []core.DigestSettlement{want}) {
					t.Fatalf("parent settlement = %+v, error = %v", claims.settled, publishErr)
				}
			} else if got := recheck(ctx); got != tc.wantProof {
				t.Fatalf("caller proof = %t, want %t", got, tc.wantProof)
			}
			if pidReads != wantPIDReads {
				t.Fatalf("PID locator reads = %d, want %d", pidReads, wantPIDReads)
			}
			var stderr bytes.Buffer
			if err != nil {
				if status := reportDigestWorkerFailure(&stderr, err); status != 1 {
					t.Fatalf("worker refusal status = %d", status)
				}
			}
			// An ordinary caller error or an error observing the owner remains raw.
			if tc.want == "" && (tc.launcherErr != nil || tc.ordinary && tc.callerErr != nil) {
				if !errors.Is(err, failure) {
					t.Fatalf("error = %v, want %v", err, failure)
				}
			} else if (err != nil) != (tc.want != "") {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
			if (store.continued == 1) != tc.wantContinue {
				t.Fatalf("continued %d times, want continuation %t", store.continued, tc.wantContinue)
			}
			if store.reads != wantSnapshotReads || store.rememberedReads != wantRememberedReads {
				t.Fatalf("snapshot reads = %d, remembered reads = %d, want %d and %d",
					store.reads, store.rememberedReads, wantSnapshotReads, wantRememberedReads)
			}
			if probes != tc.probes || stderr.String() != string(tc.want) {
				t.Fatalf("probes = %d, error = %v, stderr = %q, want %q", probes, err, stderr.String(), tc.want)
			}
		})
	}
}

func TestClaudeDigestRejectsMalformedHostPIDBeforeCallerProof(t *testing.T) {
	const socket = "/tmp/private-test"
	for _, tc := range []struct {
		name            string
		raw             *string
		ordinary        bool
		want            hookDigestRefusal
		wantCallerProbe bool
	}{
		{name: "absent", want: "launch:caller_probe", wantCallerProbe: true},
		{name: "empty", raw: new(""), want: "launch:host"},
		{name: "zero", raw: new("0"), want: "launch:host"},
		{name: "negative", raw: new("-1"), want: "launch:host"},
		{name: "double sign", raw: new("++42"), want: "launch:host"},
		{name: "whitespace", raw: new(" 42"), want: "launch:host"},
		{name: "nondecimal", raw: new("0x2a"), want: "launch:host"},
		{name: "invalid UTF-8", raw: new(string([]byte{0xff})), want: "launch:host"},
		{name: "overflow", raw: new("4294967296"), want: "launch:host"},
		{name: "valid signed text", raw: new("+42"), want: "launch:caller_probe", wantCallerProbe: true},
		{name: "valid minimum", raw: new("1"), want: "launch:caller_probe", wantCallerProbe: true},
		{name: "valid maximum", raw: new("4294967295"), want: "launch:caller_probe", wantCallerProbe: true},
		{name: "ordinary Stop with malformed PID", raw: new("no PID"), ordinary: true, wantCallerProbe: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pidReads, probes := 0, 0
			app := application{caller: callerSelector{
				lookup: func(key string) (string, bool) {
					if key == "CLAUDE_PID" {
						pidReads++
						if tc.raw == nil {
							return "", false
						}
						return *tc.raw, true
					}
					if !tc.wantCallerProbe {
						t.Fatalf("caller resolution read %s after malformed host evidence", key)
					}
					switch key {
					case "TMUX":
						return socket + ",42,0", true
					case "TMUX_PANE":
						return "%9", true
					default:
						return "", false
					}
				},
				probe: func(_ context.Context, ref ports.PaneRef) (core.EndpointProbe, error) {
					probes++
					if !tc.wantCallerProbe || ref.Server != socket || ref.PaneID != "%9" {
						t.Fatalf("unexpected pane probe: %+v", ref)
					}
					return core.EndpointProbe{}, errors.New("private snapshot failure")
				},
			}}
			runner := digestWorkerRun(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				t.Fatalf("unexpected process proof: %v", spec.Args)
				return ports.Bounded{}, nil
			})
			mode := claudeDigestBeforeCapture
			if tc.ordinary {
				mode = claudeOrdinaryStop
			}
			_, main, err := app.proveClaudeStop(t.Context(), home.Root{}, refusingHookStore{t: t},
				claude.Stop{Session: "session"}, nil, runner, mode)
			var stderr bytes.Buffer
			if err != nil {
				if status := reportDigestWorkerFailure(&stderr, err); status != 1 {
					t.Fatalf("worker refusal status = %d", status)
				}
			}
			if main.PID != 0 || pidReads > 1 || (pidReads == 1) == tc.ordinary ||
				probes > 1 || (probes == 1) != tc.wantCallerProbe || stderr.String() != string(tc.want) ||
				(err != nil) != (tc.want != "") {
				t.Fatalf("main = %+v, PID reads = %d, probes = %d, error = %v, stderr = %q, want %q",
					main, pidReads, probes, err, stderr.String(), tc.want)
			}
		})
	}
}

type digestCallerReadFailure struct {
	ports.Store
	reads int
	err   error
}

func (s *digestCallerReadFailure) Read(context.Context, func(ports.StoreTx) error) error {
	s.reads++
	return s.err
}

func TestClaudeDigestCallerStorageRefusals(t *testing.T) {
	server := core.ServerEvidence{Host: "tmux", ID: "fixture", Socket: "/tmp/private-test", PID: 42, StartTime: "1700000000"}
	busy := &storage.BusyError{}
	for _, tc := range []struct {
		name                          string
		readErr                       error
		ordinary, expired, rechecking bool
		want                          hookDigestRefusal
	}{
		{name: "busy", readErr: busy, want: "launch:caller:storage_busy"},
		{name: "other error", readErr: errors.New("private read failure"), want: "launch:caller:storage"},
		{name: "expired busy", readErr: busy, expired: true, want: "launch:deadline"},
		{name: "ordinary Stop", readErr: busy, ordinary: true},
		{name: "busy during parent recheck", readErr: busy, rechecking: true, want: "launch:caller:storage_busy"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := &agyDigestProbeDeadline{Context: t.Context(), deadline: time.Now().Add(time.Minute)}
			app := application{caller: callerSelector{
				lookup: func(key string) (string, bool) {
					switch key {
					case "TMUX":
						return server.Socket + ",42,0", true
					case "TMUX_PANE":
						return "%9", true
					default:
						return "", false
					}
				},
				probe: func(context.Context, ports.PaneRef) (core.EndpointProbe, error) {
					if tc.expired {
						ctx.deadline = time.Now().Add(-time.Second)
					}
					return core.EndpointProbe{State: core.EndpointProbeLive, Server: server,
						Panes: []core.PaneObservation{{ID: "%9", PID: 44}}}, nil
				},
			}}
			store := &digestCallerReadFailure{err: tc.readErr}
			runner := digestWorkerRun(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				t.Fatalf("process probe after failed storage read: %v", spec.Args)
				return ports.Bounded{}, nil
			})
			mode := claudeDigestBeforeCapture
			if tc.ordinary {
				mode = claudeOrdinaryStop
			} else if tc.rechecking {
				mode = claudeDigestFullProof
			}
			var proofErr error
			recheck := func(ctx context.Context) bool {
				var main core.ProcessIncarnation
				_, main, proofErr = app.proveClaudeStop(ctx, home.Root{}, store, claude.Stop{Session: "session"}, nil, runner, mode)
				return proofErr == nil && main.PID != 0
			}
			if tc.rechecking {
				batch := core.DigestChecklist{ID: "batch", IdentityID: "identity", AttemptToken: "attempt", State: core.DigestStateClaimed}
				claims := &claudeDigestFixture{}
				_, err := publishStopDigest(ctx, claims, digest.ClaimedChecklist{Batch: batch, Text: "held"},
					recheck, nil, func(context.Context, []byte) (int, error) {
						t.Fatal("failed storage proof wrote the handoff")
						return 0, nil
					}, func() uint64 { return 10 })
				want := core.DigestSettlement{IdentityID: batch.IdentityID, ChecklistID: batch.ID, AttemptToken: batch.AttemptToken,
					Outcome: core.DigestStateDefinitelyUnsent, NowMs: 10}
				if err != nil || !slices.Equal(claims.settled, []core.DigestSettlement{want}) {
					t.Fatalf("parent settlement = %+v, error = %v", claims.settled, err)
				}
			} else if recheck(ctx) {
				t.Fatal("failed storage read proved a caller")
			}
			var stderr bytes.Buffer
			if proofErr != nil {
				if status := reportDigestWorkerFailure(&stderr, proofErr); status != 1 {
					t.Fatalf("worker refusal status = %d", status)
				}
			}
			if store.reads != 1 || stderr.String() != string(tc.want) || (proofErr != nil) != (tc.want != "") {
				t.Fatalf("reads = %d, error = %v, stderr = %q, want %q", store.reads, proofErr, stderr.String(), tc.want)
			}
		})
	}
}

func TestEmbeddedCodexDigestPreservesCallerSnapshotRefusals(t *testing.T) {
	server := core.ServerEvidence{Host: "tmux", Socket: "/tmp/private-test", ID: "fixture", PID: 42, StartTime: "1700000000"}
	ref := ports.PaneRef{Server: server.Socket, PaneID: "%9"}
	failure := errors.New("private endpoint probe failure")
	for _, tc := range []struct {
		name, unboundCaller, conflict, awaiting, markerState         string
		probeErr, readErr, ownerErr, rememberedErr, placementErr     error
		retry, expire, commandExit, malformed, drift                 bool
		pinned, unobserved, rechecking                               bool
		processFailure, expireOnProcess, expireOnOwner, reusedCaller bool
		runtimeDrift, differentRuntimePID, expireOnRead, success     bool
		marked, missingOwner, paneDrift, supplied                    bool
		ended, unknown, plain, paneRuntime, awaitingSnapshot         bool
		ownerState, rememberedState                                  string
		badSession, placementDrift, reusedOwner                      bool
		activeProcessProbes                                          int
		wantProbes, wantReads, wantUnboundProbes                     int
		refusal                                                      hookDigestRefusal
		hostPID                                                      int
		expireOnCaller                                               bool
		channelLocator                                               string
	}{
		{name: "explicit failure", probeErr: failure, wantProbes: 1, refusal: "launch:caller_probe", rechecking: true},
		{name: "deadline wins over explicit failure", probeErr: failure, expire: true, wantProbes: 1, refusal: "launch:deadline"},
		{name: "command error recovers with one storage read", commandExit: true, retry: true, wantProbes: 2, wantReads: 1,
			unboundCaller: "live", wantUnboundProbes: 2, refusal: "launch:caller"},
		{name: "missing pane recovers with one storage read", retry: true, wantProbes: 2, wantReads: 1,
			unboundCaller: "live", wantUnboundProbes: 2, refusal: "launch:caller"},
		{name: "missing pane exhausts retry budget", retry: true, expire: true, wantProbes: 2, refusal: "launch:deadline"},
		{name: "pinned caller pane has different PID", pinned: true, wantProbes: 1, refusal: "launch:caller:pane"},
		{name: "selected caller unobserved", unobserved: true, refusal: "launch:caller"},
		{name: "malformed selector stays quiet", malformed: true},
		{name: "unproved server drift stays quiet", drift: true, wantProbes: 1},
		{name: "unbound pane settles recheck unsent", unboundCaller: "live", rechecking: true, wantProbes: 1, wantReads: 1,
			wantUnboundProbes: 2, refusal: "launch:caller"},
		{name: "unbound marked pane", unboundCaller: "live", marked: true, wantProbes: 1, wantReads: 1,
			wantUnboundProbes: 2, refusal: "launch:caller"},
		{name: "discovered binding with no owner", missingOwner: true, unboundCaller: "live",
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:binding"},
		{name: "discovered binding with no owner and absent caller", missingOwner: true, unboundCaller: "absent",
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 1, refusal: "launch:caller:process"},
		{name: "discovered binding with no owner and nested caller", missingOwner: true, unboundCaller: "nested",
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 1, refusal: "launch:caller:process"},
		{name: "discovered binding with no owner and unknown caller", missingOwner: true, unboundCaller: "?",
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:caller:process"},
		{name: "caller deadline precedes missing owner", missingOwner: true, unboundCaller: "absent", expireOnProcess: true,
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 1, refusal: "launch:deadline"},
		{name: "ownerless binding with changed pane incarnation stays quiet", missingOwner: true, paneDrift: true,
			wantProbes: 1, wantReads: 1},
		{name: "matching supplied IDs with missing stored owner", missingOwner: true, supplied: true, unboundCaller: "live",
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:binding"},
		{name: "unknown caller precedes missing stored owner with supplied IDs", missingOwner: true, supplied: true, unboundCaller: "?",
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:caller:process"},
		{name: "conflicting identity after caller proof", conflict: "identity", unboundCaller: "live",
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:binding"},
		{name: "conflicting binding settles scoped recheck unsent", conflict: "binding", unboundCaller: "live",
			rechecking: true, wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:binding"},
		{name: "unknown caller precedes conflicting binding", conflict: "binding", unboundCaller: "?",
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:caller:process"},
		{name: "caller deadline precedes conflicting identity", conflict: "identity", unboundCaller: "absent", expireOnProcess: true,
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 1, refusal: "launch:deadline"},
		{name: "conflicting binding with drifted pane stays quiet", conflict: "binding", paneDrift: true, wantProbes: 1, wantReads: 1},
		{name: "conflicting binding with ended binding stays quiet", conflict: "binding", ended: true, wantProbes: 1, wantReads: 1},
		{name: "malformed supplied binding stays quiet", conflict: "malformed", wantProbes: 1, wantReads: 1},
		{name: "different supplied owner PID settles scoped recheck unsent", conflict: "owner PID", unboundCaller: "live", rechecking: true,
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:binding"},
		{name: "same supplied owner PID with different start", conflict: "owner start", unboundCaller: "live",
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:binding"},
		{name: "explicit caller failure precedes supplied owner PID conflict", conflict: "owner PID", unboundCaller: "error",
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 1, refusal: "launch:caller:process"},
		{name: "caller deadline precedes supplied owner start conflict", conflict: "owner start", unboundCaller: "absent", expireOnProcess: true,
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 1, refusal: "launch:deadline"},
		{name: "invalid supplied owner stays quiet", conflict: "invalid owner", wantProbes: 1, wantReads: 1},
		{name: "supplied owner conflict with changed pane stays quiet", conflict: "owner start", paneDrift: true,
			wantProbes: 1, wantReads: 1},
		{name: "supplied owner conflict with ended binding stays quiet", conflict: "owner PID", ended: true,
			wantProbes: 1, wantReads: 1},
		{name: "ended binding after live caller proof", ended: true, unboundCaller: "live",
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:binding"},
		{name: "unknown binding outside continuation settles scoped recheck unsent", unknown: true, supplied: true,
			unboundCaller: "live", rechecking: true, wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:binding"},
		{name: "unknown caller precedes ended binding refusal", ended: true, unboundCaller: "?",
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:caller:process"},
		{name: "caller deadline precedes ended binding refusal", ended: true, unboundCaller: "absent", expireOnProcess: true,
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 1, refusal: "launch:deadline"},
		{name: "ended binding on changed pane stays quiet", ended: true, paneDrift: true, wantProbes: 1, wantReads: 1},
		{name: "awaiting binding retains embedded probe", awaiting: "ended", processFailure: true,
			wantProbes: 1, wantReads: 1, awaitingSnapshot: true, refusal: "launch:caller:process"},
		{name: "ended plain binding retains embedded probe", ended: true, plain: true, processFailure: true,
			wantProbes: 1, wantReads: 1, refusal: "launch:caller:process"},
		{name: "ended pane-owned runtime retains embedded probe", ended: true, paneRuntime: true, processFailure: true,
			wantProbes: 1, wantReads: 1, refusal: "launch:caller:process"},
		{name: "awaiting clear with conflicting identity", awaiting: "cleared", conflict: "identity", unboundCaller: "live",
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:binding"},
		{name: "awaiting resume with conflicting binding settles scoped recheck unsent", awaiting: "resumed", conflict: "binding",
			unboundCaller: "live", rechecking: true, wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:binding"},
		{name: "awaiting after end with conflicting launcher start", awaiting: "ended", conflict: "owner start", unboundCaller: "live",
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:binding"},
		{name: "unknown caller precedes awaiting coordinate conflict", awaiting: "cleared", conflict: "binding", unboundCaller: "?",
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:caller:process"},
		{name: "caller deadline precedes awaiting launcher conflict", awaiting: "ended", conflict: "owner PID",
			unboundCaller: "absent", expireOnProcess: true, wantProbes: 1, wantReads: 1, wantUnboundProbes: 1, refusal: "launch:deadline"},
		{name: "awaiting conflict with changed pane stays quiet", awaiting: "resumed", conflict: "binding", paneDrift: true,
			wantProbes: 1, wantReads: 1},
		{name: "awaiting conflict with malformed scope stays quiet", awaiting: "ended", conflict: "malformed",
			wantProbes: 1, wantReads: 1},
		{name: "awaiting conflict with missing stored owner stays quiet", awaiting: "cleared", conflict: "binding", missingOwner: true,
			wantProbes: 1, wantReads: 1},
		{name: "awaiting conflict with pane-owned runtime stays quiet", awaiting: "cleared", conflict: "binding", paneRuntime: true,
			wantProbes: 1, wantReads: 1},
		{name: "running conflict on empty marker settles scoped recheck unsent", conflict: "identity", markerState: "empty",
			unboundCaller: "live", rechecking: true, wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:binding"},
		{name: "awaiting launcher conflict on competing marker", awaiting: "ended", conflict: "owner start", markerState: "competing",
			unboundCaller: "live", wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:binding"},
		{name: "caller failure precedes empty marker conflict refusal", conflict: "binding", markerState: "empty", unboundCaller: "?",
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:caller:process"},
		{name: "caller deadline precedes competing marker conflict refusal", awaiting: "cleared", conflict: "binding", markerState: "competing",
			unboundCaller: "absent", expireOnProcess: true, wantProbes: 1, wantReads: 1, wantUnboundProbes: 1, refusal: "launch:deadline"},
		{name: "conflicting scope with unknown marker stays quiet", conflict: "binding", markerState: "unknown",
			wantProbes: 1, wantReads: 1},
		{name: "conflicting scope with foreign marker stays quiet", conflict: "binding", markerState: "foreign",
			wantProbes: 1, wantReads: 1},
		{name: "conflicting scope with malformed marker stays quiet", conflict: "binding", markerState: "malformed",
			wantProbes: 1, wantReads: 1},
		{name: "conflicting scope with empty marker on changed pane stays quiet", conflict: "binding", markerState: "empty", paneDrift: true,
			wantProbes: 1, wantReads: 1},
		{name: "scope conflict on empty marker without stored owner stays quiet", conflict: "binding", markerState: "empty", missingOwner: true,
			wantProbes: 1, wantReads: 1},
		{name: "scope conflict on empty marker with pane-owned runtime stays quiet", conflict: "binding", markerState: "empty", paneRuntime: true,
			wantProbes: 1, wantReads: 1},
		{name: "matching running launch on empty marker settles scoped recheck unsent", supplied: true, markerState: "empty",
			unboundCaller: "live", rememberedState: "exact", rechecking: true, wantProbes: 1, wantReads: 2, wantUnboundProbes: 2, refusal: "launch:endpoint"},
		{name: "discovered running launch on competing marker verifies thread", markerState: "competing", unboundCaller: "live",
			rememberedState: "exact", wantProbes: 1, wantReads: 2, wantUnboundProbes: 2, refusal: "launch:endpoint"},
		{name: "different caller PID precedes remembered and marker checks", markerState: "empty", unboundCaller: "live",
			differentRuntimePID: true, rememberedErr: failure, wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:session"},
		{name: "reused caller PID precedes marker check", markerState: "competing", unboundCaller: "live", reusedCaller: true,
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:session"},
		{name: "wrong provider session precedes remembered and marker checks", markerState: "empty", unboundCaller: "live",
			badSession: true, rememberedState: "different", wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:session"},
		{name: "unproved caller precedes running marker refusal", markerState: "empty", unboundCaller: "?",
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:caller:process"},
		{name: "remembered thread mismatch precedes running marker refusal", markerState: "competing", unboundCaller: "live",
			rememberedState: "different", wantProbes: 1, wantReads: 2, wantUnboundProbes: 2, refusal: "launch:remembered"},
		{name: "remembered snapshot drift stays quiet", markerState: "empty", unboundCaller: "live", rememberedState: "drift",
			wantProbes: 1, wantReads: 2, wantUnboundProbes: 2},
		{name: "remembered storage busy precedes marker refusal", markerState: "empty", unboundCaller: "live",
			rememberedErr: &storage.BusyError{}, wantProbes: 1, wantReads: 2, wantUnboundProbes: 2, refusal: "launch:caller:storage_busy"},
		{name: "remembered storage failure at deadline precedes marker refusal", markerState: "competing", unboundCaller: "live",
			rememberedErr: failure, expireOnProcess: true, wantProbes: 1, wantReads: 2, wantUnboundProbes: 2, refusal: "launch:deadline"},
		{name: "running launch on unknown marker stays quiet", markerState: "unknown", wantProbes: 1, wantReads: 1},
		{name: "running launch on changed pane with empty marker stays quiet", markerState: "empty", paneDrift: true,
			wantProbes: 1, wantReads: 1},
		{name: "matching awaiting launch on empty marker observes live owner and settles unsent", supplied: true,
			awaiting: "cleared", markerState: "empty", unboundCaller: "live", ownerState: "S", rechecking: true,
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 3, refusal: "launch:binding"},
		{name: "discovered awaiting launch on competing marker observes stopped owner", awaiting: "resumed", markerState: "competing",
			unboundCaller: "live", ownerState: "T", wantProbes: 1, wantReads: 1, wantUnboundProbes: 3, refusal: "launch:binding"},
		{name: "awaiting empty marker with unknown owner", awaiting: "ended", markerState: "empty", unboundCaller: "live", ownerState: "?",
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 3, refusal: "launch:binding"},
		{name: "awaiting competing marker with owner probe error", awaiting: "ended", markerState: "competing",
			unboundCaller: "live", ownerErr: failure, wantProbes: 1, wantReads: 1, wantUnboundProbes: 3, refusal: "launch:continuation:owner_probe"},
		{name: "awaiting empty marker with expired owner probe error", awaiting: "ended", markerState: "empty",
			unboundCaller: "live", ownerErr: failure, expireOnOwner: true, wantProbes: 1, wantReads: 1, wantUnboundProbes: 3, refusal: "launch:deadline"},
		{name: "awaiting empty marker with different runtime PID refuses before owner", awaiting: "cleared", markerState: "empty",
			unboundCaller: "live", differentRuntimePID: true, wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:binding"},
		{name: "awaiting competing marker with reused runtime PID refuses before owner", awaiting: "resumed", markerState: "competing",
			unboundCaller: "live", reusedCaller: true, wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:binding"},
		{name: "awaiting empty marker with unproved caller refuses before owner", awaiting: "ended", markerState: "empty",
			unboundCaller: "?", wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:caller:process"},
		{name: "awaiting with unknown marker stays quiet", awaiting: "ended", markerState: "unknown", wantProbes: 1, wantReads: 1},
		{name: "matching awaiting scope with pane drift stays quiet", supplied: true, awaiting: "ended", markerState: "empty", paneDrift: true,
			wantProbes: 1, wantReads: 1},
		{name: "ownerless discovery on competing marker stays quiet", missingOwner: true, markerState: "competing",
			wantProbes: 1, wantReads: 1},
		{name: "unbound caller inventory error", unboundCaller: "error", wantProbes: 1, wantReads: 1,
			wantUnboundProbes: 1, refusal: "launch:caller:process"},
		{name: "unbound caller nonzero inventory", unboundCaller: "nonzero", wantProbes: 1, wantReads: 1,
			wantUnboundProbes: 1, refusal: "launch:caller:process"},
		{name: "unbound caller absent", unboundCaller: "absent", wantProbes: 1, wantReads: 1, wantUnboundProbes: 1,
			refusal: "launch:caller:process"},
		{name: "unbound caller absent after deadline", unboundCaller: "absent", expireOnProcess: true,
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 1, refusal: "launch:deadline"},
		{name: "unbound caller nested", unboundCaller: "nested", wantProbes: 1, wantReads: 1, wantUnboundProbes: 1, refusal: "launch:caller:process"},
		{name: "unbound caller unknown", unboundCaller: "?", wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:caller:process"},
		{name: "unbound caller stopped", unboundCaller: "T", wantProbes: 1, wantReads: 1,
			wantUnboundProbes: 2, refusal: "launch:caller:process"},
		{name: "unbound caller gone", unboundCaller: "Z", wantProbes: 1, wantReads: 1,
			wantUnboundProbes: 2, refusal: "launch:caller:process"},
		{name: "unbound caller fails after deadline", unboundCaller: "error", expireOnProcess: true, wantProbes: 1, wantReads: 1,
			wantUnboundProbes: 1, refusal: "launch:deadline"},
		{name: "busy snapshot settles recheck unsent", readErr: &storage.BusyError{}, rechecking: true,
			wantProbes: 1, wantReads: 1, refusal: "launch:caller:storage_busy"},
		{name: "generic snapshot error", readErr: failure, wantProbes: 1, wantReads: 1,
			refusal: "launch:caller:storage"},
		{name: "deadline during busy snapshot", readErr: &storage.BusyError{}, expireOnRead: true,
			wantProbes: 1, wantReads: 1, refusal: "launch:deadline"},
		{name: "matching host PID proof agrees with ordinary preparation", hostPID: 45, success: true, wantProbes: 1, wantReads: 2},
		{name: "zero host PID proof stays unchanged", success: true, wantProbes: 1, wantReads: 2},
		{name: "empty inherited binding refuses before wrong session and remembered read", hostPID: 45,
			channelLocator: "empty binding", badSession: true, rememberedErr: failure, activeProcessProbes: 6,
			wantProbes: 1, wantReads: 1, refusal: "launch:process", rechecking: true},
		{name: "malformed inherited generation refuses even with unsupported host mode", channelLocator: "malformed generation",
			activeProcessProbes: 6, wantProbes: 1, wantReads: 1, refusal: "launch:process"},
		{name: "inherited pair refuses before awaiting owner and continuation", hostPID: 45, channelLocator: "pair",
			awaiting: "resumed", awaitingSnapshot: true, activeProcessProbes: 6, wantProbes: 1, wantReads: 1,
			refusal: "launch:process"},
		{name: "inherited pair refuses before inactive marker and remembered thread", hostPID: 45,
			channelLocator: "pair", markerState: "empty", unboundCaller: "live", rememberedErr: failure,
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:process"},
		{name: "pane failure precedes inherited locator", channelLocator: "pair", probeErr: failure,
			wantProbes: 1, refusal: "launch:caller_probe"},
		{name: "storage failure precedes inherited locator", channelLocator: "pair", readErr: failure,
			wantProbes: 1, wantReads: 1, refusal: "launch:caller:storage"},
		{name: "unbound caller wins over inherited locator", hostPID: 45, channelLocator: "pair", unboundCaller: "live",
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:caller"},
		{name: "missing launch owner wins over inherited locator", channelLocator: "pair", missingOwner: true, unboundCaller: "live",
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:binding"},
		{name: "different host PID wins over inherited locator", hostPID: 48, channelLocator: "pair", activeProcessProbes: 2,
			wantProbes: 1, wantReads: 1, refusal: "launch:caller:process"},
		{name: "independent host mismatch precedes running session proof", hostPID: 48, badSession: true, supplied: true,
			activeProcessProbes: 2, rechecking: true, wantProbes: 1, wantReads: 1, refusal: "launch:caller:process"},
		{name: "deadline wins over independent host mismatch", hostPID: 48, expireOnCaller: true,
			activeProcessProbes: 2, wantProbes: 1, wantReads: 1, refusal: "launch:deadline"},
		{name: "independent host mismatch precedes awaiting continuation", hostPID: 48, awaiting: "resumed",
			activeProcessProbes: 2, wantProbes: 1, wantReads: 1, awaitingSnapshot: true, refusal: "launch:caller:process"},
		{name: "independent host mismatch precedes unbound caller refusal", hostPID: 48, unboundCaller: "live",
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:caller:process"},
		{name: "matching host PID keeps unbound caller refusal", hostPID: 45, unboundCaller: "live",
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:caller"},
		{name: "independent host mismatch precedes inactive awaiting owner", hostPID: 48, awaiting: "ended",
			markerState: "empty", unboundCaller: "live", ownerState: "S",
			wantProbes: 1, wantReads: 1, wantUnboundProbes: 2, refusal: "launch:caller:process"},
		{name: "active remembered mismatch settles scoped recheck before owner", supplied: true, rechecking: true,
			rememberedState: "different", activeProcessProbes: 6, wantProbes: 1, wantReads: 2, refusal: "launch:remembered"},
		{name: "active remembered snapshot drift stays quiet without owner probe", rememberedState: "drift",
			activeProcessProbes: 6, wantProbes: 1, wantReads: 2},
		{name: "active remembered storage busy precedes owner probe", rememberedErr: &storage.BusyError{},
			activeProcessProbes: 6, wantProbes: 1, wantReads: 2, refusal: "launch:caller:storage_busy"},
		{name: "active remembered failure at deadline precedes owner probe", rememberedErr: failure, expireOnProcess: true,
			activeProcessProbes: 6, wantProbes: 1, wantReads: 2, refusal: "launch:deadline"},
		{name: "active wrong session stops before remembered and owner", badSession: true, rememberedErr: failure,
			activeProcessProbes: 6, wantProbes: 1, wantReads: 1, refusal: "launch:session"},
		{name: "active stopped owner settles scoped recheck unsent", supplied: true, rechecking: true, rememberedState: "exact",
			ownerState: "T", activeProcessProbes: 7, wantProbes: 1, wantReads: 2, refusal: "launch:owner_not_live"},
		{name: "active gone owner keeps refusal after deadline", rememberedState: "exact", ownerState: "Z", expireOnOwner: true,
			activeProcessProbes: 7, wantProbes: 1, wantReads: 2, refusal: "launch:owner_not_live"},
		{name: "active reused owner keeps refusal after deadline", rememberedState: "exact", reusedOwner: true, expireOnOwner: true,
			activeProcessProbes: 7, wantProbes: 1, wantReads: 2, refusal: "launch:owner"},
		{name: "active unknown owner reports owner probe refusal", rememberedState: "exact", ownerState: "?",
			activeProcessProbes: 7, wantProbes: 1, wantReads: 2, refusal: "launch:owner_probe"},
		{name: "active owner probe error reports owner probe refusal", rememberedState: "exact", ownerErr: failure,
			activeProcessProbes: 7, wantProbes: 1, wantReads: 2, refusal: "launch:owner_probe"},
		{name: "active owner probe error after deadline reports deadline", rememberedState: "exact", ownerErr: failure, expireOnOwner: true,
			activeProcessProbes: 7, wantProbes: 1, wantReads: 2, refusal: "launch:deadline"},
		{name: "active exact owner after deadline reports deadline", rememberedState: "exact", expireOnOwner: true,
			activeProcessProbes: 7, wantProbes: 1, wantReads: 2, refusal: "launch:deadline"},
		{name: "active final placement error remains raw", rememberedState: "exact", placementErr: failure,
			activeProcessProbes: 8, wantProbes: 1, wantReads: 2},
		{name: "active final placement drift stops after remembered and owner checks", rememberedState: "exact", placementDrift: true,
			activeProcessProbes: 8, wantProbes: 1, wantReads: 2},
		{name: "explicit caller process failure settles recheck unsent", processFailure: true, rechecking: true,
			wantProbes: 1, wantReads: 1, refusal: "launch:caller:process"},
		{name: "proved runtime drift settles recheck unsent", runtimeDrift: true, rechecking: true,
			wantProbes: 1, wantReads: 1, refusal: "launch:session"},
		{name: "awaiting reused PID settles scoped recheck unsent", awaiting: "cleared", supplied: true, runtimeDrift: true,
			rechecking: true, wantProbes: 1, wantReads: 1, awaitingSnapshot: true, refusal: "launch:binding"},
		{name: "awaiting different PID refuses before launcher", awaiting: "resumed", runtimeDrift: true, differentRuntimePID: true,
			wantProbes: 1, wantReads: 1, awaitingSnapshot: true, refusal: "launch:binding"},
		{name: "awaiting caller error precedes runtime fence", awaiting: "ended", supplied: true, processFailure: true,
			wantProbes: 1, wantReads: 1, awaitingSnapshot: true, refusal: "launch:caller:process"},
		{name: "awaiting caller error after deadline precedes runtime fence", awaiting: "ended", supplied: true,
			processFailure: true, expireOnProcess: true, wantProbes: 1, wantReads: 1, awaitingSnapshot: true, refusal: "launch:deadline"},
		{name: "active awaiting stopped owner settles scoped recheck unsent", awaiting: "cleared", supplied: true, rechecking: true,
			ownerState: "T", activeProcessProbes: 7, wantProbes: 1, wantReads: 1, awaitingSnapshot: true, refusal: "launch:binding"},
		{name: "active awaiting gone owner keeps binding refusal after deadline", awaiting: "resumed",
			ownerState: "Z", expireOnOwner: true, activeProcessProbes: 7, wantProbes: 1, wantReads: 1, awaitingSnapshot: true, refusal: "launch:binding"},
		{name: "active awaiting unknown owner reports binding refusal", awaiting: "ended", ownerState: "?",
			activeProcessProbes: 7, wantProbes: 1, wantReads: 1, awaitingSnapshot: true, refusal: "launch:binding"},
		{name: "active awaiting reused owner reports binding refusal", awaiting: "cleared", reusedOwner: true,
			activeProcessProbes: 7, wantProbes: 1, wantReads: 1, awaitingSnapshot: true, refusal: "launch:binding"},
		{name: "active awaiting owner error reports continuation refusal", awaiting: "resumed", ownerErr: failure,
			activeProcessProbes: 7, wantProbes: 1, wantReads: 1, awaitingSnapshot: true, refusal: "launch:continuation:owner_probe"},
		{name: "active awaiting owner error at deadline reports deadline", awaiting: "ended", ownerErr: failure,
			expireOnOwner: true, activeProcessProbes: 7, wantProbes: 1, wantReads: 1, awaitingSnapshot: true, refusal: "launch:deadline"},
		{name: "active awaiting exact owner retains placement and binding refusal", awaiting: "ended", ownerState: "S",
			activeProcessProbes: 8, wantProbes: 1, wantReads: 1, awaitingSnapshot: true, refusal: "launch:binding"},
		{name: "active awaiting placement error after exact owner stays raw", awaiting: "ended", placementErr: failure,
			activeProcessProbes: 8, wantProbes: 1, wantReads: 1, awaitingSnapshot: true},
		{name: "caller process failure after deadline", processFailure: true, expireOnProcess: true,
			wantProbes: 1, wantReads: 1, refusal: "launch:deadline"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deadline := time.Now().Add(time.Minute)
			ctx := &agyDigestProbeDeadline{Context: t.Context(), deadline: deadline}
			env := map[string]string{"TMUX": server.Socket + ",42,0", "TMUX_PANE": ref.PaneID}
			switch tc.channelLocator {
			case "empty binding":
				env["TMT_CODEX_CHANNEL_BINDING"] = ""
			case "malformed generation":
				env["TMT_CODEX_CHANNEL_GENERATION"] = "invalid"
			case "pair":
				env["TMT_CODEX_CHANNEL_BINDING"] = "00000000-0000-4000-8000-000000000004"
				env["TMT_CODEX_CHANNEL_GENERATION"] = "00000000-0000-4000-8000-000000000005"
			}
			if tc.malformed {
				env["TMUX_PANE"] = "bad-pane"
			}
			if tc.pinned || tc.unobserved {
				delete(env, "TMUX_PANE")
			}
			resolutions, discoveries, probes := 0, 0, 0
			claimChecks := 0
			store := &claudeRememberedFixture{t: t, rememberedErr: tc.rememberedErr}
			var marker *core.BindingMarker
			if tc.readErr != nil {
				store.readFailure = func() error {
					if tc.expireOnRead {
						ctx.deadline = time.Now().Add(-time.Second)
					}
					return tc.readErr
				}
			}
			if tc.processFailure || tc.runtimeDrift || tc.success || tc.marked || tc.missingOwner || tc.conflict != "" || tc.ended || tc.unknown || tc.awaiting != "" || tc.supplied || tc.markerState != "" || tc.activeProcessProbes != 0 {
				identities, identity, _ := requestIdentitiesFixture()
				owner := core.ProcessIncarnation{PID: 46, StartIdentity: hookStart}
				main := core.ProcessIncarnation{PID: 45, StartIdentity: hookStart}
				binding := core.Binding{ID: "00000000-0000-4000-8000-000000000004", IdentityID: identity.ID, Server: server, PaneID: ref.PaneID,
					PanePID: 44, PaneIncarnation: new(hookStart),
					Session: core.BindingSessionState{RuntimeState: "running", LaunchOwner: &owner, Runtime: &main,
						ProviderSessionID: new("session")}}
				switch {
				case tc.ended:
					binding.Session.RuntimeState = "ended"
				case tc.unknown || tc.awaiting != "":
					binding.Session.RuntimeState = "unknown"
				}
				if tc.awaiting != "" {
					binding.Session.LastTransition = new(tc.awaiting)
				}
				if tc.plain {
					binding.Session.PlainProgram = new("sh")
				}
				if tc.paneRuntime {
					main.PID = binding.PanePID
				}
				if tc.differentRuntimePID {
					main.PID = 47
				}
				if tc.badSession {
					binding.Session.ProviderSessionID = new("other-session")
				}
				if tc.success || tc.rememberedState != "" {
					prior := binding
					selected := "session"
					switch tc.rememberedState {
					case "different":
						selected = "other-session"
					case "drift":
						prior.Session.ProviderSessionID = new("changed-session")
					}
					store.remembered = &core.ResumeSnapshot{Identity: *identity, PriorBinding: &prior,
						Selected: &core.ResumeSession{Driver: core.DriverCodex, ProviderSession: selected}}
				}
				marker = new(binding.Marker(*identity))
				store.callerTestTx.identityTxFake = identityTxFake{records: identities.records}
				if !tc.marked {
					if tc.missingOwner {
						binding.Session.LaunchOwner = nil
					}
					store.callerBindingRepo.row = binding
				}
			}
			app := application{store: store, caller: callerSelector{
				lookup: func(key string) (string, bool) {
					if key == "TMUX" {
						resolutions++
					}
					value, ok := env[key]
					return value, ok
				},
				discover: func(_ context.Context, socket string, pid uint64, pane string, _ int) (tmux.PaneSnapshot, error) {
					// The callback's one check of its supplied claim (native
					// observed_hook_pane :1153, one display-message) is answered
					// with the claimed pane, once; every other discovery is still
					// refused below.
					if pane == ref.PaneID && socket == ref.Server && pid == server.PID {
						if claimChecks++; claimChecks > 1 {
							t.Fatalf("the supplied claim was checked %d times", claimChecks)
						}
						return tmux.PaneSnapshot{Pane: ref, Server: server}, nil
					}
					discoveries++
					if (!tc.pinned && !tc.unobserved) || socket != ref.Server || pid != server.PID || pane != "" {
						t.Fatalf("unexpected caller discovery: %s/%d/%q", socket, pid, pane)
					}
					if tc.unobserved {
						return tmux.PaneSnapshot{}, tmux.ErrCallerUnobserved
					}
					return tmux.PaneSnapshot{Pane: ref, Server: server, Process: core.ProcessIncarnation{PID: 43, StartIdentity: hookStart}}, nil
				},
				probe: func(probeCtx context.Context, pane ports.PaneRef) (core.EndpointProbe, error) {
					probes++
					gotDeadline, bounded := probeCtx.Deadline()
					if pane != ref || !bounded || !gotDeadline.Equal(deadline) || probes > tc.wantProbes {
						t.Fatalf("unexpected probe %d for %+v with deadline %v", probes, pane, gotDeadline)
					}
					if tc.expire && probes == tc.wantProbes {
						ctx.deadline = time.Now().Add(-time.Second)
					}
					if tc.retry && probes == 1 && tc.commandExit {
						client := tmux.Client{Path: "/fixture/tmux", Process: digestWorkerRun(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
							return ports.Bounded{ExitCode: 1}, nil
						})}
						_, err := client.ProbeBinding(probeCtx, ref)
						if !tmux.IsCommandFailure(err) {
							t.Fatalf("expected tmux command failure, got %v", err)
						}
						return core.EndpointProbe{}, err
					}
					probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: server}
					if tc.drift {
						probe.Server.PID++
					}
					if !tc.retry || probes > 1 && !tc.expire {
						start := hookStart
						if tc.paneDrift {
							start = "ps-v1:Sun Jan 2 00:00:00 2000"
						}
						observedPane := core.PaneObservation{ID: ref.PaneID, PID: 44, Incarnation: &start, Marker: marker}
						switch tc.markerState {
						case "empty", "unknown":
							observedPane.Marker = nil
							observedPane.MarkerEmpty = tc.markerState == "empty"
						case "competing", "foreign", "malformed":
							other := *marker
							other.BindingID = "00000000-0000-4000-8000-000000000006"
							if tc.markerState == "foreign" {
								other.ServerID = "other-server"
							}
							if tc.markerState == "malformed" {
								other.BindingID = "invalid"
							}
							observedPane.Marker = &other
						}
						probe.Panes = []core.PaneObservation{observedPane}
					}
					return probe, tc.probeErr
				},
			}}
			processProbes := 0
			activeRememberedReads := 1
			wantArgsPID := 0
			runner := digestWorkerRun(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				// A nested caller and a placed owner are both checked for runner arguments.
				// Keep that lookup separate from the caller and owner proof steps.
				if wantArgsPID != 0 {
					if !slices.Equal(spec.Args, []string{"-o", "args=", "-p", fmt.Sprint(wantArgsPID)}) {
						t.Fatalf("expected arguments for PID %d, got %v", wantArgsPID, spec.Args)
					}
					wantArgsPID = 0
					return ports.Bounded{Stdout: []byte(flavor.Binary + " run worker codex\n")}, nil
				}
				processProbes++
				if tc.expireOnCaller && processProbes == 2 {
					ctx.deadline = time.Now().Add(-time.Second)
				}
				if tc.unboundCaller != "" {
					switch {
					case slices.Equal(spec.Args, []string{"-A", "-o", "pid=,ppid=,comm="}):
						if tc.expireOnProcess {
							ctx.deadline = time.Now().Add(-time.Second)
						}
						switch tc.unboundCaller {
						case "absent":
							return ports.Bounded{}, nil
						case "nonzero":
							return ports.Bounded{ExitCode: 1}, nil
						case "error":
							return ports.Bounded{}, failure
						case "nested":
							wantArgsPID = os.Getpid()
							return ports.Bounded{Stdout: fmt.Appendf(nil, "44 1 sh\n46 44 codex\n45 46 codex\n%d 45 %s\n", os.Getpid(), flavor.Binary)}, nil
						default:
							return ports.Bounded{Stdout: fmt.Appendf(nil, "44 1 sh\n45 44 codex\n%d 45 %s\n", os.Getpid(), flavor.Binary)}, nil
						}
					case len(spec.Args) == 6 && spec.Args[1] == "45":
						state := tc.unboundCaller
						if state == "live" {
							state = "S"
						}
						start := "Sat Jan 1 00:00:00 2000"
						if tc.reusedCaller {
							start = "Sun Jan 2 00:00:00 2000"
						}
						return ports.Bounded{Stdout: fmt.Appendf(nil, "%s %s\n", start, state)}, nil
					case len(spec.Args) == 6 && spec.Args[1] == "46" && (tc.ownerState != "" || tc.ownerErr != nil):
						if tc.expireOnOwner {
							ctx.deadline = time.Now().Add(-time.Second)
						}
						return ports.Bounded{Stdout: fmt.Appendf(nil, "Sat Jan 1 00:00:00 2000 %s\n", tc.ownerState)}, tc.ownerErr
					}
				}
				if tc.processFailure && processProbes == 1 &&
					slices.Equal(spec.Args, []string{"-A", "-o", "pid=,ppid=,pgid=,tpgid=,comm="}) {
					if tc.expireOnProcess {
						ctx.deadline = time.Now().Add(-time.Second)
					}
					return ports.Bounded{}, failure
				}
				if tc.runtimeDrift || tc.success || tc.activeProcessProbes != 0 {
					switch {
					case spec.Args[0] == "-A":
						if processProbes == 8 && store.rememberedReads != activeRememberedReads {
							t.Fatalf("placement check after %d remembered reads, want %d", store.rememberedReads, activeRememberedReads)
						}
						if processProbes == 8 && (tc.placementDrift || tc.placementErr != nil) {
							return ports.Bounded{}, tc.placementErr
						}
						wantArgsPID = 46
						return ports.Bounded{Stdout: fmt.Appendf(nil,
							"44 1 44 45 sh\n46 44 45 45 %s\n45 46 45 45 codex\n%d 45 45 45 %s\n", flavor.Binary, os.Getpid(), flavor.Binary)}, nil
					case len(spec.Args) == 6 && spec.Args[1] == "45":
						if !tc.runtimeDrift || tc.differentRuntimePID {
							return ports.Bounded{Stdout: []byte("Sat Jan 1 00:00:00 2000 S\n")}, nil
						}
						return ports.Bounded{Stdout: []byte("Sun Jan 2 00:00:00 2000 S\n")}, nil
					case len(spec.Args) == 6 && spec.Args[1] == "46" && (tc.success || tc.activeProcessProbes >= 7):
						if processProbes == 7 && store.rememberedReads != activeRememberedReads {
							t.Fatalf("owner probe after %d remembered reads, want %d", store.rememberedReads, activeRememberedReads)
						}
						state := tc.ownerState
						if state == "" {
							state = "S"
						}
						start := "Sat Jan 1 00:00:00 2000"
						if tc.reusedOwner {
							start = "Sun Jan 2 00:00:00 2000"
						}
						if tc.expireOnOwner {
							ctx.deadline = time.Now().Add(-time.Second)
						}
						return ports.Bounded{Stdout: fmt.Appendf(nil, "%s %s\n", start, state)}, tc.ownerErr
					case len(spec.Args) == 4 && spec.Args[1] == "45" && spec.Args[3] == "comm=":
						return ports.Bounded{Stdout: []byte("/fixture/codex\n")}, nil
					case len(spec.Args) == 4 && spec.Args[1] == "45" && spec.Args[3] == "args=":
						if tc.expireOnProcess {
							ctx.deadline = time.Now().Add(-time.Second)
						}
						return ports.Bounded{Stdout: []byte("/fixture/codex --no-daemon\n")}, nil
					}
				}
				t.Fatalf("unexpected process probe: %v", spec.Args)
				return ports.Bounded{}, nil
			})
			var applied *codexHookEvidence
			before := hookNowMs()
			var scope *core.HookCaptureLaunch
			if tc.supplied || tc.conflict != "" {
				binding := store.callerBindingRepo.row
				scope = &core.HookCaptureLaunch{IdentityID: binding.IdentityID, BindingID: binding.ID, OwnerPID: 46, OwnerStart: hookStart}
				switch tc.conflict {
				case "identity":
					scope.IdentityID = "00000000-0000-4000-8000-000000000005"
				case "binding":
					scope.BindingID = "00000000-0000-4000-8000-000000000005"
				case "malformed":
					scope.BindingID = "invalid"
				case "owner PID":
					scope.OwnerPID++
				case "owner start":
					scope.OwnerStart = "ps-v1:Sun Jan 2 00:00:00 2000"
				case "invalid owner":
					scope.OwnerPID = 0
				}
			}
			prove := func(ctx context.Context) error {
				return app.withEmbeddedCodexDigestLaunch(ctx, home.Root{}, "session", scope, runner, tc.hostPID,
					func(_ core.HookCaptureLaunch, evidence codexHookEvidence) error {
						if !tc.success || applied != nil || processProbes != 8 || store.rememberedReads != 1 {
							t.Fatal("unexpected Digest apply")
						}
						applied = &evidence
						return nil
					})
			}
			var err error
			if tc.rechecking {
				batch := core.DigestChecklist{ID: "batch", IdentityID: "worker", AttemptToken: "attempt", State: core.DigestStateClaimed}
				claims := &claudeDigestFixture{}
				_, publishErr := publishStopDigest(ctx, claims, digest.ClaimedChecklist{Batch: batch, Text: "held"},
					func(ctx context.Context) bool { err = prove(ctx); return err == nil }, nil,
					func(context.Context, []byte) (int, error) {
						t.Fatal("caller refusal wrote a handoff")
						return 0, nil
					}, func() uint64 { return 10 })
				want := core.DigestSettlement{IdentityID: batch.IdentityID, ChecklistID: batch.ID, AttemptToken: batch.AttemptToken,
					Outcome: core.DigestStateDefinitelyUnsent, NowMs: 10}
				if publishErr != nil || !slices.Equal(claims.settled, []core.DigestSettlement{want}) {
					t.Fatalf("parent settlement = %+v, error = %v", claims.settled, publishErr)
				}
			} else {
				err = prove(ctx)
			}
			if wantArgsPID != 0 {
				t.Fatal("missing runner argument probe")
			}
			wantProcessProbes := tc.wantUnboundProbes
			if tc.processFailure {
				wantProcessProbes = 1
			}
			if tc.runtimeDrift {
				wantProcessProbes = 6
			}
			if tc.activeProcessProbes != 0 {
				wantProcessProbes = tc.activeProcessProbes
			}
			wantRememberedReads := 0
			if tc.wantReads == 2 || tc.awaitingSnapshot {
				wantRememberedReads = 1
			}
			if tc.success {
				wantProcessProbes = 8
			}
			if resolutions != 1 || (discoveries == 1) != (tc.pinned || tc.unobserved) ||
				probes != tc.wantProbes || store.reads != tc.wantReads || store.rememberedReads != wantRememberedReads ||
				processProbes != wantProcessProbes {
				t.Fatalf("caller resolutions=%d discoveries=%d probes=%d process probes=%d storage reads=%d/%d",
					resolutions, discoveries, probes, processProbes, store.reads, store.rememberedReads)
			}
			if tc.success {
				if err != nil || applied == nil {
					t.Fatalf("Digest proof = %+v, %v", applied, err)
				}
				probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: server, Panes: []core.PaneObservation{
					{ID: ref.PaneID, PID: 44, Incarnation: new(hookStart), Marker: marker},
				}}
				want, err := prepareCodexHook(ctx, store, nil, callerClaim{pane: ref}, probe,
					runtime.Observer{Process: runner, ReportCallerProbeFailure: true}, os.Getpid(), codex.LifecycleHook{Session: "session"})
				if err != nil || want == nil {
					t.Fatalf("ordinary preparation = %+v, %v", want, err)
				}
				after := hookNowMs()
				if applied.observedAt < before || applied.observedAt > after ||
					want.observedAt < applied.observedAt || want.observedAt > after {
					t.Fatalf("capture times = %d and %d outside ordered interval [%d, %d]",
						applied.observedAt, want.observedAt, before, after)
				}
				// Each preparation takes its own timestamp.
				want.observedAt = applied.observedAt
				if !reflect.DeepEqual(applied, want) {
					t.Fatalf("Digest evidence = %+v, ordinary preparation = %+v", applied, want)
				}
			}
			if tc.missingOwner && !tc.supplied && !tc.paneDrift && !tc.expireOnProcess ||
				tc.conflict == "identity" && !tc.expireOnProcess || tc.conflict == "binding" {
				var coordinates *hookCoordinates
				if scope != nil {
					coordinates = &hookCoordinates{IdentityID: scope.IdentityID, BindingID: scope.BindingID,
						Owner: core.ProcessIncarnation{PID: scope.OwnerPID, StartIdentity: scope.OwnerStart}}
				}
				probe := core.EndpointProbe{Server: server}
				ordinary, err := prepareCodexHook(ctx, store, coordinates, callerClaim{pane: ref}, probe,
					codexHookProofFunc(func(core.Binding, runtime.Incarnation, int) (runtime.Incarnation, error) {
						t.Fatal("ordinary preparation probed a refused binding")
						return runtime.Incarnation{}, nil
					}), os.Getpid(), codex.LifecycleHook{Session: "session"})
				if err != nil || ordinary != nil {
					t.Fatalf("ordinary refused preparation = %+v, %v", ordinary, err)
				}
			}
			var stderr bytes.Buffer
			if err != nil {
				reportDigestWorkerFailure(&stderr, err)
			}
			if tc.placementErr != nil {
				if !errors.Is(err, tc.placementErr) || stderr.Len() != 0 {
					t.Fatalf("placement error = %v / %q, want raw %v", err, stderr.String(), tc.placementErr)
				}
			} else if stderr.String() != string(tc.refusal) || (err != nil) != (tc.refusal != "") {
				t.Fatalf("caller refusal = %v / %q, want %q", err, stderr.String(), tc.refusal)
			}
		})
	}
}

type codexTerminalCaptureFixture struct {
	*claudeRememberedFixture
	hookCaptureFixture

	steps          *[]string
	publishErr     error
	outcome        core.HookCaptureOutcome
	driftOnPublish bool
}

func (f *codexTerminalCaptureFixture) PrepareHookCapture(ctx context.Context, input ports.HookCapturePreparation) (*core.HookCaptureEvent, error) {
	*f.steps = append(*f.steps, "prepare")
	return f.hookCaptureFixture.PrepareHookCapture(ctx, input)
}

func (f *codexTerminalCaptureFixture) CommitCapture(_ context.Context, event core.HookCaptureEvent) (core.HookCaptureReceipt, error) {
	*f.steps = append(*f.steps, "publish")
	f.commit = &event
	if f.driftOnPublish {
		f.remembered.Selected = nil
	}
	return core.HookCaptureReceipt{EventID: event.ID, Outcome: f.outcome}, f.publishErr
}

func codexTerminalTestEvidence(mode core.ResumeRuntimeMode) (codexHookEvidence, codex.ActivityHook) {
	event := codex.ActivityHook{Kind: codex.HookTurnEnded, Session: "exact-thread", Turn: "exact-turn", Model: "model",
		Final: &core.HookFinalText{Text: "terminal answer", OriginalBytes: 15}}
	owner := core.ProcessIncarnation{PID: 42, StartIdentity: hookStart}
	main := core.ProcessIncarnation{PID: 43, StartIdentity: hookStart}
	binding := core.Binding{ID: "00000000-0000-4000-8000-000000000003", IdentityID: "00000000-0000-4000-8000-000000000004",
		Session: core.BindingSessionState{RuntimeState: "running", LaunchOwner: &owner, Runtime: &main, ProviderSessionID: &event.Session}}
	return codexHookEvidence{expected: binding, owner: owner, main: main, mode: mode, observedAt: 74}, event
}

func TestCodexBeforeDigestRoutesByAttributedHost(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		host                  runtime.CodexDigestHostEvidence
		readChannel, readPane bool
	}{
		{name: "independent ignores inherited channel locator",
			host: runtime.CodexDigestHostEvidence{Kind: runtime.CodexDigestHostIndependent, PID: 42}, readPane: true},
		{name: "shared never falls back to the pane",
			host: runtime.CodexDigestHostEvidence{Kind: runtime.CodexDigestHostShared, PID: 42}, readChannel: true},
		{name: "unsupported skips both paths"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var readChannel, readPane bool
			app := application{caller: callerSelector{lookup: func(name string) (string, bool) {
				switch name {
				case "TMT_CODEX_CHANNEL_BINDING", "TMT_CODEX_CHANNEL_GENERATION":
					readChannel = true
					return "stale locator", true
				case "TMT_PTY_PANE", "TMT_PTY_SOCKET":
					readPane = true
				}
				return "", false
			}}}
			err := app.withCodexBeforeDigestHost(t.Context(), home.Root{Dir: t.TempDir()}, "session", nil, tc.host,
				func(ports.Store, codexHookEvidence) error {
					t.Fatal("unproved caller reached capture")
					return nil
				})
			if err != nil || readChannel != tc.readChannel || readPane != tc.readPane {
				t.Fatalf("capture route read channel=%t, pane=%t, error=%v", readChannel, readPane, err)
			}
		})
	}
}

func TestCodexBeforeDigestCapturePrecedesFreshScopedProof(t *testing.T) {
	failure := errors.New("private capture failure")
	for _, tc := range []struct {
		name, stages, want                          string
		mode                                        core.ResumeRuntimeMode
		proofErr, prepareErr, publishErr            error
		prepared, declined, drift, conflictingScope bool
	}{
		{name: "unavailable embedded proof falls through", mode: core.ResumeRuntimeEmbedded, proofErr: failure, stages: "unscoped,scoped,claim"},
		{name: "no shared preparation falls through", mode: core.ResumeRuntimeShared, stages: "unscoped,prepare,scoped,claim"},
		{name: "embedded preparation error falls through", mode: core.ResumeRuntimeEmbedded, prepareErr: failure,
			stages: "unscoped,prepare,scoped,claim"},
		{name: "embedded publication succeeds", mode: core.ResumeRuntimeEmbedded, prepared: true, stages: "unscoped,prepare,publish,scoped,claim"},
		{name: "declined shared publication falls through", mode: core.ResumeRuntimeShared, prepared: true, declined: true,
			stages: "unscoped,prepare,publish,scoped,claim"},
		{name: "shared publication failure blocks fresh proof", mode: core.ResumeRuntimeShared, prepared: true, publishErr: failure,
			stages: "unscoped,prepare,publish", want: "capture_failed"},
		{name: "embedded remembered drift after publication prevents claim", mode: core.ResumeRuntimeEmbedded, prepared: true, drift: true,
			stages: "unscoped,prepare,publish,scoped", want: "launch:remembered"},
		{name: "conflicting supplied scope only affects fresh shared proof", mode: core.ResumeRuntimeShared, prepared: true, conflictingScope: true,
			stages: "unscoped,prepare,publish,scoped", want: "launch:binding"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			evidence, event := codexTerminalTestEvidence(tc.mode)
			binding := evidence.expected
			snapshot := &core.ResumeSnapshot{Identity: core.Identity{ID: binding.IdentityID}, PriorBinding: &binding,
				Selected: &core.ResumeSession{Driver: core.DriverCodex, Mode: tc.mode, ProviderSession: event.Session}}
			var steps []string
			store := &codexTerminalCaptureFixture{
				claudeRememberedFixture: &claudeRememberedFixture{t: t, callerBindingRepo: callerBindingRepo{row: binding}, remembered: snapshot},
				hookCaptureFixture:      hookCaptureFixture{prepareErr: tc.prepareErr}, steps: &steps,
				outcome: core.HookCaptureCommitted, driftOnPublish: tc.drift, publishErr: tc.publishErr,
			}
			if tc.prepared {
				store.event = &core.HookCaptureEvent{ID: "private-capture"}
			}
			if tc.declined {
				store.outcome = core.HookCaptureNotApplicable
			}
			dir := filepath.Join(t.TempDir(), "state")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			root := home.Root{Dir: dir, Database: filepath.Join(dir, flavor.DatabaseName)}
			err := (application{}).captureCodexBeforeDigest(t.Context(), root, event, func(apply func(ports.Store, codexHookEvidence) error) error {
				steps = append(steps, "unscoped")
				if tc.proofErr != nil {
					return tc.proofErr
				}
				return apply(store, evidence)
			})
			if err == nil {
				steps = append(steps, "scoped")
				scope := core.HookCaptureLaunch{IdentityID: binding.IdentityID, BindingID: binding.ID,
					OwnerPID: evidence.owner.PID, OwnerStart: evidence.owner.StartIdentity}
				if tc.conflictingScope {
					scope.BindingID = "00000000-0000-4000-8000-000000000005"
				}
				err = applyCodexDigestEvidence(t.Context(), store, evidence, event.Session, &scope,
					func(core.HookCaptureLaunch, codexHookEvidence) error { steps = append(steps, "claim"); return nil })
			}
			if strings.Join(steps, ",") != tc.stages ||
				(tc.want == "" && err != nil || tc.want != "" && !errors.Is(err, hookDigestRefusal(tc.want))) {
				t.Fatalf("capture phases = %v, %v, want %s / %s", steps, err, tc.stages, tc.want)
			}
		})
	}
}

func TestOrdinaryCodexStopAndInterruptKeepCaptureResults(t *testing.T) {
	failure := errors.New("private capture preparation error")
	for _, tc := range []struct {
		name                              string
		interrupt, activityOnly, prepared bool
		prepareErr                        error
	}{
		{name: "stop", prepared: true},
		{name: "interrupt", interrupt: true, prepared: true},
		{name: "activity-only stop", activityOnly: true, prepared: true},
		{name: "unprepared interrupt", interrupt: true},
		{name: "stop preparation error", prepareErr: failure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			evidence, event := codexTerminalTestEvidence(core.ResumeRuntimeEmbedded)
			event.Interrupted = tc.interrupt
			var steps []string
			store := &codexTerminalCaptureFixture{steps: &steps, hookCaptureFixture: hookCaptureFixture{prepareErr: tc.prepareErr},
				outcome: core.HookCaptureCommitted}
			if tc.prepared {
				store.event = &core.HookCaptureEvent{ID: "private-capture"}
			}
			dir := filepath.Join(t.TempDir(), "state")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			root := home.Root{Dir: dir, Database: filepath.Join(dir, flavor.DatabaseName)}
			got, err := (application{}).commitCodexActivity(t.Context(), root, store, evidence, event, tc.activityOnly)
			final := event.Final
			if tc.interrupt {
				final = nil
			}
			want := ports.HookCapturePreparation{Expected: evidence.expected, Owner: evidence.owner, Runtime: evidence.main,
				Driver: core.DriverCodex, ProviderSession: event.Session, Turn: &event.Turn, Model: &event.Model,
				Interrupted: tc.interrupt, ObservedAtMs: evidence.observedAt, Final: final}
			if !errors.Is(err, tc.prepareErr) || got != tc.prepared || (store.commit != nil) != tc.prepared ||
				!reflect.DeepEqual(store.input, want) {
				t.Fatalf("capture = %t, %v, input = %+v, commit = %+v; want %t, %v, %+v",
					got, err, store.input, store.commit, tc.prepared, tc.prepareErr, want)
			}
		})
	}
}

func TestSharedCodexDigestRefusalOrdering(t *testing.T) {
	const bindingID = "40000000-0000-4000-8000-000000000001"
	const generation = "40000000-0000-4000-8000-000000000002"
	const serverID = "40000000-0000-4000-8000-000000000003"
	const session = "40000000-0000-4000-8000-000000000004"
	failure := errors.New("private shared hook failure")
	busy := &storage.BusyError{}
	for _, tc := range []struct {
		name                                         string
		readErr, probeErr, processErr, want          error
		ordinary, expired, badLease, missingIdentity bool
		expireProbe, badMarker, movedPane            bool
		endpoint                                     *core.EndpointProbeState
		reads, probes, processes                     int
		ownerState, foregroundState                  string
		serverState, serverStart, finalServerState   string
		rewriteLeaseAt, processErrAt, expireAt       int
		hostRoute                                    string
		missingLocator, staleLocator                 bool
		hostProbes                                   int
	}{
		{name: "routing observation error stops before caller proof", hostRoute: "error", hostProbes: 1,
			want: hookDigestRefusal("launch:host")},
		{name: "observed shared host reaches its exact lease", hostRoute: "shared", hostProbes: 2, readErr: busy,
			want: hookDigestRefusal("launch:caller:storage_busy"), reads: 1},
		{name: "observed shared host without locator diagnoses a missing context", hostRoute: "shared", hostProbes: 2,
			missingLocator: true, reads: 1, want: hookDigestRefusal("launch:caller")},
		{name: "observed shared host with stale generation diagnoses a missing context", hostRoute: "shared", hostProbes: 2,
			staleLocator: true, reads: 1, want: hookDigestRefusal("launch:caller")},
		{name: "observed shared PID different from ready lease stays quiet", hostRoute: "shared-reused", hostProbes: 2},
		{name: "observed independent host probes caller before ambient locator refusal", hostRoute: "independent", hostProbes: 2, probeErr: failure,
			probes: 1, want: hookDigestRefusal("launch:caller_probe")},
		{name: "unsupported host probes caller before ambient locator refusal", hostRoute: "unsupported", hostProbes: 1, probeErr: failure,
			probes: 1, want: hookDigestRefusal("launch:caller_probe")},
		{name: "busy snapshot", readErr: busy, want: hookDigestRefusal("launch:caller:storage_busy"), reads: 1},
		{name: "generic snapshot error", readErr: failure, want: hookDigestRefusal("launch:caller:storage"), reads: 1},
		{name: "deadline wins over busy snapshot", readErr: busy, expired: true, want: hookDigestRefusal("launch:deadline"), reads: 1},
		{name: "ordinary snapshot error stays raw", ordinary: true, readErr: busy, want: busy, reads: 1},
		{name: "malformed lease error stays raw", badLease: true, want: channel.ErrEnrollment},
		{name: "missing identity stays quiet", missingIdentity: true, reads: 1},
		{name: "host error reports pane refusal", probeErr: failure, want: hookDigestRefusal("launch:caller:pane"), reads: 1, probes: 1},
		{name: "dead pane reports pane refusal", endpoint: new(core.EndpointProbeDead),
			want: hookDigestRefusal("launch:caller:pane"), reads: 1, probes: 1},
		{name: "unknown pane reports pane refusal", endpoint: new(core.EndpointProbeUnknown),
			want: hookDigestRefusal("launch:caller:pane"), reads: 1, probes: 1},
		{name: "deadline wins over host error", expireProbe: true, probeErr: failure,
			want: hookDigestRefusal("launch:deadline"), reads: 1, probes: 1},
		{name: "deadline wins over dead pane", expireProbe: true, endpoint: new(core.EndpointProbeDead),
			want: hookDigestRefusal("launch:deadline"), reads: 1, probes: 1},
		{name: "ordinary host error stays raw", ordinary: true, probeErr: failure, want: failure, reads: 1, probes: 1},
		{name: "ordinary dead pane stays quiet", ordinary: true, endpoint: new(core.EndpointProbeDead), reads: 1, probes: 1},
		{name: "live marker mismatch stays quiet", badMarker: true, reads: 1, probes: 1},
		{name: "live pane incarnation mismatch stays quiet", movedPane: true, reads: 1, probes: 1},
		{name: "app-server ancestry error stays raw", processErr: failure, processErrAt: 1, want: failure, reads: 1, probes: 1, processes: 1},
		{name: "first app-server observation error", processErr: failure, processErrAt: 2,
			want: hookDigestRefusal("launch:caller:process"), reads: 1, probes: 1, processes: 2},
		{name: "deadline wins over first app-server observation error", processErr: failure, processErrAt: 2, expireAt: 2,
			want: hookDigestRefusal("launch:deadline"), reads: 1, probes: 1, processes: 2},
		{name: "first app-server observation is stopped", serverState: "T",
			want: hookDigestRefusal("launch:caller:process"), reads: 1, probes: 1, processes: 2},
		{name: "first app-server observation is zombie", serverState: "Z",
			want: hookDigestRefusal("launch:caller:process"), reads: 1, probes: 1, processes: 2},
		{name: "first app-server observation is unknown", serverState: "?",
			want: hookDigestRefusal("launch:caller:process"), reads: 1, probes: 1, processes: 2},
		{name: "ordinary non-live app-server stays quiet", ordinary: true, serverState: "Z", reads: 1, probes: 1, processes: 2},
		{name: "ordinary first app-server observation error stays raw", ordinary: true, processErr: failure, processErrAt: 2,
			want: failure, reads: 1, probes: 1, processes: 2},
		{name: "live app-server with reused PID stays quiet", serverStart: "Sun Jan 2 00:00:00 2000",
			reads: 1, probes: 1, processes: 2},
		{name: "app-server argv error stays raw", processErr: failure, processErrAt: 4, want: failure,
			reads: 1, probes: 1, processes: 4},
		{name: "final app-server observation error stays raw", processErr: failure, processErrAt: 5, want: failure,
			reads: 1, probes: 1, processes: 5},
		{name: "final app-server observation stays quiet when non-live", finalServerState: "Z",
			reads: 1, probes: 1, processes: 5},
		{name: "owner refusal stops before foreground and lease reread", ownerState: "T", rewriteLeaseAt: 6,
			want: hookDigestRefusal("launch:process"), reads: 1, probes: 1, processes: 6},
		{name: "foreground refusal stops before lease reread", foregroundState: "Z", rewriteLeaseAt: 7,
			want: hookDigestRefusal("launch:process"), reads: 1, probes: 1, processes: 7},
		{name: "foreground observation error is a process refusal", processErr: failure, processErrAt: 7,
			want: hookDigestRefusal("launch:process"), reads: 1, probes: 1, processes: 7},
		{name: "failed foreground at deadline still names activity process", processErr: failure, processErrAt: 7, expireAt: 7,
			want: hookDigestRefusal("launch:process"), reads: 1, probes: 1, processes: 7},
		{name: "ordinary owner refusal stays quiet", ordinary: true, ownerState: "T", rewriteLeaseAt: 6,
			reads: 1, probes: 1, processes: 6},
		{name: "ordinary foreground refusal stays quiet", ordinary: true, foregroundState: "Z", rewriteLeaseAt: 7,
			reads: 1, probes: 1, processes: 7},
		{name: "lease reread error stays raw after live owner and foreground", rewriteLeaseAt: 7,
			want: channel.ErrEnrollment, reads: 1, probes: 1, processes: 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := home.Root{Dir: t.TempDir()}
			identities, identity, _ := requestIdentitiesFixture()
			socket := filepath.Join(root.Dir, "fixture.sock")
			owner := core.ProcessIncarnation{PID: 46, StartIdentity: hookStart}
			main := core.ProcessIncarnation{PID: 45, StartIdentity: hookStart}
			server := core.ServerEvidence{Host: "tmux", ID: serverID, Socket: socket, PID: 42, StartTime: hookStart}
			binding := core.Binding{ID: bindingID, IdentityID: identity.ID, Server: server, PaneID: "%9",
				PanePID: 44, PaneIncarnation: new(hookStart),
				Session: core.BindingSessionState{RuntimeState: "running", LaunchOwner: &owner,
					Runtime: &main, ProviderSessionID: new(session)}}
			record := fmt.Sprintf(`{
				"version":1,"bindingId":%q,"generation":%q,
				"attribution":{"identityId":%q,"host":"tmux","serverId":%q,"socketPath":%q,
					"server":{"pid":42,"start":%q},"paneId":"%%9","panePid":44},
				"launchOwner":{"pid":46,"start":%q},
				"foreground":{"state":"known","process":{"pid":45,"start":%q}},
				"ready":{"server":{"pid":47,"start":%q},"port":8123,"thread":%q}
			}`, bindingID, generation, identity.ID, serverID, socket, hookStart, hookStart, hookStart, hookStart, session)
			if tc.badLease {
				record = "{}"
			}
			leaseDir := filepath.Join(channel.ClaudeDirectory(root), "codex")
			if err := os.MkdirAll(leaseDir, 0700); err != nil {
				t.Fatal(err)
			}
			leaseFile := filepath.Join(leaseDir, bindingID+".json")
			if err := os.WriteFile(leaseFile, []byte(record), 0600); err != nil {
				t.Fatal(err)
			}
			ctx := &agyDigestProbeDeadline{Context: t.Context(), deadline: time.Now().Add(time.Minute)}
			store := &claudeRememberedFixture{t: t, callerBindingRepo: callerBindingRepo{row: binding}}
			boundReads := 0
			if tc.missingLocator || tc.staleLocator {
				store.boundSession = session
				boundReads = 1
			}
			if !tc.missingIdentity {
				store.callerTestTx.identityTxFake = identityTxFake{records: identities.records}
			}
			if tc.readErr != nil {
				store.readFailure = func() error {
					if tc.expired {
						ctx.deadline = time.Now().Add(-time.Second)
					}
					return tc.readErr
				}
			}
			lookup := func(key string) (string, bool) {
				switch key {
				case "TMT_CODEX_CHANNEL_BINDING", "TMT_CODEX_CHANNEL_GENERATION":
					if tc.hostRoute == "independent" || tc.hostRoute == "unsupported" || tc.hostRoute == "error" {
						t.Fatalf("host route %s consulted the shared locator", tc.hostRoute)
					}
					if tc.missingLocator {
						return "", false
					}
					if key == "TMT_CODEX_CHANNEL_BINDING" {
						return bindingID, true
					}
					if tc.staleLocator {
						return "40000000-0000-4000-8000-000000000099", true
					}
					return generation, true
				case "TMUX":
					if tc.hostRoute == "independent" || tc.hostRoute == "unsupported" {
						return socket + ",42,0", true
					}
					t.Fatal("shared or failed host proof reached embedded routing")
					return "", false
				case "TMUX_PANE":
					return binding.PaneID, true
				default:
					t.Fatalf("unexpected caller lookup %q", key)
					return "", false
				}
			}
			probes, processes, hostProbes := 0, 0, 0
			app := application{store: store, caller: callerSelector{lookup: lookup,
				probe: func(_ context.Context, pane ports.PaneRef) (core.EndpointProbe, error) {
					probes++
					if pane.Server != socket || pane.PaneID != binding.PaneID || probes > tc.probes {
						t.Fatalf("unexpected host probe %+v", pane)
					}
					if tc.expireProbe {
						ctx.deadline = time.Now().Add(-time.Second)
					}
					if tc.endpoint != nil {
						return core.EndpointProbe{State: *tc.endpoint}, tc.probeErr
					}
					marker := binding.Marker(*identity)
					if tc.badMarker {
						marker.BindingID = "40000000-0000-4000-8000-000000000099"
					}
					start := hookStart
					if tc.movedPane {
						start = "ps-v1:Sun Jan 2 00:00:00 2000"
					}
					return core.EndpointProbe{State: core.EndpointProbeLive, Server: server, Panes: []core.PaneObservation{
						{ID: binding.PaneID, PID: binding.PanePID, Incarnation: &start, Marker: &marker},
					}}, tc.probeErr
				},
			}}
			observe := func(pid string) []string { return []string{"-p", pid, "-o", "lstart=", "-o", "stat="} }
			steps := []struct {
				args   []string
				stdout string
				state  string
				start  string
			}{
				{args: []string{"-A", "-o", "pid=,ppid=,comm="},
					stdout: fmt.Sprintf("%d 47 tmt-go\n47 1 /fixture/codex\n1 0 init\n", os.Getpid())},
				{args: observe("47"), state: tc.serverState, start: tc.serverStart},
				{args: []string{"-p", "47", "-o", "comm="}, stdout: "/fixture/codex\n"},
				{args: []string{"-p", "47", "-o", "args="}, stdout: "/fixture/codex app-server\n"},
				{args: observe("47"), state: tc.finalServerState},
				{args: observe("46"), state: tc.ownerState},
				{args: observe("45"), state: tc.foregroundState},
			}
			runner := digestWorkerRun(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				if hostProbes < tc.hostProbes {
					hostProbes++
					if store.reads != 0 || probes != 0 {
						t.Fatal("caller proof began before host attribution completed")
					}
					pid := "47"
					if tc.hostRoute == "shared-reused" {
						pid = "48"
					}
					if hostProbes == 1 {
						if !slices.Equal(spec.Args, []string{"-A", "-o", "pid=,ppid=,comm="}) {
							t.Fatalf("unexpected host attribution probe %v", spec.Args)
						}
						if tc.hostRoute == "error" {
							return ports.Bounded{}, failure
						}
						if tc.hostRoute == "unsupported" {
							return ports.Bounded{Stdout: fmt.Appendf(nil, "%d 1 tmt-go\n", os.Getpid())}, nil
						}
						return ports.Bounded{Stdout: fmt.Appendf(nil, "%d %s tmt-go\n%s 1 /fixture/codex\n", os.Getpid(), pid, pid)}, nil
					}
					if !slices.Equal(spec.Args, []string{"-o", "args=", "-p", pid}) {
						t.Fatalf("unexpected host attribution argv probe %v", spec.Args)
					}
					if tc.hostRoute == "independent" {
						return ports.Bounded{Stdout: []byte("/fixture/codex exec\n")}, nil
					}
					return ports.Bounded{Stdout: []byte("/fixture/codex app-server\n")}, nil
				}
				processes++
				if processes > tc.processes || !slices.Equal(spec.Args, steps[processes-1].args) {
					t.Fatalf("unexpected process probe %d: %v", processes, spec.Args)
				}
				if processes == tc.rewriteLeaseAt {
					if err := os.WriteFile(leaseFile, []byte("{}"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				if processes == tc.expireAt {
					ctx.deadline = time.Now().Add(-time.Second)
				}
				if processes == tc.processErrAt {
					return ports.Bounded{}, tc.processErr
				}
				step := steps[processes-1]
				if step.stdout == "" {
					state, start := step.state, step.start
					if state == "" {
						state = "S"
					}
					if start == "" {
						start = strings.TrimPrefix(hookStart, "ps-v1:")
					}
					step.stdout = start + " " + state + "\n"
				}
				return ports.Bounded{Stdout: []byte(step.stdout)}, nil
			})
			apply := func(core.HookCaptureLaunch, codexHookEvidence) error {
				t.Fatal("refused proof reached apply")
				return nil
			}
			var err error
			if tc.ordinary {
				scope, _ := channel.ReadCodexHookScope(lookup)
				err = app.withSharedCodexHook(ctx, root, scope, session, true, false, runner,
					func(ports.Store, codexHookEvidence) error {
						return apply(core.HookCaptureLaunch{}, codexHookEvidence{})
					})
			} else if tc.hostRoute != "" {
				err = app.withCodexDigestLaunch(ctx, root, session, nil, runner, apply)
			} else {
				host := runtime.CodexDigestHostEvidence{Kind: runtime.CodexDigestHostShared, PID: 47}
				err = app.withCodexDigestHostLaunch(ctx, root, session, nil, runner, host, apply)
			}
			if !errors.Is(err, tc.want) || store.reads != tc.reads || store.rememberedReads != 0 ||
				store.boundReads != boundReads ||
				probes != tc.probes || processes != tc.processes || hostProbes != tc.hostProbes {
				t.Fatalf("proof = %v after %d attribution probes, %d reads, %d pane and %d process probes, want %v after %d, %d, %d and %d",
					err, hostProbes, store.reads, probes, processes, tc.want, tc.hostProbes, tc.reads, tc.probes, tc.processes)
			}
		})
	}
}

func TestSharedCodexDigestMissingLeaseOnlyDiagnoses(t *testing.T) {
	const session = "40000000-0000-4000-8000-000000000004"
	const hostPID = 47
	failure := errors.New("private diagnostic failure")
	busy := &storage.BusyError{}
	for _, tc := range []struct {
		name, callerState, want, steps                           string
		readErr, paneErr, callerErr                              error
		noMatch, noBinding, external, noOwner, supplied, recheck bool
		expireRead, expirePane, expireCaller, wrongServer        bool
	}{
		{name: "absent or ambiguous snapshot", noMatch: true, want: "launch:caller", steps: "read"},
		{name: "busy snapshot", readErr: busy, want: "launch:caller:storage_busy", steps: "read"},
		{name: "failed snapshot", readErr: failure, want: "launch:caller:storage", steps: "read"},
		{name: "deadline wins over busy snapshot", readErr: busy, expireRead: true, want: "launch:deadline", steps: "read"},
		{name: "snapshot without binding", noBinding: true, want: "launch:caller:storage", steps: "read"},
		{name: "external snapshot stays quiet", external: true, steps: "read"},
		{name: "stored pane unavailable", paneErr: failure, want: "launch:caller:pane", steps: "read pane"},
		{name: "different observed server", wrongServer: true, want: "launch:caller:pane", steps: "read pane"},
		{name: "deadline wins over pane error", paneErr: failure, expirePane: true, want: "launch:deadline", steps: "read pane"},
		{name: "only attributed caller is probed", callerErr: failure, want: "launch:caller:process", steps: "read pane process"},
		{name: "non-live caller precedes missing owner", callerState: "Z", noOwner: true,
			want: "launch:caller:process", steps: "read pane process"},
		{name: "deadline wins over failed caller", callerErr: failure, expireCaller: true,
			want: "launch:deadline", steps: "read pane process"},
		{name: "live caller but missing discovered owner", noOwner: true, want: "launch:binding", steps: "read pane process"},
		{name: "supplied scope still lacks channel activity proof", supplied: true, noOwner: true,
			want: "launch:process", steps: "read pane process"},
		{name: "exact live caller without lease settles claimed recheck unsent", recheck: true,
			want: "launch:process", steps: "read pane process"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := &agyDigestProbeDeadline{Context: t.Context(), deadline: time.Now().Add(time.Minute)}
			root := home.Root{Dir: t.TempDir()}
			_, identity, _ := requestIdentitiesFixture()
			owner := core.ProcessIncarnation{PID: 46, StartIdentity: hookStart}
			server := core.ServerEvidence{Host: "tmux", ID: "40000000-0000-4000-8000-000000000003",
				Socket: filepath.Join(root.Dir, "fixture.sock"), PID: 42, StartTime: hookStart}
			binding := core.Binding{ID: "40000000-0000-4000-8000-000000000001",
				IdentityID: identity.ID, Server: server, PaneID: "%9",
				Session: core.BindingSessionState{LaunchOwner: &owner}}
			if tc.external {
				binding.Server.Host = "pty"
			}
			if tc.noOwner {
				binding.Session.LaunchOwner = nil
			}
			snapshot := &core.ResumeSnapshot{Identity: *identity, PriorBinding: &binding}
			if tc.noMatch {
				snapshot = nil
			} else if tc.noBinding {
				snapshot.PriorBinding = nil
			}
			store := &claudeRememberedFixture{t: t, boundSession: session, boundSnapshot: snapshot}
			if tc.readErr != nil {
				store.readFailure = func() error {
					if tc.expireRead {
						ctx.deadline = time.Now().Add(-time.Second)
					}
					return tc.readErr
				}
			}
			var steps []string
			app := application{store: store, caller: callerSelector{
				lookup: func(key string) (string, bool) {
					if key != "TMT_CODEX_CHANNEL_BINDING" && key != "TMT_CODEX_CHANNEL_GENERATION" {
						t.Fatalf("lease miss used embedded lookup %q", key)
					}
					return "", false
				},
				probe: func(_ context.Context, pane ports.PaneRef) (core.EndpointProbe, error) {
					steps = append(steps, "pane")
					if store.reads != 1 || store.boundReads != 1 || store.inRead ||
						pane != (ports.PaneRef{Server: server.Socket, PaneID: binding.PaneID}) {
						t.Fatalf("unexpected stored pane probe %+v after %d/%d reads", pane, store.reads, store.boundReads)
					}
					if tc.expirePane {
						ctx.deadline = time.Now().Add(-time.Second)
					}
					observed := server
					if tc.wrongServer {
						observed.PID++
					}
					return core.EndpointProbe{State: core.EndpointProbeLive, Server: observed}, tc.paneErr
				},
			}}
			runner := digestWorkerRun(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				if strings.Join(steps, " ") != "pane" || !slices.Equal(spec.Args, []string{"-p", "47", "-o", "lstart=", "-o", "stat="}) {
					t.Fatalf("unexpected process probe %v after %v", spec.Args, steps)
				}
				steps = append(steps, "process")
				if tc.expireCaller {
					ctx.deadline = time.Now().Add(-time.Second)
				}
				state := tc.callerState
				if state == "" {
					state = "S"
				}
				return ports.Bounded{Stdout: []byte(strings.TrimPrefix(hookStart, "ps-v1:") + " " + state + "\n")}, tc.callerErr
			})
			var scope *core.HookCaptureLaunch
			if tc.supplied {
				scope = &core.HookCaptureLaunch{IdentityID: identity.ID, BindingID: binding.ID, OwnerPID: owner.PID, OwnerStart: owner.StartIdentity}
			}
			host := runtime.CodexDigestHostEvidence{Kind: runtime.CodexDigestHostShared, PID: hostPID}
			prove := func(ctx context.Context) error {
				return app.withCodexDigestHostLaunch(ctx, root, session, scope, runner, host,
					func(core.HookCaptureLaunch, codexHookEvidence) error {
						t.Fatal("lease-miss diagnostic reached apply")
						return nil
					})
			}
			var err error
			if tc.recheck {
				batch := core.DigestChecklist{ID: "batch", IdentityID: identity.ID, AttemptToken: "attempt", State: core.DigestStateClaimed}
				claims := &claudeDigestFixture{}
				_, publishErr := publishStopDigest(ctx, claims, digest.ClaimedChecklist{Batch: batch, Text: "held"},
					func(ctx context.Context) bool { err = prove(ctx); return err == nil }, nil,
					func(context.Context, []byte) (int, error) {
						t.Fatal("lease-miss diagnostic published a handoff")
						return 0, nil
					}, func() uint64 { return 10 })
				want := core.DigestSettlement{IdentityID: identity.ID, ChecklistID: batch.ID, AttemptToken: batch.AttemptToken,
					Outcome: core.DigestStateDefinitelyUnsent, NowMs: 10}
				if publishErr != nil || !slices.Equal(claims.settled, []core.DigestSettlement{want}) {
					t.Fatalf("diagnostic settlement = %+v, %v", claims.settled, publishErr)
				}
			} else {
				err = prove(ctx)
			}
			wantReads := 1
			if tc.readErr != nil {
				wantReads = 0
			}
			gotSteps := strings.Join(append([]string{"read"}, steps...), " ")
			if store.reads != 1 || store.boundReads != wantReads || store.rememberedReads != 0 || gotSteps != tc.steps ||
				(tc.want == "" && err != nil || tc.want != "" && !errors.Is(err, hookDigestRefusal(tc.want))) {
				t.Fatalf("diagnostic = %v, steps %q, reads %d/%d/%d, want %q and %q",
					err, gotSteps, store.reads, store.boundReads, store.rememberedReads, tc.want, tc.steps)
			}
		})
	}
}

// Native verified_digest_launch checks the verified binding and owner before
// comparing the exact provider session and runtime incarnation.
func TestCodexDigestNamesProvedBindingSessionAndRememberedRefusals(t *testing.T) {
	owner := core.ProcessIncarnation{PID: 42, StartIdentity: hookStart}
	main := core.ProcessIncarnation{PID: 43, StartIdentity: hookStart}
	const session = "exact-thread"
	launch := core.HookCaptureLaunch{
		IdentityID: "identity", BindingID: "binding", OwnerPID: owner.PID, OwnerStart: owner.StartIdentity, StartupInput: true,
	}
	verified := codexHookEvidence{
		expected: core.Binding{ID: launch.BindingID, IdentityID: launch.IdentityID, Session: core.BindingSessionState{
			RuntimeState: "running", LaunchOwner: &owner, ProviderSessionID: new(session), Runtime: &main,
		}},
		main: main, owner: owner,
	}
	for _, tc := range []struct {
		name                            string
		change                          func(*codexHookEvidence, *core.HookCaptureLaunch)
		changeSnapshot                  func(*core.ResumeSnapshot)
		mode                            core.ResumeRuntimeMode
		readErr                         error
		wantRead, wantApply, rechecking bool
		noSnapshot, expired             bool
		wantOwner, expireOwner          bool
		ownerState, ownerStart          string
		ownerErr                        error
		want                            hookDigestRefusal
	}{
		{name: "exact embedded", mode: core.ResumeRuntimeEmbedded, wantRead: true, wantApply: true},
		{name: "exact shared", mode: core.ResumeRuntimeShared, wantRead: true, wantOwner: true, wantApply: true},
		{name: "shared owner reuse settles claimed recheck unsent", mode: core.ResumeRuntimeShared,
			wantRead: true, wantOwner: true, rechecking: true, ownerStart: "Sun Jan 2 00:00:00 2000", want: "launch:owner"},
		{name: "shared owner stopped", mode: core.ResumeRuntimeShared, wantRead: true, wantOwner: true,
			ownerState: "T", want: "launch:owner_not_live"},
		{name: "shared owner zombie", mode: core.ResumeRuntimeShared, wantRead: true, wantOwner: true,
			ownerState: "Z", want: "launch:owner_not_live"},
		{name: "shared owner unknown", mode: core.ResumeRuntimeShared, wantRead: true, wantOwner: true,
			ownerState: "?", want: "launch:owner_probe"},
		{name: "shared owner probe error", mode: core.ResumeRuntimeShared, wantRead: true, wantOwner: true,
			ownerErr: errors.New("private process probe failure"), want: "launch:owner_probe"},
		{name: "shared owner probe error at deadline", mode: core.ResumeRuntimeShared, wantRead: true, wantOwner: true,
			ownerErr: errors.New("private process probe failure"), expireOwner: true, want: "launch:deadline"},
		{name: "exact shared owner after deadline", mode: core.ResumeRuntimeShared, wantRead: true, wantOwner: true,
			expireOwner: true, want: "launch:deadline"},
		{name: "shared binding refusal precedes final owner", mode: core.ResumeRuntimeShared,
			change: func(_ *codexHookEvidence, s *core.HookCaptureLaunch) { s.BindingID = "replaced" }, want: "launch:binding"},
		{name: "shared session refusal precedes final owner", mode: core.ResumeRuntimeShared,
			change: func(e *codexHookEvidence, _ *core.HookCaptureLaunch) {
				e.expected.Session.ProviderSessionID = new("replaced")
			}, want: "launch:session"},
		{name: "current thread missing", wantRead: true, want: "launch:remembered", changeSnapshot: func(s *core.ResumeSnapshot) {
			s.Selected = nil
		}},
		{name: "different driver", wantRead: true, want: "launch:remembered", changeSnapshot: func(s *core.ResumeSnapshot) {
			s.Selected.Driver = core.DriverClaude
		}},
		{name: "changed current shared thread settles claimed recheck unsent", mode: core.ResumeRuntimeShared,
			wantRead: true, rechecking: true, want: "launch:remembered", changeSnapshot: func(s *core.ResumeSnapshot) {
				s.Selected.ProviderSession = "other"
			}},
		{name: "missing current snapshot stays quiet", noSnapshot: true, wantRead: true},
		{name: "replaced binding stays quiet", wantRead: true, changeSnapshot: func(s *core.ResumeSnapshot) {
			s.PriorBinding.ID = "replacement"
		}},
		{name: "preference read busy", wantRead: true, readErr: &storage.BusyError{}, want: "launch:caller:storage_busy"},
		{name: "preference read error", wantRead: true, readErr: errors.New("private snapshot failure"), want: "launch:caller:storage"},
		{name: "preference read deadline", wantRead: true, readErr: &storage.BusyError{}, expired: true, want: "launch:deadline"},
		{name: "scope drift", change: func(_ *codexHookEvidence, s *core.HookCaptureLaunch) {
			s.BindingID = "old-binding"
		}, want: "launch:binding"},
		{name: "owner drift", change: func(e *codexHookEvidence, _ *core.HookCaptureLaunch) {
			e.expected.Session.LaunchOwner = &core.ProcessIncarnation{PID: owner.PID, StartIdentity: "old"}
		}, want: "launch:binding"},
		{name: "ended binding", change: func(e *codexHookEvidence, _ *core.HookCaptureLaunch) {
			e.expected.Session.RuntimeState = "ended"
		}, want: "launch:binding"},
		{name: "session drift", change: func(e *codexHookEvidence, _ *core.HookCaptureLaunch) {
			e.expected.Session.ProviderSessionID = new("old-thread")
		}, want: "launch:session"},
		{name: "runtime drift", change: func(e *codexHookEvidence, _ *core.HookCaptureLaunch) {
			e.expected.Session.Runtime = &core.ProcessIncarnation{PID: main.PID, StartIdentity: "old"}
		}, want: "launch:session"},
		{name: "both fences drift", change: func(e *codexHookEvidence, s *core.HookCaptureLaunch) {
			s.OwnerPID++
			e.expected.Session.Runtime = nil
		}, want: "launch:binding"},
		{name: "plain program stays unnamed", change: func(e *codexHookEvidence, _ *core.HookCaptureLaunch) {
			e.expected.Session.PlainProgram = new("codex")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			evidence, scope := verified, launch
			if tc.change != nil {
				tc.change(&evidence, &scope)
			}
			evidence.mode = tc.mode
			identity := core.Identity{ID: verified.expected.IdentityID}
			prior := verified.expected
			snapshot := &core.ResumeSnapshot{Identity: identity, PriorBinding: &prior,
				Selected: &core.ResumeSession{Driver: core.DriverCodex, Mode: tc.mode, ProviderSession: session}}
			if tc.changeSnapshot != nil {
				tc.changeSnapshot(snapshot)
			}
			if tc.noSnapshot {
				snapshot = nil
			}
			store := &claudeRememberedFixture{t: t, callerBindingRepo: callerBindingRepo{row: verified.expected},
				remembered: snapshot, rememberedErr: tc.readErr}
			ctx := &agyDigestProbeDeadline{Context: t.Context(), deadline: time.Now().Add(time.Second)}
			if tc.expired {
				ctx.deadline = time.Now().Add(-time.Second)
			}
			calls, ownerProbes := 0, 0
			accepted := errors.New("accepted evidence")
			runner := digestWorkerRun(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				ownerProbes++
				if store.reads != 1 || store.rememberedReads != 1 || store.inRead ||
					len(spec.Args) != 6 || spec.Args[1] != "42" {
					t.Fatalf("unexpected final owner probe %v after %d/%d reads", spec.Args, store.reads, store.rememberedReads)
				}
				if tc.expireOwner {
					ctx.deadline = time.Now().Add(-time.Second)
				}
				if tc.ownerErr != nil {
					return ports.Bounded{}, tc.ownerErr
				}
				state, start := tc.ownerState, tc.ownerStart
				if state == "" {
					state = "S"
				}
				if start == "" {
					start = strings.TrimPrefix(hookStart, "ps-v1:")
				}
				return ports.Bounded{Stdout: fmt.Appendf(nil, "%s %s\n", start, state)}, nil
			})
			apply := func(got core.HookCaptureLaunch, proof codexHookEvidence) error {
				calls++
				if got != scope || !reflect.DeepEqual(proof, evidence) ||
					tc.mode == core.ResumeRuntimeShared && ownerProbes != 1 {
					t.Fatalf("accepted launch = %+v, proof = %+v, owner probes = %d", got, proof, ownerProbes)
				}
				return accepted
			}
			prove := func(ctx context.Context) error {
				if tc.mode == core.ResumeRuntimeShared {
					return applySharedCodexDigestEvidence(ctx, store, evidence, session, &scope, runtime.Observer{Process: runner}, apply)
				}
				return applyCodexDigestEvidence(ctx, store, evidence, session, &scope, apply)
			}
			var err error
			if tc.rechecking {
				batch := core.DigestChecklist{ID: "batch", IdentityID: identity.ID, AttemptToken: "attempt", State: core.DigestStateClaimed}
				claims := &claudeDigestFixture{}
				_, publishErr := publishStopDigest(ctx, claims, digest.ClaimedChecklist{Batch: batch, Text: "held"},
					func(ctx context.Context) bool { err = prove(ctx); return err == nil }, nil,
					func(context.Context, []byte) (int, error) {
						t.Fatal("refused shared proof published a handoff")
						return 0, nil
					}, func() uint64 { return 10 })
				want := core.DigestSettlement{IdentityID: identity.ID, ChecklistID: batch.ID, AttemptToken: batch.AttemptToken,
					Outcome: core.DigestStateDefinitelyUnsent, NowMs: 10}
				if publishErr != nil || !slices.Equal(claims.settled, []core.DigestSettlement{want}) {
					t.Fatalf("parent settlement = %+v, error = %v", claims.settled, publishErr)
				}
			} else {
				err = prove(ctx)
			}
			wantReads := 0
			if tc.wantRead {
				wantReads = 1
			}
			if store.reads != wantReads || store.rememberedReads != wantReads {
				t.Fatalf("reads = %d/%d, want %d", store.reads, store.rememberedReads, wantReads)
			}
			if ownerProbes > 1 || (ownerProbes == 1) != tc.wantOwner {
				t.Fatalf("final owner probes = %d, want one: %t", ownerProbes, tc.wantOwner)
			}
			if tc.wantApply {
				if calls != 1 || err != accepted {
					t.Fatalf("valid evidence called %d times with outcome %v", calls, err)
				}
				return
			}
			var stderr bytes.Buffer
			if err != nil {
				reportDigestWorkerFailure(&stderr, err)
			}
			if calls != 0 || (err != nil) != (tc.want != "") || stderr.String() != string(tc.want) {
				t.Fatalf("refused evidence called %d times with error %v and stderr %q, want %q", calls, err, stderr.String(), tc.want)
			}
		})
	}
}

func (*claudeDigestWorkerFixture) MemberQuestion(context.Context, core.IdentityID) (ports.MemberInput, error) {
	return ports.MemberInput{}, nil
}
