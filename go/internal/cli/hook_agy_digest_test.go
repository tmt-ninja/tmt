//go:build darwin || linux

package cli

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/agy"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestAgyPreInvocationCallerReadFailure(t *testing.T) {
	app := application{caller: callerSelector{lookup: func(key string) (string, bool) {
		return "1", key == "TMT_HOOK_DEBUG"
	}}}
	body := []byte(`{"conversationId":"private-session","hookEventName":"PreInvocation","invocationNum":2}`)
	invalidOwner := &hookCoordinates{}
	for _, tc := range []struct {
		name    string
		readErr error
		launch  *hookCoordinates
		prompt  bool
		expired bool
		detail  hookDigestRefusal
	}{
		{name: "busy", readErr: &storage.BusyError{}, launch: invalidOwner, prompt: true, detail: "launch:caller:storage_busy"},
		{name: "storage", readErr: errors.New("private read failure"), launch: invalidOwner, prompt: true, detail: "launch:caller:storage"},
		{name: "deadline before busy", readErr: &storage.BusyError{}, launch: invalidOwner, prompt: true, expired: true, detail: "launch:deadline"},
		{name: "unscoped prompt", readErr: &storage.BusyError{}, prompt: true},
		{name: "scoped nonprompt", readErr: &storage.BusyError{}, launch: invalidOwner},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			if tc.expired {
				bounded, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
				defer cancel()
				ctx = bounded
			}
			got := app.agyCallerReadFailure(ctx, home.Root{}, body, tc.launch, tc.prompt, tc.readErr)
			if tc.detail == "" {
				if got != (hookReport{}) {
					t.Fatalf("report = %#v, want quiet hook report", got)
				}
				return
			}
			if detail := digestCallerStorageRefusal(ctx, tc.readErr); detail != tc.detail {
				t.Fatalf("refusal = %q, want %q", detail, tc.detail)
			}
			report, ok := got.(hookBudgetReport)
			if !ok || report.empty != "{}" || report.debug != tc.expired || !hookReportFailed(report) {
				t.Fatalf("failed callback report = %#v", got)
			}
			var warning strings.Builder
			if err := report.HumanDiagnostic(&warning); err != nil ||
				!strings.HasSuffix(warning.String(), flavor.Binary+": lifecycle context unavailable; continuing without context.\n") {
				t.Fatalf("failed callback warning = %q: %v", warning.String(), err)
			}
		})
	}
}

type agyStopSelectionDrift struct {
	ports.Store
	hookCaptureFixture
	inputs []ports.HookCapturePreparation
}

func (f *agyStopSelectionDrift) PrepareHookCapture(_ context.Context, input ports.HookCapturePreparation) (*core.HookCaptureEvent, error) {
	f.inputs = append(f.inputs, input)
	if len(f.inputs) == 1 {
		return f.event, nil
	}
	// The selection changed while the provider source was read.
	return nil, nil
}

func TestAgyStopFallbackRechecksFrozenSelection(t *testing.T) {
	root, queue := hookFlushFixture(t)
	fakeHome := t.TempDir()
	appData := filepath.Join(fakeHome, "app-data")
	t.Setenv("HOME", fakeHome)
	t.Setenv("ANTIGRAVITY_APP_DATA_DIR", appData)
	const session = "exact-session"
	for path, body := range map[string]string{
		filepath.Join(fakeHome, ".gemini", "config", "hooks.json"):                                `{"tmt":{"Stop":[{"type":"command","command":"'/private/fixture/tmt' __hook agy","timeout":3}]}}`,
		filepath.Join(appData, "brain", session, ".system_generated", "logs", "transcript.jsonl"): `{"type":"PLANNER_RESPONSE","source":"MODEL","content":"final"}`,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	event := hookFlushTestEvent()
	event.Capture.Provider, event.Capture.Session, event.Capture.Start = "agy", session, hookStart
	target := ports.AgyHookTarget{
		Binding:                     core.Binding{ID: event.Capture.Binding, IdentityID: event.Capture.Identity},
		CaptureSelectionFingerprint: "frozen-selection",
	}
	runtime := core.ProcessIncarnation{PID: event.Capture.PID, StartIdentity: event.Capture.Start}
	stop := agy.StopCapture{Session: session}
	for _, name := range []string{"ordinary Stop", "BeforeDigest"} {
		t.Run(name, func(t *testing.T) {
			fixture := &agyStopSelectionDrift{hookCaptureFixture: hookCaptureFixture{event: &event}}
			app := application{}
			if name == "ordinary Stop" {
				app.captureAgyStop(t.Context(), root, fixture, target, nil, runtime, stop, false)
			} else {
				owner := core.ProcessIncarnation{PID: runtime.PID + 1, StartIdentity: runtime.StartIdentity}
				binding := target.Binding
				binding.Session = core.BindingSessionState{RuntimeState: "running", LaunchOwner: &owner,
					Runtime: &runtime, ProviderSessionID: new(session)}
				evidence := &agyDigestLaunchEvidence{
					launch: core.HookCaptureLaunch{IdentityID: binding.IdentityID, BindingID: binding.ID,
						OwnerPID: owner.PID, OwnerStart: owner.StartIdentity},
					binding: binding, runtime: runtime, selection: target.CaptureSelectionFingerprint,
				}
				if err := app.captureAgyBeforeDigest(t.Context(), root, fixture, evidence, stop, 77); err != nil {
					t.Fatalf("selection drift should be ordinary non-capture: %v", err)
				}
			}
			if len(fixture.inputs) != 2 {
				t.Fatalf("Stop made %d preparations, want 2", len(fixture.inputs))
			}
			first, second := fixture.inputs[0], fixture.inputs[1]
			if first.Expected.ID != target.Binding.ID || first.CaptureSelectionFingerprint != target.CaptureSelectionFingerprint ||
				first.ProviderSession != session || first.Runtime != runtime || first.Final != nil ||
				first.FollowUp != (core.HookCaptureFollowUp{}) ||
				second.FollowUp.Usage != (name == "ordinary Stop") || second.Final == nil || second.Final.Text != "final" {
				t.Fatalf("unexpected preparations: %+v and %+v", first, second)
			}
			second.Final = nil
			second.FollowUp = core.HookCaptureFollowUp{}
			if !reflect.DeepEqual(first, second) {
				t.Fatalf("fallback changed the capture fence: %+v -> %+v", first, second)
			}
			if entry, err := queue.Next(t.Context()); err != nil || entry != nil || fixture.commit != nil {
				t.Fatalf("drift published a capture: queued=%+v, committed=%+v, err=%v", entry, fixture.commit, err)
			}
		})
	}
}

type agyDigestSnapshotFixture struct {
	ports.Store
	ports.StoreTx
	ports.BindingRepo
	binding      *core.Binding
	resume       *core.ResumeSnapshot
	endpoint     core.EndpointKey
	inRead       bool
	reads        int
	queries      []string
	closeErr     error
	writes       int
	continueErr  error
	continuation *ports.AgySessionContinuation
}

func (f *agyDigestSnapshotFixture) Read(_ context.Context, fn func(ports.StoreTx) error) error {
	f.reads++
	f.inRead = true
	err := fn(f)
	f.inRead = false
	return errors.Join(err, f.closeErr)
}

func (f *agyDigestSnapshotFixture) Write(_ context.Context, fn func(ports.StoreTx) error) error {
	f.writes++
	return fn(f)
}

func (f *agyDigestSnapshotFixture) ContinueAgySession(input ports.AgySessionContinuation) (bool, error) {
	f.continuation = &input
	return false, f.continueErr
}

func (f *agyDigestSnapshotFixture) Bindings() ports.BindingRepo { return f }

func (f *agyDigestSnapshotFixture) ReadAgyHookTarget(key core.EndpointKey) (*ports.AgyHookTarget, error) {
	if !f.inRead || key != f.endpoint {
		return nil, errors.New("unexpected endpoint lookup")
	}
	f.queries = append(f.queries, "endpoint")
	if f.binding == nil {
		return nil, nil
	}
	return &ports.AgyHookTarget{Binding: *f.binding, CaptureSelectionFingerprint: "exact-selection"}, nil
}

func (f *agyDigestSnapshotFixture) ReadResume(id core.IdentityID) (*core.ResumeSnapshot, error) {
	if !f.inRead || f.binding == nil || id != f.binding.IdentityID {
		return nil, errors.New("unexpected remembered-session lookup")
	}
	f.queries = append(f.queries, "resume")
	return f.resume, nil
}

type agyDigestProbeDeadline struct {
	context.Context
	deadline time.Time
}

func (c *agyDigestProbeDeadline) Deadline() (time.Time, bool) { return c.deadline, true }

func TestAgyDigestCallerSnapshotRefusals(t *testing.T) {
	server := core.ServerEvidence{Host: "tmux", Socket: "/tmp/private-test", ID: "test-server", PID: 42, StartTime: "1700000000"}
	pane := core.PaneObservation{ID: "%9", PID: 45}
	probeFailure := errors.New("private snapshot inspection failed")
	for _, tc := range []struct {
		name                                           string
		probeErr                                       error
		tmuxExit, malformed, captureOnly, drift        bool
		failures, expireOnProbe, wantProbes, wantReads int
		refusal                                        hookDigestRefusal
	}{
		{name: "explicit snapshot failure", probeErr: probeFailure, failures: 1, wantProbes: 1, refusal: "launch:caller_probe"},
		{name: "expired snapshot failure", probeErr: probeFailure, failures: 1, expireOnProbe: 1, wantProbes: 1, refusal: "launch:deadline"},
		{name: "tmux command failure recovers", tmuxExit: true, failures: 1, wantProbes: 2, wantReads: 1},
		{name: "missing pane recovers", failures: 1, wantProbes: 2, wantReads: 1},
		{name: "tmux command failure exhausts deadline", tmuxExit: true, failures: 2, expireOnProbe: 2, wantProbes: 2, refusal: "launch:deadline"},
		{name: "missing pane exhausts deadline", failures: 2, expireOnProbe: 2, wantProbes: 2, refusal: "launch:deadline"},
		{name: "malformed caller claim", malformed: true},
		{name: "drifted snapshot stays quiet", drift: true, wantProbes: 1},
		{name: "capture-only snapshot failure", probeErr: probeFailure, failures: 1, captureOnly: true, wantProbes: 1},
		{name: "capture-only missing pane does not retry", failures: 1, captureOnly: true, wantProbes: 1},
		{name: "capture-only command failure does not retry", tmuxExit: true, failures: 1, captureOnly: true, wantProbes: 1},
		{name: "successful exact snapshot reaches binding read", wantProbes: 1, wantReads: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &agyDigestSnapshotFixture{endpoint: core.EndpointKey{Host: server.Host, ServerID: server.ID, PaneID: pane.ID}}
			deadline := time.Now().Add(time.Minute)
			ctx := &agyDigestProbeDeadline{Context: t.Context(), deadline: deadline}
			env := map[string]string{"TMUX": server.Socket + ",42,0", "TMUX_PANE": pane.ID}
			if tc.malformed {
				env["TMUX_PANE"] = "bad-pane"
			}
			probes, claims := 0, 0
			app := application{caller: callerSelector{
				lookup: func(key string) (string, bool) {
					if key == "TMUX" {
						claims++
					}
					value, ok := env[key]
					return value, ok
				},
				probe: func(probeCtx context.Context, ref ports.PaneRef) (core.EndpointProbe, error) {
					probes++
					probeDeadline, bounded := probeCtx.Deadline()
					if ref.Server != server.Socket || ref.PaneID != pane.ID || probes > tc.wantProbes ||
						!bounded || !probeDeadline.Equal(deadline) {
						t.Fatalf("unexpected snapshot probe: %+v (call %d, deadline %v)", ref, probes, probeDeadline)
					}
					if probes == tc.expireOnProbe {
						ctx.deadline = time.Now().Add(-time.Second)
					}
					if probes <= tc.failures && tc.tmuxExit {
						client := tmux.Client{Path: "/bin/false", Process: digestWorkerRun(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
							return ports.Bounded{ExitCode: 1}, nil
						})}
						_, err := client.ProbeBinding(probeCtx, ref)
						if !tmux.IsCommandFailure(err) {
							t.Fatalf("fixture expected a tmux command failure, got %v", err)
						}
						return core.EndpointProbe{}, err
					}
					snapshot := core.EndpointProbe{State: core.EndpointProbeLive, Server: server}
					if probes <= tc.failures {
						return snapshot, tc.probeErr
					}
					snapshot.Panes = []core.PaneObservation{pane}
					if tc.drift {
						snapshot.Server.PID++
					}
					return snapshot, nil
				},
			}}
			failRunner := digestWorkerRun(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				t.Fatalf("unexpected process proof: %+v", spec)
				return ports.Bounded{}, nil
			})
			got, err := app.observeAgyDigestLaunch(ctx, store, "exact-session", nil, nil, !tc.captureOnly, failRunner)
			var wantErr error
			if tc.refusal != "" {
				wantErr = tc.refusal
				var stderr strings.Builder
				if reportDigestWorkerFailure(&stderr, err) != 1 || stderr.String() != string(tc.refusal) {
					t.Fatalf("worker refusal=%q, want %q", &stderr, tc.refusal)
				}
			}
			if got != nil || !errors.Is(err, wantErr) || probes != tc.wantProbes || claims != 1 || store.reads != tc.wantReads || store.writes != 0 {
				t.Fatalf("launch=%+v error=%v probes=%d claims=%d reads=%d writes=%d", got, err, probes, claims, store.reads, store.writes)
			}
		})
	}
}

func TestAgyDigestUnobservedCallerRefusals(t *testing.T) {
	testDigestUnobservedCallerRefusals(t, core.DriverAgy)
}

func TestClaudeDigestUnobservedCallerRefusals(t *testing.T) {
	testDigestUnobservedCallerRefusals(t, core.DriverClaude)
}

func testDigestUnobservedCallerRefusals(t *testing.T, driver core.DriverName) {
	t.Helper()
	const socket = "/tmp/private-test"
	const serverPID = 42
	for _, tc := range []struct {
		name                                         string
		discoverErr                                  error
		expired, captureOnly, malformed, noDiscovery bool
		rechecking                                   bool
		wantDiscoveries                              int
		refusal                                      hookDigestRefusal
	}{
		{name: "explicitly unobserved on selected server", discoverErr: tmux.ErrCallerUnobserved, wantDiscoveries: 1, refusal: "launch:caller"},
		{name: "explicitly unobserved after deadline", discoverErr: tmux.ErrCallerUnobserved, expired: true, wantDiscoveries: 1, refusal: "launch:deadline"},
		{name: "unobserved caller stays quiet outside Digest", discoverErr: tmux.ErrCallerUnobserved, captureOnly: true, wantDiscoveries: 1},
		{name: "unobserved during claimed recheck", discoverErr: tmux.ErrCallerUnobserved, rechecking: true, wantDiscoveries: 1, refusal: "launch:caller"},
		{name: "unclassified discovery error stays quiet", discoverErr: errors.New("private discovery failed"), wantDiscoveries: 1},
		{name: "empty evidence without a proved absence stays quiet", wantDiscoveries: 1},
		{name: "malformed claim stays quiet", malformed: true},
		{name: "missing discovery stays quiet", noDiscovery: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &agyDigestSnapshotFixture{}
			ctx := &agyDigestProbeDeadline{Context: t.Context(), deadline: time.Now().Add(time.Minute)}
			discoveries := 0
			raw := socket + ",42,0"
			if tc.malformed {
				raw = "malformed"
			}
			selector := callerSelector{
				lookup: func(key string) (string, bool) {
					if key == "TMUX" {
						return raw, true
					}
					return "", false
				},
				discover: func(_ context.Context, selected string, pid uint64, pane string, caller int) (tmux.PaneSnapshot, error) {
					discoveries++
					if selected != socket || pid != serverPID || pane != "" || caller != os.Getpid() || discoveries > tc.wantDiscoveries {
						t.Fatalf("unexpected tmux discovery: %q, %d, %q, %d (call %d)", selected, pid, pane, caller, discoveries)
					}
					if tc.expired {
						ctx.deadline = time.Now().Add(-time.Second)
					}
					return tmux.PaneSnapshot{}, tc.discoverErr
				},
				probe: func(_ context.Context, pane ports.PaneRef) (core.EndpointProbe, error) {
					t.Fatalf("unexpected pane probe: %+v", pane)
					return core.EndpointProbe{}, nil
				},
			}
			if tc.noDiscovery {
				selector.discover = nil
			}
			failRunner := digestWorkerRun(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				t.Fatalf("unexpected process proof: %+v", spec)
				return ports.Bounded{}, nil
			})
			app := application{caller: selector}
			var err error
			verified := false
			recheck := func(ctx context.Context) bool {
				if driver == core.DriverClaude {
					mode := claudeDigestBeforeCapture
					if tc.captureOnly {
						mode = claudeOrdinaryStop
					} else if tc.rechecking {
						mode = claudeDigestFullProof
					}
					var main core.ProcessIncarnation
					_, main, err = app.proveClaudeStop(ctx, home.Root{}, store, claude.Stop{Session: "exact-session"}, nil, failRunner, mode)
					verified = main.PID != 0
				} else {
					var evidence *agyDigestLaunchEvidence
					evidence, err = app.observeAgyDigestLaunch(ctx, store, "exact-session", nil, nil, !tc.captureOnly, failRunner)
					verified = evidence != nil
				}
				return verified && err == nil
			}
			if tc.rechecking && driver == core.DriverClaude {
				batch := core.DigestChecklist{ID: "batch", IdentityID: "identity", AttemptToken: "attempt", State: core.DigestStateClaimed}
				claims := &claudeDigestFixture{}
				_, publishErr := publishStopDigest(ctx, claims, digest.ClaimedChecklist{Batch: batch, Text: "held"},
					recheck, nil, func(context.Context, []byte) (int, error) {
						t.Fatal("unobserved caller wrote the handoff")
						return 0, nil
					}, func() uint64 { return 10 })
				want := core.DigestSettlement{IdentityID: batch.IdentityID, ChecklistID: batch.ID, AttemptToken: batch.AttemptToken,
					Outcome: core.DigestStateDefinitelyUnsent, NowMs: 10}
				if publishErr != nil || !slices.Equal(claims.settled, []core.DigestSettlement{want}) {
					t.Fatalf("parent settlement = %+v, error = %v", claims.settled, publishErr)
				}
			} else {
				recheck(ctx)
			}
			var wantErr error
			if tc.refusal != "" {
				wantErr = tc.refusal
				var stderr strings.Builder
				if reportDigestWorkerFailure(&stderr, err) != 1 || stderr.String() != string(tc.refusal) {
					t.Fatalf("worker refusal=%q, want %q", &stderr, tc.refusal)
				}
			}
			if verified || !errors.Is(err, wantErr) || discoveries != tc.wantDiscoveries || store.reads != 0 || store.writes != 0 {
				t.Fatalf("verified=%t error=%v discoveries=%d reads=%d writes=%d",
					verified, err, discoveries, store.reads, store.writes)
			}
		})
	}
}

func TestAgyDigestPinnedCallerPaneRefusals(t *testing.T) {
	const start = "ps-v1:Mon Jan 1 00:00:00 2024"
	const newer = "ps-v1:Mon Jan 1 00:00:01 2024"
	server := core.ServerEvidence{Host: "tmux", Socket: "/tmp/private-test", ID: "test-server", PID: 42, StartTime: start}
	ref := ports.PaneRef{Server: server.Socket, PaneID: "%9"}
	pinned := core.ProcessIncarnation{PID: 45, StartIdentity: start}
	for _, tc := range []struct {
		name                                           string
		panePID                                        uint64
		paneStart                                      *string
		differentServer, expired, captureOnly, ambient bool
		wantReads                                      int
		refusal                                        hookDigestRefusal
	}{
		{name: "proved different PID", panePID: 46, paneStart: new(newer), refusal: "launch:caller:pane"},
		{name: "proved different PID after deadline", panePID: 46, paneStart: new(newer), expired: true, refusal: "launch:deadline"},
		{name: "exact pinned pane", panePID: pinned.PID, paneStart: new(start), wantReads: 1},
		{name: "same PID with different start", panePID: pinned.PID, paneStart: new(newer)},
		{name: "different server", panePID: 46, paneStart: new(newer), differentServer: true},
		{name: "replacement with missing start", panePID: 46},
		{name: "replacement with invalid start", panePID: 46, paneStart: new("invalid")},
		{name: "capture only", panePID: 46, paneStart: new(newer), captureOnly: true},
		{name: "ambient claim has no process pin", panePID: 46, paneStart: new(newer), ambient: true, wantReads: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &agyDigestSnapshotFixture{
				endpoint: core.EndpointKey{Host: server.Host, ServerID: server.ID, PaneID: ref.PaneID},
				binding:  &core.Binding{}, // An incomplete row is different from a proved unbound pane.
			}
			ctx := &agyDigestProbeDeadline{Context: t.Context(), deadline: time.Now().Add(time.Minute)}
			discoveries, probes := 0, 0
			claimChecks := 0
			env := map[string]string{}
			if tc.ambient {
				env["TMUX"], env["TMUX_PANE"] = server.Socket+",42,0", ref.PaneID
			}
			app := application{caller: callerSelector{
				lookup: func(key string) (string, bool) { value, ok := env[key]; return value, ok },
				discover: func(_ context.Context, socket string, pid uint64, pane string, caller int) (tmux.PaneSnapshot, error) {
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
					if tc.ambient || discoveries > 1 || socket != "" || pid != 0 || pane != "" || caller != os.Getpid() {
						t.Fatalf("unexpected discovery: %q, %d, %q, %d (call %d)", socket, pid, pane, caller, discoveries)
					}
					return tmux.PaneSnapshot{Pane: ref, Server: server, Process: pinned}, nil
				},
				probe: func(_ context.Context, actual ports.PaneRef) (core.EndpointProbe, error) {
					probes++
					if actual != ref || probes > 1 {
						t.Fatalf("unexpected pane probe: %+v (call %d)", actual, probes)
					}
					if tc.expired {
						ctx.deadline = time.Now().Add(-time.Second)
					}
					observed := server
					if tc.differentServer {
						observed.ID = "different-server"
					}
					return core.EndpointProbe{State: core.EndpointProbeLive, Server: observed,
						Panes: []core.PaneObservation{{ID: ref.PaneID, PID: tc.panePID, Incarnation: tc.paneStart}}}, nil
				},
			}}
			failRunner := digestWorkerRun(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				t.Fatalf("unexpected process proof: %+v", spec)
				return ports.Bounded{}, nil
			})
			got, err := app.observeAgyDigestLaunch(ctx, store, "exact-session", nil, nil, !tc.captureOnly, failRunner)
			var wantErr error
			if tc.refusal != "" {
				wantErr = tc.refusal
				var stderr strings.Builder
				if reportDigestWorkerFailure(&stderr, err) != 1 || stderr.String() != string(tc.refusal) {
					t.Fatalf("worker refusal=%q, want %q", &stderr, tc.refusal)
				}
			}
			wantDiscoveries := 1
			if tc.ambient {
				wantDiscoveries = 0
			}
			if got != nil || !errors.Is(err, wantErr) || discoveries != wantDiscoveries || probes != 1 ||
				store.reads != tc.wantReads || store.writes != 0 {
				t.Fatalf("launch=%+v error=%v discoveries=%d probes=%d reads=%d writes=%d",
					got, err, discoveries, probes, store.reads, store.writes)
			}
		})
	}
}

func TestAgyDigestAdmissionUsesOneExactReadBeforeProcessProof(t *testing.T) {
	const session = "exact-session"
	const panePID, runtimePID, ownerPID = 90000001, 90000002, 90000003
	const start = "Mon Jan 1 00:00:00 2024"
	const token = "ps-v1:" + start
	const otherID = "00000000-0000-4000-8000-000000000003"
	identity := core.Identity{ID: "00000000-0000-4000-8000-000000000001", Name: "Worker", CanonicalName: "worker"}
	main := core.ProcessIncarnation{PID: runtimePID, StartIdentity: token}
	owner := core.ProcessIncarnation{PID: ownerPID, StartIdentity: token}
	binding := core.Binding{
		ID: "00000000-0000-4000-8000-000000000002", IdentityID: identity.ID, PaneID: "%3", PanePID: panePID, PaneIncarnation: new(token),
		Server:  core.ServerEvidence{Host: "tmux", ID: "server", Socket: "/tmp/fixture.sock", PID: 90000004, StartTime: token},
		Session: core.BindingSessionState{RuntimeState: "running", Runtime: &main, LaunchOwner: &owner, ProviderSessionID: new(session)},
	}
	marker := binding.Marker(identity)
	probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: binding.Server,
		Panes: []core.PaneObservation{{ID: binding.PaneID, PID: panePID, Incarnation: new(token), Marker: &marker}}}
	launch := core.HookCaptureLaunch{IdentityID: identity.ID, BindingID: binding.ID, OwnerPID: ownerPID, OwnerStart: token}
	setStoredSession := func(f *agyDigestSnapshotFixture, id *string) {
		f.binding.Session.ProviderSessionID = id
		f.resume.PriorBinding.Session.ProviderSessionID = id
	}
	differentOwner := func(_ *agyDigestSnapshotFixture, scope *core.HookCaptureLaunch) {
		scope.OwnerStart = "ps-v1:Mon Jan 1 00:00:01 2024"
	}
	unbound := func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) { f.binding = nil }
	ownerless := func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
		f.binding.Session.LaunchOwner = nil
		f.resume.PriorBinding.Session.LaunchOwner = nil
	}
	for _, tc := range []struct {
		name                                          string
		mutate                                        func(*agyDigestSnapshotFixture, *core.HookCaptureLaunch)
		runtimeFence                                  *core.ProcessIncarnation
		wantQueries                                   []string
		wantProof                                     bool
		processQueries                                int
		ownerOutput, callerState                      string
		nonRunningState                               string
		ownerError, ancestryError                     error
		ancestryExit                                  int
		wantRefusal                                   hookDigestRefusal
		awaiting, expireDuringOwnerProbe              bool
		expireDuringAncestryProbe, noAncestry         bool
		expiredSnapshot                               bool
		differentRuntimePID, expireDuringRuntimeProbe bool
		wantContinuation                              bool
		captureOnly, wrongEndpoint, changedRuntime    bool
		missingPaneStart, discoverLaunch              bool
		markerBinding                                 core.BindingID
		wrongServer, emptyMarker                      bool
	}{
		{name: "exact", wantQueries: []string{"endpoint", "resume"}, wantProof: true, processQueries: 3, ownerOutput: start + " S\n"},
		{name: "different stored session during claimed recheck", runtimeFence: &main,
			mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
				setStoredSession(f, new("other-session"))
			}, wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:session"},
		{name: "missing stored session precedes remembered mismatch",
			mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
				setStoredSession(f, nil)
				f.resume.Selected = nil
			}, wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:session"},
		{name: "caller probe error precedes stored session mismatch", ancestryError: errors.New("private ancestry probe failed"),
			mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
				setStoredSession(f, new("other-session"))
			}, wantQueries: []string{"endpoint", "resume"}, processQueries: 1, wantRefusal: "launch:caller:process"},
		{name: "unproved caller with wrong stored session reports caller process failure", noAncestry: true,
			mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
				setStoredSession(f, new("other-session"))
			}, wantQueries: []string{"endpoint", "resume"}, processQueries: 1, wantRefusal: "launch:caller:process"},
		{name: "capture-only wrong stored session refuses before process proof", captureOnly: true,
			mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
				setStoredSession(f, new("other-session"))
			}, wantQueries: []string{"endpoint", "resume"}},
		{name: "non-awaiting unknown state refuses after caller proof", nonRunningState: "unknown",
			wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:binding"},
		{name: "ended state during claimed recheck", nonRunningState: "ended", runtimeFence: &main,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:binding"},
		{name: "non-running binding with expired caller probe", nonRunningState: "ended", expireDuringAncestryProbe: true,
			ancestryError: errors.New("private ancestry probe failed"),
			wantQueries:   []string{"endpoint", "resume"}, processQueries: 1, wantRefusal: "launch:deadline"},
		{name: "unproved caller on non-running binding reports caller process failure", nonRunningState: "ended", noAncestry: true,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 1, wantRefusal: "launch:caller:process"},
		{name: "non-running binding without runtime remains quiet", nonRunningState: "unknown",
			mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
				f.binding.Session.Runtime, f.resume.PriorBinding.Session.Runtime = nil, nil
			}, wantQueries: []string{"endpoint", "resume"}},
		{name: "non-running plain binding remains quiet", nonRunningState: "ended",
			mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
				f.binding.Session.PlainProgram, f.resume.PriorBinding.Session.PlainProgram = new("sh"), new("sh")
			}, wantQueries: []string{"endpoint", "resume"}},
		{name: "non-running directly pane-owned runtime remains quiet", nonRunningState: "unknown",
			mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
				paneRuntime := core.ProcessIncarnation{PID: panePID, StartIdentity: token}
				f.binding.Session.Runtime, f.resume.PriorBinding.Session.Runtime = &paneRuntime, &paneRuntime
			}, wantQueries: []string{"endpoint", "resume"}},
		{name: "non-running capture-only remains quiet", nonRunningState: "ended", captureOnly: true,
			wantQueries: []string{"endpoint", "resume"}},
		{name: "non-running binding with drifted endpoint remains quiet", nonRunningState: "ended", wrongEndpoint: true,
			wantQueries: []string{"endpoint", "resume"}},
		{name: "unknown marker stays quiet", wantQueries: []string{"endpoint", "resume"}, wrongEndpoint: true},
		{name: "observed empty marker during claimed recheck", emptyMarker: true, runtimeFence: &main,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:endpoint"},
		{name: "observed empty marker during awaiting", emptyMarker: true, awaiting: true, ownerOutput: start + " S\n",
			wantQueries: []string{"endpoint", "resume"}, processQueries: 3, wantRefusal: "launch:binding"},
		{name: "unknown marker during awaiting stays quiet", wrongEndpoint: true, awaiting: true,
			wantQueries: []string{"endpoint", "resume"}},
		{name: "observed empty marker without exact pane start stays quiet", emptyMarker: true, missingPaneStart: true,
			wantQueries: []string{"endpoint", "resume"}},
		{name: "observed empty marker during capture stays quiet", emptyMarker: true, captureOnly: true,
			wantQueries: []string{"endpoint", "resume"}},
		{name: "explicit competing marker during claimed recheck", markerBinding: otherID, runtimeFence: &main,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:endpoint"},
		{name: "competing marker with no caller proof reports caller process failure", markerBinding: otherID, noAncestry: true,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 1, wantRefusal: "launch:caller:process"},
		{name: "reused runtime precedes competing marker during claimed recheck", markerBinding: otherID, changedRuntime: true,
			runtimeFence: &main, wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:session"},
		{name: "different live PID precedes competing marker", markerBinding: otherID, differentRuntimePID: true,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:session"},
		{name: "competing marker preserves caller probe error", markerBinding: otherID,
			ancestryError: errors.New("private ancestry probe failed"),
			wantQueries:   []string{"endpoint", "resume"}, processQueries: 1, wantRefusal: "launch:caller:process"},
		{name: "malformed marker stays quiet", markerBinding: "invalid", wantQueries: []string{"endpoint", "resume"}},
		{name: "competing marker on another server stays quiet", markerBinding: otherID, wrongServer: true,
			wantQueries: []string{"endpoint", "resume"}},
		{name: "competing marker without exact pane start stays quiet", markerBinding: otherID, missingPaneStart: true,
			wantQueries: []string{"endpoint", "resume"}},
		{name: "different supplied owner precedes competing marker", markerBinding: otherID, mutate: differentOwner,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:binding"},
		{name: "different supplied identity precedes session and competing marker", markerBinding: otherID,
			mutate: func(f *agyDigestSnapshotFixture, scope *core.HookCaptureLaunch) {
				scope.IdentityID = otherID
				setStoredSession(f, nil)
				f.resume.Selected = nil
			}, wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:binding"},
		{name: "different supplied binding precedes competing marker during claimed recheck", markerBinding: otherID, runtimeFence: &main,
			mutate: func(_ *agyDigestSnapshotFixture, scope *core.HookCaptureLaunch) {
				scope.BindingID = otherID
			}, wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:binding"},
		{name: "competing marker with malformed supplied coordinates stays quiet", markerBinding: otherID,
			mutate: func(_ *agyDigestSnapshotFixture, scope *core.HookCaptureLaunch) {
				scope.BindingID = "invalid"
			}, wantQueries: []string{"endpoint", "resume"}},
		{name: "competing marker with different supplied owner and unproved caller reports caller process failure", markerBinding: otherID,
			mutate: differentOwner, noAncestry: true, wantQueries: []string{"endpoint", "resume"}, processQueries: 1, wantRefusal: "launch:caller:process"},
		{name: "different supplied owner precedes runtime drift and competing marker", markerBinding: otherID,
			mutate: differentOwner, changedRuntime: true, wantQueries: []string{"endpoint", "resume"},
			processQueries: 2, wantRefusal: "launch:binding"},
		{name: "caller probe error precedes supplied owner drift and competing marker", markerBinding: otherID,
			mutate: differentOwner, ancestryError: errors.New("private caller probe failed"),
			wantQueries: []string{"endpoint", "resume"}, processQueries: 1, wantRefusal: "launch:caller:process"},
		{name: "different stored session precedes competing marker during claimed recheck", markerBinding: otherID, runtimeFence: &main,
			mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
				setStoredSession(f, new("other-session"))
			}, wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:session"},
		{name: "missing stored session precedes remembered selection and competing marker", markerBinding: otherID,
			mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
				setStoredSession(f, nil)
				f.resume.Selected = nil
			}, wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:session"},
		{name: "missing remembered selection precedes competing marker", markerBinding: otherID,
			mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
				f.resume.Selected = nil
			}, wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:remembered"},
		{name: "different remembered driver precedes competing marker", markerBinding: otherID,
			mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
				f.resume.Selected.Driver = core.DriverCodex
			}, wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:remembered"},
		{name: "different remembered session precedes competing marker", markerBinding: otherID,
			mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
				f.resume.Selected.ProviderSession = "other-session"
			}, wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:remembered"},
		{name: "caller probe error precedes session and competing marker", markerBinding: otherID,
			ancestryError: errors.New("private caller probe failed"),
			mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
				setStoredSession(f, nil)
				f.resume.Selected = nil
			}, wantQueries: []string{"endpoint", "resume"}, processQueries: 1, wantRefusal: "launch:caller:process"},
		{name: "competing marker with different session requires a proved caller", markerBinding: otherID, noAncestry: true,
			mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
				setStoredSession(f, new("other-session"))
			}, wantQueries: []string{"endpoint", "resume"}, processQueries: 1, wantRefusal: "launch:caller:process"},
		{name: "awaiting competing marker with exact live owner during claimed recheck", markerBinding: otherID, awaiting: true,
			runtimeFence: &main, ownerOutput: start + " S\n", wantQueries: []string{"endpoint", "resume"},
			processQueries: 3, wantRefusal: "launch:binding"},
		{name: "awaiting competing marker with unconfirmed owner", markerBinding: otherID, awaiting: true,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 3, wantRefusal: "launch:binding"},
		{name: "awaiting competing marker preserves owner probe error", markerBinding: otherID, awaiting: true,
			ownerError: errors.New("private owner probe failed"), wantQueries: []string{"endpoint", "resume"},
			processQueries: 3, wantRefusal: "launch:continuation:owner_probe"},
		{name: "awaiting competing marker preserves expired owner probe error", markerBinding: otherID, awaiting: true,
			ownerError: errors.New("private owner probe failed"), expireDuringOwnerProbe: true,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 3, wantRefusal: "launch:deadline"},
		{name: "awaiting competing marker preserves caller probe error", markerBinding: otherID, awaiting: true,
			ancestryError: errors.New("private caller probe failed"), wantQueries: []string{"endpoint", "resume"},
			processQueries: 1, wantRefusal: "launch:caller:process"},
		{name: "awaiting competing marker without a caller reports caller process failure", markerBinding: otherID, awaiting: true, noAncestry: true,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 1, wantRefusal: "launch:caller:process"},
		{name: "awaiting competing marker with reused runtime stops before owner probe", markerBinding: otherID, awaiting: true, changedRuntime: true,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:binding"},
		{name: "awaiting competing marker with different live PID stops before owner probe", markerBinding: otherID, awaiting: true, differentRuntimePID: true,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:binding"},
		{name: "awaiting competing marker with different scope stops before owner probe", markerBinding: otherID, awaiting: true, mutate: differentOwner,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:binding"},
		{name: "awaiting competing marker with different scope and no caller reports caller process failure", markerBinding: otherID, awaiting: true, mutate: differentOwner,
			noAncestry: true, wantQueries: []string{"endpoint", "resume"}, processQueries: 1, wantRefusal: "launch:caller:process"},
		{name: "awaiting competing marker without exact pane start stays quiet", markerBinding: otherID, awaiting: true, missingPaneStart: true,
			wantQueries: []string{"endpoint", "resume"}},
		{name: "awaiting malformed marker stays quiet", markerBinding: "invalid", awaiting: true,
			wantQueries: []string{"endpoint", "resume"}},
		{name: "awaiting competing marker during capture stays quiet", markerBinding: otherID, awaiting: true, captureOnly: true,
			wantQueries: []string{"endpoint", "resume"}},
		{name: "competing marker during capture stays quiet", markerBinding: otherID, captureOnly: true,
			wantQueries: []string{"endpoint", "resume"}},
		{name: "running PID reused", wantQueries: []string{"endpoint", "resume"}, processQueries: 2,
			changedRuntime: true, wantRefusal: "launch:session"},
		{name: "different running PID during claimed recheck", wantQueries: []string{"endpoint", "resume"}, processQueries: 2,
			differentRuntimePID: true, runtimeFence: &main, wantRefusal: "launch:session"},
		{name: "proved mismatch precedes final deadline", wantQueries: []string{"endpoint", "resume"}, processQueries: 2,
			changedRuntime: true, expireDuringRuntimeProbe: true, wantRefusal: "launch:session"},
		{name: "capture-only runtime mismatch stays quiet", captureOnly: true, wantQueries: []string{"endpoint", "resume"}, processQueries: 2,
			changedRuntime: true},
		{name: "awaiting runtime PID reused", awaiting: true, wantQueries: []string{"endpoint", "resume"}, processQueries: 2,
			changedRuntime: true, wantRefusal: "launch:binding"},
		{name: "different awaiting runtime PID during claimed recheck", awaiting: true, runtimeFence: &main,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 2,
			differentRuntimePID: true, wantRefusal: "launch:binding"},
		{name: "owner reuse", wantQueries: []string{"endpoint", "resume"}, processQueries: 3,
			ownerOutput: "Mon Jan 1 00:00:01 2024 S\n", wantRefusal: "launch:owner"},
		{name: "stopped owner", wantQueries: []string{"endpoint", "resume"}, processQueries: 3,
			ownerOutput: start + " T\n", wantRefusal: "launch:owner_not_live"},
		{name: "zombie owner", wantQueries: []string{"endpoint", "resume"}, processQueries: 3,
			ownerOutput: start + " Z\n", wantRefusal: "launch:owner_not_live"},
		{name: "unknown owner", wantQueries: []string{"endpoint", "resume"}, processQueries: 3, wantRefusal: "launch:owner_probe"},
		{name: "failed owner probe", wantQueries: []string{"endpoint", "resume"}, processQueries: 3,
			ownerError: errors.New("private failure"), wantRefusal: "launch:owner_probe"},
		{name: "capture-only keeps unproved owner quiet", wantQueries: []string{"endpoint", "resume"}, processQueries: 3, captureOnly: true},
		{name: "awaiting owner probe failed", awaiting: true, wantQueries: []string{"endpoint", "resume"}, processQueries: 3,
			ownerError: errors.New("private owner probe failed"), wantRefusal: "launch:continuation:owner_probe"},
		{name: "awaiting owner probe expired", awaiting: true, expireDuringOwnerProbe: true, wantQueries: []string{"endpoint", "resume"}, processQueries: 3,
			ownerError: errors.New("private owner probe failed"), wantRefusal: "launch:deadline"},
		{name: "stopped caller during claimed recheck", runtimeFence: &main, callerState: "T",
			wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:caller:process"},
		{name: "gone caller with competing marker", markerBinding: otherID, callerState: "Z",
			wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:caller:process"},
		{name: "awaiting stopped caller observed after deadline", awaiting: true, callerState: "T", expireDuringRuntimeProbe: true,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:deadline"},
		{name: "caller with unknown process state reports caller process failure", callerState: "?",
			wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:caller:process"},
		{name: "capture-only unknown caller stays quiet", captureOnly: true, callerState: "?",
			wantQueries: []string{"endpoint", "resume"}, processQueries: 2},
		{name: "awaiting unknown caller observed after deadline", awaiting: true, callerState: "?", expireDuringRuntimeProbe: true,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:deadline"},
		{name: "capture-only stopped caller stays quiet", captureOnly: true, callerState: "T",
			wantQueries: []string{"endpoint", "resume"}, processQueries: 2},
		{name: "running ancestry inventory exits nonzero during claimed recheck", runtimeFence: &main, ancestryExit: 1,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 1, wantRefusal: "launch:caller:process"},
		{name: "awaiting ancestry inventory exits nonzero after deadline", awaiting: true, ancestryExit: 1, expireDuringAncestryProbe: true,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 1, wantRefusal: "launch:deadline"},
		{name: "ancestry inventory exits nonzero on a competing marker", markerBinding: otherID, ancestryExit: 1,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 1, wantRefusal: "launch:caller:process"},
		{name: "ancestry inventory exits nonzero on an unbound pane", mutate: unbound, ancestryExit: 1,
			wantQueries: []string{"endpoint"}, processQueries: 1, wantRefusal: "launch:caller:process"},
		{name: "capture-only ancestry exit stays quiet", captureOnly: true, ancestryExit: 1,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 1},
		{name: "running ancestry probe failed", wantQueries: []string{"endpoint", "resume"}, processQueries: 1,
			ancestryError: errors.New("private ancestry probe failed"), wantRefusal: "launch:caller:process"},
		{name: "awaiting ancestry probe failed", awaiting: true, wantQueries: []string{"endpoint", "resume"}, processQueries: 1,
			ancestryError: errors.New("private ancestry probe failed"), wantRefusal: "launch:caller:process"},
		{name: "awaiting ancestry probe expired", awaiting: true, expireDuringAncestryProbe: true,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 1,
			ancestryError: errors.New("private ancestry probe failed"), wantRefusal: "launch:deadline"},
		{name: "capture-only ancestry probe error stays raw", captureOnly: true, wantQueries: []string{"endpoint", "resume"}, processQueries: 1,
			ancestryError: errors.New("private ancestry probe failed")},
		{name: "no caller ancestry reports caller process failure", noAncestry: true, wantQueries: []string{"endpoint", "resume"}, processQueries: 1, wantRefusal: "launch:caller:process"},
		{name: "awaiting caller proof unavailable", awaiting: true, noAncestry: true,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 1, wantRefusal: "launch:caller:process"},
		{name: "awaiting owner unknown", awaiting: true, wantQueries: []string{"endpoint", "resume"}, processQueries: 3,
			wantRefusal: "launch:binding"},
		{name: "awaiting owner suspended", awaiting: true, wantQueries: []string{"endpoint", "resume"}, processQueries: 3,
			ownerOutput: start + " T\n", wantRefusal: "launch:binding"},
		{name: "awaiting owner zombie", awaiting: true, wantQueries: []string{"endpoint", "resume"}, processQueries: 3,
			ownerOutput: start + " Z\n", wantRefusal: "launch:binding"},
		{name: "awaiting owner reused", awaiting: true, wantQueries: []string{"endpoint", "resume"}, processQueries: 3,
			ownerOutput: "Mon Jan 1 00:00:01 2024 S\n", wantRefusal: "launch:binding"},
		{name: "awaiting continuation declined during claimed recheck", awaiting: true, runtimeFence: &main,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 3,
			ownerOutput: start + " S\n", wantContinuation: true, wantRefusal: "launch:binding"},
		{name: "awaiting continuation write error keeps its diagnostic", awaiting: true,
			mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
				f.continueErr = errors.New("private continuation write failed")
			}, wantQueries: []string{"endpoint", "resume"}, processQueries: 3,
			ownerOutput: start + " S\n", wantContinuation: true, wantRefusal: "launch:continuation:write:error"},
		{name: "unbound marked pane after exact caller proof", mutate: unbound,
			wantQueries: []string{"endpoint"}, processQueries: 2, wantRefusal: "launch:caller"},
		{name: "unbound unmarked pane during claimed recheck", mutate: unbound, wrongEndpoint: true, runtimeFence: &main,
			wantQueries: []string{"endpoint"}, processQueries: 2, wantRefusal: "launch:caller"},
		{name: "unbound pane with no proved caller reports caller process failure", mutate: unbound, noAncestry: true,
			wantQueries: []string{"endpoint"}, processQueries: 1, wantRefusal: "launch:caller:process"},
		{name: "unbound pane with failed process proof", mutate: unbound, ancestryError: errors.New("private ancestry probe failed"),
			wantQueries: []string{"endpoint"}, processQueries: 1, wantRefusal: "launch:caller:process"},
		{name: "unbound pane with failed process proof after deadline", mutate: unbound, expireDuringAncestryProbe: true,
			ancestryError: errors.New("private ancestry probe failed"), wantQueries: []string{"endpoint"}, processQueries: 1, wantRefusal: "launch:deadline"},
		{name: "unbound pane without a valid pane start stays quiet", mutate: unbound, missingPaneStart: true,
			wantQueries: []string{"endpoint"}},
		{name: "unbound capture-only stays quiet", mutate: unbound, captureOnly: true, wantQueries: []string{"endpoint"}},
		{name: "proved discovered caller has no recorded launcher", mutate: ownerless, discoverLaunch: true,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:binding"},
		{name: "missing launcher precedes session and remembered mismatches", discoverLaunch: true,
			mutate: func(f *agyDigestSnapshotFixture, scope *core.HookCaptureLaunch) {
				ownerless(f, scope)
				setStoredSession(f, new("other-session"))
				f.resume.Selected = nil
			}, wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:binding"},
		{name: "missing launcher with unproved caller reports caller process failure", mutate: ownerless, discoverLaunch: true, noAncestry: true,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 1, wantRefusal: "launch:caller:process"},
		{name: "missing launcher preserves caller process error", mutate: ownerless, discoverLaunch: true,
			ancestryError: errors.New("private ancestry probe failed"),
			wantQueries:   []string{"endpoint", "resume"}, processQueries: 1, wantRefusal: "launch:caller:process"},
		{name: "missing launcher preserves caller process deadline", mutate: ownerless, discoverLaunch: true, expireDuringAncestryProbe: true,
			ancestryError: errors.New("private ancestry probe failed"),
			wantQueries:   []string{"endpoint", "resume"}, processQueries: 1, wantRefusal: "launch:deadline"},
		{name: "missing launcher without exact marker stays quiet", mutate: ownerless, discoverLaunch: true, wrongEndpoint: true,
			wantQueries: []string{"endpoint", "resume"}},
		{name: "missing launcher without exact pane start stays quiet", mutate: ownerless, discoverLaunch: true, missingPaneStart: true,
			wantQueries: []string{"endpoint", "resume"}},
		{name: "missing launcher with exact supplied scope", mutate: ownerless,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:binding"},
		{name: "missing launcher with exact supplied scope during claimed recheck", mutate: ownerless, runtimeFence: &main,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:binding"},
		{name: "claimed runtime differs from ownerless binding", mutate: ownerless,
			runtimeFence: &core.ProcessIncarnation{PID: runtimePID, StartIdentity: "other"},
			wantQueries:  []string{"endpoint", "resume"}},
		{name: "supplied scope with missing launcher precedes session and selection", mutate: func(f *agyDigestSnapshotFixture, scope *core.HookCaptureLaunch) {
			ownerless(f, scope)
			setStoredSession(f, new("other-session"))
			f.resume.Selected = nil
		}, wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:binding"},
		{name: "supplied scope with missing launcher preserves probe error", mutate: ownerless,
			ancestryError: errors.New("private ancestry probe failed"),
			wantQueries:   []string{"endpoint", "resume"}, processQueries: 1, wantRefusal: "launch:caller:process"},
		{name: "supplied scope with missing launcher preserves probe deadline", mutate: ownerless, expireDuringAncestryProbe: true,
			ancestryError: errors.New("private ancestry probe failed"),
			wantQueries:   []string{"endpoint", "resume"}, processQueries: 1, wantRefusal: "launch:deadline"},
		{name: "supplied scope with missing launcher and unproved caller reports caller process failure", mutate: ownerless, noAncestry: true,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 1, wantRefusal: "launch:caller:process"},
		{name: "supplied scope with missing launcher and changed caller stays quiet", mutate: ownerless, changedRuntime: true,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 2},
		{name: "supplied scope with missing launcher and wrong marker stays quiet", mutate: ownerless, markerBinding: otherID,
			wantQueries: []string{"endpoint", "resume"}},
		{name: "malformed supplied scope with missing launcher stays quiet", mutate: func(f *agyDigestSnapshotFixture, scope *core.HookCaptureLaunch) {
			ownerless(f, scope)
			scope.OwnerPID = 0
		}, wantQueries: []string{"endpoint", "resume"}},
		{name: "conflicting supplied scope with missing launcher stays quiet", mutate: func(f *agyDigestSnapshotFixture, scope *core.HookCaptureLaunch) {
			ownerless(f, scope)
			scope.BindingID = otherID
		}, wantQueries: []string{"endpoint", "resume"}},
		{name: "supplied scope with missing launcher during capture stays quiet", mutate: ownerless, captureOnly: true,
			wantQueries: []string{"endpoint", "resume"}},
		{name: "supplied scope with missing launcher while awaiting stays quiet", mutate: ownerless, awaiting: true,
			wantQueries: []string{"endpoint", "resume"}},
		{name: "missing launcher with claimed runtime stays quiet", mutate: ownerless, discoverLaunch: true, runtimeFence: &main,
			wantQueries: []string{"endpoint", "resume"}},
		{name: "missing launcher during capture stays quiet", mutate: ownerless, discoverLaunch: true, captureOnly: true,
			wantQueries: []string{"endpoint", "resume"}},
		{name: "missing launcher while awaiting stays quiet", mutate: ownerless, discoverLaunch: true, awaiting: true,
			wantQueries: []string{"endpoint", "resume"}},
		{name: "missing launcher on plain binding stays quiet", discoverLaunch: true,
			mutate: func(f *agyDigestSnapshotFixture, scope *core.HookCaptureLaunch) {
				ownerless(f, scope)
				f.binding.Session.PlainProgram = new("sh")
				f.resume.PriorBinding.Session.PlainProgram = new("sh")
			}, wantQueries: []string{"endpoint", "resume"}},
		{name: "endpoint row moved", mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) { f.binding.PaneID = "%4" },
			wantQueries: []string{"endpoint"}},
		{name: "remembered binding differs", mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
			f.resume.PriorBinding.Session.Runtime = &core.ProcessIncarnation{PID: runtimePID, StartIdentity: "old"}
		}, wantQueries: []string{"endpoint", "resume"}},
		{name: "different remembered driver", mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
			f.resume.Selected.Driver = core.DriverCodex
		}, wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:remembered"},
		{name: "different remembered session during claimed recheck", runtimeFence: &main,
			mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
				f.resume.Selected.ProviderSession = "old"
			}, wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:remembered"},
		{name: "missing remembered selection", mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
			f.resume.Selected = nil
		}, wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:remembered"},
		{name: "live runtime mismatch precedes remembered mismatch", changedRuntime: true,
			mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
				f.resume.Selected = nil
			}, wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:session"},
		{name: "unproved caller with missing selection reports caller process failure", noAncestry: true,
			mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
				f.resume.Selected = nil
			}, wantQueries: []string{"endpoint", "resume"}, processQueries: 1, wantRefusal: "launch:caller:process"},
		{name: "capture-only missing selection refuses before process proof", captureOnly: true,
			mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
				f.resume.Selected = nil
			}, wantQueries: []string{"endpoint", "resume"}},
		{name: "different supplied identity", mutate: func(_ *agyDigestSnapshotFixture, scope *core.HookCaptureLaunch) {
			scope.IdentityID = otherID
		}, wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:binding"},
		{name: "different supplied binding during claimed recheck", runtimeFence: &main,
			mutate: func(_ *agyDigestSnapshotFixture, scope *core.HookCaptureLaunch) {
				scope.BindingID = otherID
			}, wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:binding"},
		{name: "different supplied owner", mutate: differentOwner,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:binding"},
		{name: "proved scope mismatch precedes session mismatch", mutate: differentOwner, changedRuntime: true,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:binding"},
		{name: "probe error precedes scope mismatch", mutate: differentOwner, ancestryError: errors.New("private ancestry probe failed"),
			wantQueries: []string{"endpoint", "resume"}, processQueries: 1, wantRefusal: "launch:caller:process"},
		{name: "unproved caller with different scope reports caller process failure", mutate: differentOwner, noAncestry: true,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 1, wantRefusal: "launch:caller:process"},
		{name: "capture-only refuses different scope before process proof", mutate: differentOwner, captureOnly: true,
			wantQueries: []string{"endpoint", "resume"}},
		{name: "awaiting different owner scope after caller proof", mutate: differentOwner, awaiting: true,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:binding"},
		{name: "awaiting different binding scope during claimed recheck", awaiting: true, runtimeFence: &main,
			mutate: func(_ *agyDigestSnapshotFixture, scope *core.HookCaptureLaunch) {
				scope.BindingID = otherID
			}, wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:binding"},
		{name: "awaiting different identity scope after caller proof", awaiting: true,
			mutate: func(_ *agyDigestSnapshotFixture, scope *core.HookCaptureLaunch) {
				scope.IdentityID = otherID
			}, wantQueries: []string{"endpoint", "resume"}, processQueries: 2, wantRefusal: "launch:binding"},
		{name: "awaiting different scope with missing caller reports caller process failure", mutate: differentOwner, awaiting: true, noAncestry: true,
			wantQueries: []string{"endpoint", "resume"}, processQueries: 1, wantRefusal: "launch:caller:process"},
		{name: "awaiting different scope preserves process error", mutate: differentOwner, awaiting: true,
			ancestryError: errors.New("private ancestry probe failed"), wantQueries: []string{"endpoint", "resume"},
			processQueries: 1, wantRefusal: "launch:caller:process"},
		{name: "awaiting different scope with stale marker stays quiet", mutate: differentOwner, awaiting: true, wrongEndpoint: true,
			wantQueries: []string{"endpoint", "resume"}},
		{name: "awaiting different scope with missing pane start stays quiet", mutate: differentOwner, awaiting: true, missingPaneStart: true,
			wantQueries: []string{"endpoint", "resume"}},
		{name: "awaiting different scope with pane runtime stays quiet", awaiting: true,
			mutate: func(f *agyDigestSnapshotFixture, scope *core.HookCaptureLaunch) {
				differentOwner(f, scope)
				paneRuntime := core.ProcessIncarnation{PID: panePID, StartIdentity: token}
				f.binding.Session.Runtime = &paneRuntime
				f.resume.PriorBinding.Session.Runtime = &paneRuntime
			}, wantQueries: []string{"endpoint", "resume"}},
		{name: "awaiting malformed supplied scope stays quiet", awaiting: true,
			mutate: func(_ *agyDigestSnapshotFixture, scope *core.HookCaptureLaunch) {
				scope.OwnerStart = "invalid"
			}, wantQueries: []string{"endpoint", "resume"}},
		{name: "malformed supplied scope stays quiet", mutate: func(_ *agyDigestSnapshotFixture, scope *core.HookCaptureLaunch) {
			scope.OwnerStart = "invalid"
		}, wantQueries: []string{"endpoint", "resume"}},
		{name: "claimed runtime drift", runtimeFence: &core.ProcessIncarnation{PID: runtimePID, StartIdentity: "claimed-start"},
			mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
				for _, b := range []*core.Binding{f.binding, f.resume.PriorBinding} {
					b.Session.RuntimeState, b.Session.LastTransition = "unknown", new("ended")
				}
			}, wantQueries: []string{"endpoint", "resume"}},
		{name: "failed snapshot close", mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
			f.closeErr = errors.New("fixture snapshot close failed")
		}, wantQueries: []string{"endpoint", "resume"}, wantRefusal: "launch:caller:storage"},
		{name: "busy snapshot during claimed recheck", runtimeFence: &main,
			mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
				f.closeErr = &storage.BusyError{}
			}, wantQueries: []string{"endpoint", "resume"}, wantRefusal: "launch:caller:storage_busy"},
		{name: "busy snapshot after deadline", expiredSnapshot: true,
			mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
				f.closeErr = &storage.BusyError{}
			}, wantQueries: []string{"endpoint", "resume"}, wantRefusal: "launch:deadline"},
		{name: "capture-only keeps snapshot error unclassified", captureOnly: true,
			mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
				f.closeErr = &storage.BusyError{}
			}, wantQueries: []string{"endpoint", "resume"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current, byIdentity, scope := binding, binding, launch
			if tc.nonRunningState != "" {
				current.Session.RuntimeState = tc.nonRunningState
				byIdentity.Session.RuntimeState = tc.nonRunningState
			}
			if tc.awaiting {
				current.Session.RuntimeState = "unknown"
				current.Session.ProviderSessionID = nil
				current.Session.LastTransition = new("ended")
				byIdentity.Session = current.Session
			}
			// Distinct allocated fields from the two reads must compare by value.
			byIdentity.Session.Runtime, byIdentity.Session.LaunchOwner = new(main), new(owner)
			f := &agyDigestSnapshotFixture{binding: &current, endpoint: binding.EndpointKey(),
				resume: &core.ResumeSnapshot{Identity: identity, PriorBinding: &byIdentity,
					Selected: &core.ResumeSession{Driver: "agy", ProviderSession: session}}}
			if tc.mutate != nil {
				tc.mutate(f, &scope)
			}
			endpointProbe := probe
			endpointProbe.Panes = slices.Clone(probe.Panes)
			if tc.markerBinding != "" {
				competingMarker := marker
				competingMarker.BindingID = tc.markerBinding
				endpointProbe.Panes[0].Marker = &competingMarker
			}
			if tc.wrongServer {
				endpointProbe.Server.ID = "different-server"
			}
			if tc.wrongEndpoint || tc.emptyMarker {
				endpointProbe.Panes[0].Marker = nil
				endpointProbe.Panes[0].MarkerEmpty = tc.emptyMarker
			}
			if tc.missingPaneStart {
				endpointProbe.Panes[0].Incarnation = nil
			}
			observedPID := runtimePID
			if tc.differentRuntimePID {
				observedPID = 90000005
			}
			queries := 0
			ctx := &agyDigestProbeDeadline{Context: t.Context(), deadline: time.Now().Add(time.Minute)}
			if tc.expiredSnapshot {
				ctx.deadline = time.Now().Add(-time.Second)
			}
			runner := digestWorkerRun(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				if f.inRead || queries >= tc.processQueries {
					t.Fatalf("host proof ran inside a read or after refused storage: %v", spec.Args)
				}
				queries++
				if slices.Equal(spec.Args, []string{"-A", "-o", "pid=,ppid=,comm="}) {
					if tc.expireDuringAncestryProbe {
						ctx.deadline = time.Now().Add(-time.Second)
					}
					if tc.ancestryError != nil || tc.noAncestry {
						return ports.Bounded{}, tc.ancestryError
					}
					return ports.Bounded{ExitCode: tc.ancestryExit, Stdout: fmt.Appendf(nil, "%d %d tmt-go\n%d %d agy\n%d 1 sh\n",
						os.Getpid(), observedPID, observedPID, panePID, panePID)}, nil
				}
				if len(spec.Args) == 6 && queries == 2 && spec.Args[1] == fmt.Sprint(observedPID) {
					if tc.expireDuringRuntimeProbe {
						ctx.deadline = time.Now().Add(-time.Second)
					}
					if tc.changedRuntime {
						return ports.Bounded{Stdout: []byte("Mon Jan 1 00:00:01 2024 S\n")}, nil
					}
					state := tc.callerState
					if state == "" {
						state = "S"
					}
					return ports.Bounded{Stdout: []byte(start + " " + state + "\n")}, nil
				}
				if len(spec.Args) == 6 && queries == 3 && spec.Args[1] == fmt.Sprint(ownerPID) {
					if tc.expireDuringOwnerProbe {
						ctx.deadline = time.Now().Add(-time.Second)
					}
					return ports.Bounded{Stdout: []byte(tc.ownerOutput)}, tc.ownerError
				}
				t.Fatalf("unexpected process probe %v", spec.Args)
				return ports.Bounded{}, nil
			})
			supplied := &scope
			if tc.discoverLaunch {
				supplied = nil
			}
			bindingBefore := current
			got, err := proveAgyDigestLaunch(ctx, f, f.endpoint, endpointProbe, session, supplied, tc.runtimeFence, !tc.captureOnly, runner)
			var wantErr error = f.closeErr
			if tc.captureOnly && tc.ancestryError != nil {
				wantErr = tc.ancestryError
				if err != tc.ancestryError {
					t.Fatalf("capture-only error=%v, want original %v", err, tc.ancestryError)
				}
			}
			if tc.wantRefusal != "" {
				wantErr = tc.wantRefusal
			}
			if !errors.Is(err, wantErr) || f.reads != 1 || !slices.Equal(f.queries, tc.wantQueries) ||
				(got != nil) != tc.wantProof || queries != tc.processQueries {
				t.Fatalf("admission = %+v, %v, snapshots = %d, queries = %v, process queries=%d (want %d)",
					got, err, f.reads, f.queries, queries, tc.processQueries)
			}
			if tc.wantRefusal != "" {
				var stderr strings.Builder
				if reportDigestWorkerFailure(&stderr, err) != 1 || stderr.String() != string(tc.wantRefusal) {
					t.Fatalf("worker refusal=%q, want %q", &stderr, tc.wantRefusal)
				}
			}
			if tc.wantContinuation {
				input := f.continuation
				if f.writes != 1 || input == nil || input.Owner != owner || input.Runtime != main || input.Session != session ||
					!reflect.DeepEqual(input.Target.Binding, bindingBefore) {
					t.Fatalf("continuation writes=%d, input=%+v", f.writes, input)
				}
				if !reflect.DeepEqual(f.binding, &bindingBefore) {
					t.Fatalf("refused continuation changed the binding: %+v", f.binding)
				}
			} else if f.writes != 0 || f.continuation != nil {
				t.Fatalf("non-continuation wrote %d times: %+v", f.writes, f.continuation)
			}
			if tc.runtimeFence != nil {
				batch := core.DigestChecklist{IdentityID: identity.ID, ID: "claimed", AttemptToken: "exact", State: core.DigestStateClaimed}
				claims := &claudeDigestFixture{policy: core.DigestPolicyView{IdentityID: identity.ID, ActiveChecklist: &batch}}
				_, err := publishProviderStopDigest(t.Context(), claims, digest.ClaimedChecklist{Batch: batch, Text: "held"},
					agy.EncodeDigestTurn, func(context.Context) bool { return got != nil }, nil,
					func(context.Context, []byte) (int, error) {
						t.Fatal("drifted runtime wrote the handoff")
						return 0, nil
					},
					func() uint64 { return 10 })
				want := core.DigestSettlement{IdentityID: identity.ID, ChecklistID: batch.ID,
					AttemptToken: batch.AttemptToken, Outcome: core.DigestStateDefinitelyUnsent, NowMs: 10}
				if err != nil || !slices.Equal(claims.settled, []core.DigestSettlement{want}) {
					t.Fatalf("unverified Agy handoff settlement = %+v, %v", claims.settled, err)
				}
			}
			if tc.wantProof && (queries != 3 || got.launch != launch || got.runtime != main || got.selection != "exact-selection" || !reflect.DeepEqual(got.binding, binding)) {
				t.Fatalf("proved evidence = %+v after %d queries", got, queries)
			}
		})
	}
}

func TestAgyDigestPostContinuationRefusalPrecedence(t *testing.T) {
	const session = "proved-session"
	owner := core.ProcessIncarnation{PID: 41, StartIdentity: "ps-v1:Mon Jan 1 00:00:00 2024"}
	main := core.ProcessIncarnation{PID: 42, StartIdentity: "main-start"}
	identity := core.Identity{ID: "identity", Name: "Worker", CanonicalName: "worker"}
	expected := core.Binding{
		ID: "binding", IdentityID: identity.ID, PaneID: "%3", PanePID: 43, PaneIncarnation: new("pane-start"),
		Server: core.ServerEvidence{Host: "tmux", ID: "server", Socket: "/tmp/fixture.sock", PID: 44, StartTime: "server-start"},
		Session: core.BindingSessionState{
			RuntimeState: "running", LaunchOwner: &owner, Runtime: &main, ProviderSessionID: new(session),
		},
	}
	launch := core.HookCaptureLaunch{BindingID: expected.ID, IdentityID: identity.ID, OwnerPID: owner.PID, OwnerStart: owner.StartIdentity}
	for _, tc := range []struct {
		name      string
		mutate    func(*agyDigestSnapshotFixture, *core.EndpointProbe)
		want      hookDigestRefusal
		proved    bool
		ownerGone bool
	}{
		{name: "exact", proved: true},
		{name: "exact snapshot with exited owner", ownerGone: true, want: "launch:owner_not_live"},
		{name: "missing binding", mutate: func(f *agyDigestSnapshotFixture, _ *core.EndpointProbe) {
			f.binding = nil
		}, want: "launch:binding"},
		{name: "binding before session and remembered", mutate: func(f *agyDigestSnapshotFixture, _ *core.EndpointProbe) {
			f.binding.Session.LaunchOwner = nil
			f.binding.Session.Runtime = nil
			f.resume.Selected = nil
		}, want: "launch:binding"},
		{name: "binding coordinate changed", mutate: func(f *agyDigestSnapshotFixture, _ *core.EndpointProbe) {
			f.binding.ID = "replacement"
		}, want: "launch:binding"},
		{name: "binding no longer running", mutate: func(f *agyDigestSnapshotFixture, _ *core.EndpointProbe) {
			f.binding.Session.RuntimeState = "ended"
		}, want: "launch:binding"},
		{name: "runtime before remembered", mutate: func(f *agyDigestSnapshotFixture, _ *core.EndpointProbe) {
			f.binding.Session.Runtime = new(core.ProcessIncarnation{PID: main.PID, StartIdentity: "reused"})
			f.resume.Selected = nil
		}, want: "launch:session"},
		{name: "different provider session", mutate: func(f *agyDigestSnapshotFixture, _ *core.EndpointProbe) {
			f.binding.Session.ProviderSessionID = new("replacement-session")
		}, want: "launch:session"},
		{name: "remembered before endpoint", mutate: func(f *agyDigestSnapshotFixture, probe *core.EndpointProbe) {
			f.resume.Selected = nil
			probe.Panes[0].Marker = nil
		}, want: "launch:remembered"},
		{name: "different remembered driver", mutate: func(f *agyDigestSnapshotFixture, _ *core.EndpointProbe) {
			f.resume.Selected.Driver = core.DriverCodex
		}, want: "launch:remembered"},
		{name: "endpoint marker gone", mutate: func(_ *agyDigestSnapshotFixture, probe *core.EndpointProbe) {
			probe.Panes[0].Marker = nil
		}, want: "launch:endpoint"},
		{name: "unknown endpoint", mutate: func(_ *agyDigestSnapshotFixture, probe *core.EndpointProbe) {
			probe.Server.ID = "unknown-server"
		}},
		{name: "unrelated binding drift", mutate: func(f *agyDigestSnapshotFixture, _ *core.EndpointProbe) {
			f.binding.Session.LastTransition = new("different")
		}},
		{name: "unpaired snapshot", mutate: func(f *agyDigestSnapshotFixture, _ *core.EndpointProbe) {
			old := *f.binding
			old.Session.Runtime = nil
			f.resume.PriorBinding = &old
		}},
		{name: "read error wins over missing", mutate: func(f *agyDigestSnapshotFixture, _ *core.EndpointProbe) {
			f.binding = nil
			f.closeErr = &storage.BusyError{}
		}, want: "launch:continuation:read:busy"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := expected
			f := &agyDigestSnapshotFixture{binding: &current, endpoint: expected.EndpointKey(),
				resume: &core.ResumeSnapshot{Identity: identity, PriorBinding: &current,
					Selected: &core.ResumeSession{Driver: core.DriverAgy, ProviderSession: session}}}
			marker := expected.Marker(identity)
			probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: expected.Server,
				Panes: []core.PaneObservation{{ID: expected.PaneID, PID: expected.PanePID, Incarnation: expected.PaneIncarnation, Marker: &marker}}}
			if tc.mutate != nil {
				tc.mutate(f, &probe)
			}
			ownerProbes := 0
			got, err := finishAgyDigestContinuation(t.Context(), f, f.endpoint, probe, launch, owner, main, session, expected,
				func(_ context.Context, pid int) (runtime.Observation, error) {
					ownerProbes++
					if f.inRead || pid != int(owner.PID) {
						t.Fatalf("owner checked in snapshot=%t or wrong pid=%d", f.inRead, pid)
					}
					if tc.ownerGone {
						return runtime.Observation{State: runtime.Gone}, nil
					}
					return runtime.Observation{State: runtime.Alive, Incarnation: runtime.Incarnation{
						PID: pid, Start: owner.StartIdentity,
					}}, nil
				})
			wantProbes := 0
			if tc.proved || tc.ownerGone {
				wantProbes = 1
			}
			if f.reads != 1 || f.inRead || ownerProbes != wantProbes {
				t.Fatalf("snapshot reads=%d, still open=%t, owner probes=%d, want %d", f.reads, f.inRead, ownerProbes, wantProbes)
			}
			if tc.proved {
				if err != nil || got == nil || got.launch != launch || got.runtime != main ||
					got.selection != "exact-selection" || !reflect.DeepEqual(got.binding, expected) {
					t.Fatalf("admitted evidence=%+v, err=%v", got, err)
				}
				return
			}
			if got != nil {
				t.Fatalf("refused snapshot returned handoff evidence: %+v", got)
			}
			if tc.want == "" {
				if err != nil {
					t.Fatalf("ambiguous evidence was named: %v", err)
				}
				return
			}
			var stderr strings.Builder
			if err != tc.want || reportDigestWorkerFailure(&stderr, err) != 1 || stderr.String() != string(tc.want) ||
				digestRefusalFromWorker([]byte(stderr.String())) != tc.want {
				t.Fatalf("worker refusal=%q (%v), want %q", stderr.String(), err, tc.want)
			}
		})
	}
}

func TestAgyDigestOwnerRefusals(t *testing.T) {
	const oldStart = "ps-v1:Mon Jan 1 00:00:00 2024"
	const newStart = "ps-v1:Mon Jan 1 00:00:01 2024"
	owner := core.ProcessIncarnation{PID: 41, StartIdentity: oldStart}
	exact := runtime.Incarnation{PID: int(owner.PID), Start: oldStart}
	reused := runtime.Incarnation{PID: int(owner.PID), Start: newStart}
	for _, tc := range []struct {
		name        string
		observation runtime.Observation
		probeErr    error
		expired     bool
		want        hookDigestRefusal
	}{
		{name: "exact live", observation: runtime.Observation{State: runtime.Alive, Incarnation: exact}},
		{name: "live reuse", observation: runtime.Observation{State: runtime.Alive, Incarnation: reused}, want: "launch:owner"},
		{name: "gone", observation: runtime.Observation{State: runtime.Gone}, want: "launch:owner_not_live"},
		{name: "stopped", observation: runtime.Observation{State: runtime.Suspended, Incarnation: exact}, want: "launch:owner_not_live"},
		{name: "zombie", observation: runtime.Observation{State: runtime.UnreapedZombie, Incarnation: exact}, want: "launch:owner_not_live"},
		{name: "unknown", want: "launch:owner_probe"},
		{name: "failed probe", probeErr: errors.New("private probe failed"), want: "launch:owner_probe"},
		{name: "expired failed probe", expired: true, probeErr: context.DeadlineExceeded, want: "launch:deadline"},
		{name: "expired unknown", expired: true, want: "launch:deadline"},
		{name: "expired live", expired: true, observation: runtime.Observation{State: runtime.Alive, Incarnation: exact}, want: "launch:deadline"},
		{name: "expired reuse", expired: true, observation: runtime.Observation{State: runtime.Alive, Incarnation: reused}, want: "launch:owner"},
		{name: "wrong live PID", observation: runtime.Observation{State: runtime.Alive, Incarnation: runtime.Incarnation{PID: 43, Start: oldStart}}, want: "launch:owner_probe"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			if tc.expired {
				expired, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
				defer cancel()
				ctx = expired
			}
			calls := 0
			err := checkAgyDigestOwner(ctx, owner, func(observedCtx context.Context, pid int) (runtime.Observation, error) {
				calls++
				if pid != int(owner.PID) || observedCtx != ctx {
					t.Fatal("owner check changed the recorded PID or callback budget")
				}
				return tc.observation, tc.probeErr
			})
			if calls != 1 {
				t.Fatalf("owner probes=%d, want 1", calls)
			}
			if tc.want == "" {
				if err != nil {
					t.Fatalf("exact owner refused: %v", err)
				}
				return
			}
			var stderr strings.Builder
			if err != tc.want || reportDigestWorkerFailure(&stderr, err) != 1 || stderr.String() != string(tc.want) {
				t.Fatalf("owner refusal=%v stderr=%q, want %q", err, &stderr, tc.want)
			}
		})
	}
}

func TestAgyDigestContinuationFailureTokens(t *testing.T) {
	for _, tc := range []struct {
		stage string
		err   error
		want  hookDigestRefusal
	}{
		{"write", errors.New("private failure"), "launch:continuation:write:error"},
		{"read", &storage.BusyError{}, "launch:continuation:read:busy"},
		{"write", errHookCommitBudget, "launch:deadline"},
	} {
		if got := digestContinuationFailure(t.Context(), tc.stage, tc.err); got != tc.want ||
			digestRefusalFromWorker([]byte(got)) != tc.want {
			t.Fatalf("continuation %s refusal = %q, want %q", tc.stage, got, tc.want)
		}
	}
}

func TestAgyStopCapturePreparationUsesExactProvedLaunch(t *testing.T) {
	const token = "ps-v1:Mon Jan 1 00:00:00 2024"
	const session = "exact-session"
	const observedAt = 77
	owner := core.ProcessIncarnation{PID: 41, StartIdentity: token}
	main := core.ProcessIncarnation{PID: 42, StartIdentity: token}
	binding := core.Binding{ID: "binding", IdentityID: "identity", Session: core.BindingSessionState{
		RuntimeState: "running", Runtime: &main, LaunchOwner: &owner, ProviderSessionID: new(session),
	}}
	proved := agyDigestLaunchEvidence{binding: binding, runtime: main, selection: "exact-selection", launch: core.HookCaptureLaunch{
		IdentityID: binding.IdentityID, BindingID: binding.ID, OwnerPID: owner.PID, OwnerStart: owner.StartIdentity,
	}}
	stop, ok := agy.DecodeStopCapture([]byte(`{"conversationId":"exact-session","fullyIdle":true,"finalModelOutput":"Done!","transcriptPath":"must-not-open"}`))
	if !ok {
		t.Fatal("invalid private Stop fixture")
	}
	for _, tc := range []struct {
		name   string
		update func(*agyDigestLaunchEvidence, *agy.StopCapture)
		host   string
		want   bool
	}{
		{name: "exact tmux", host: "tmux", want: true},
		{name: "exact PTY", host: "pty", want: true},
		{name: "external keeps owner only in expected binding", host: "herdr", want: true},
		{name: "continued", update: func(_ *agyDigestLaunchEvidence, s *agy.StopCapture) { s.Continuation = true }, want: true},
		{name: "interrupted drops final", update: func(_ *agyDigestLaunchEvidence, s *agy.StopCapture) { s.Interrupted = true }, want: true},
		{name: "missing selection", update: func(e *agyDigestLaunchEvidence, _ *agy.StopCapture) { e.selection = "" }},
		{name: "wrong session", update: func(_ *agyDigestLaunchEvidence, s *agy.StopCapture) { s.Session = "other" }},
		{name: "wrong identity", update: func(e *agyDigestLaunchEvidence, _ *agy.StopCapture) { e.launch.IdentityID = "other" }},
		{name: "wrong binding", update: func(e *agyDigestLaunchEvidence, _ *agy.StopCapture) { e.launch.BindingID = "other" }},
		{name: "wrong owner start", update: func(e *agyDigestLaunchEvidence, _ *agy.StopCapture) { e.launch.OwnerStart = "old" }},
		{name: "wrong runtime", update: func(e *agyDigestLaunchEvidence, _ *agy.StopCapture) { e.runtime.PID++ }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			evidence, decoded := proved, stop
			evidence.binding.Server.Host = "tmux"
			if tc.host != "" {
				evidence.binding.Server.Host = tc.host
			}
			if tc.update != nil {
				tc.update(&evidence, &decoded)
			}
			event := &core.HookCaptureEvent{ID: "prepared-event"}
			store := &hookCaptureFixture{event: event}
			got, err := prepareAgyStopCapture(t.Context(), store, &evidence, decoded, observedAt)
			if !tc.want {
				if err != nil || got != nil || store.input.Expected.ID != "" || store.commit != nil {
					t.Fatalf("refused preparation = %+v, %v, store = %+v", got, err, store)
				}
				return
			}
			want := ports.HookCapturePreparation{Expected: evidence.binding, Owner: owner, Runtime: main, Driver: "agy",
				CaptureSelectionFingerprint: "exact-selection",
				ProviderSession:             session, Final: stop.Final, ObservedAtMs: observedAt,
				Interrupted: decoded.Interrupted, Continuation: decoded.Continuation}
			if tc.host == "herdr" {
				want.Owner = core.ProcessIncarnation{}
			}
			if decoded.Interrupted {
				want.Final = nil
			}
			if err != nil || got != event || !reflect.DeepEqual(store.input, want) || store.commit != nil {
				t.Fatalf("preparation = %+v, %v, input = %+v, want %+v", got, err, store.input, want)
			}
		})
	}
}

type agyBeforeDigestStore struct {
	hookCaptureFixture
	prepareErr error
	commitErr  error
}

func (f *agyBeforeDigestStore) PrepareHookCapture(ctx context.Context, input ports.HookCapturePreparation) (*core.HookCaptureEvent, error) {
	event, _ := f.hookCaptureFixture.PrepareHookCapture(ctx, input)
	return event, f.prepareErr
}

func (f *agyBeforeDigestStore) CommitCapture(ctx context.Context, event core.HookCaptureEvent) (core.HookCaptureReceipt, error) {
	receipt, _ := f.hookCaptureFixture.CommitCapture(ctx, event)
	return receipt, f.commitErr
}

// Mirrors native capture_before_digest: no installed observer and no
// applicable preparation are ordinary skips. Only failure to publish an
// actual event prevents Digest.
func TestAgyBeforeDigestCaptureRequiresSetupAndPreservesPreparedEvent(t *testing.T) {
	const token = "ps-v1:Mon Jan 1 00:00:00 2024"
	const session = "exact-session"
	const ownedSetup = `{"tmt":{"Stop":[{"type":"command","command":"'/private/fixture/tmt' __hook agy","timeout":3}]}}`
	const otherSetup = `{"tmt":{"Stop":[{"type":"command","command":"'/private/fixture/tmt' __hook agy","timeout":99}]}}`
	for _, tc := range []struct {
		name, setup                        string
		queueMode                          string
		admitted                           core.HookCaptureOutcome
		prepareErr, commitErr              error
		wantPrepare, wantDirect, wantQueue bool
		wantErr                            hookDigestRefusal
	}{
		{name: "absent setup"},
		{name: "unowned setup", setup: otherSetup},
		{name: "no applicable preparation", setup: ownedSetup, wantPrepare: true},
		{name: "preparation unavailable", setup: ownedSetup, wantPrepare: true, prepareErr: errors.New("private read error")},
		{name: "queued committed event", setup: ownedSetup, queueMode: "present",
			admitted: core.HookCaptureCommitted, wantPrepare: true, wantQueue: true},
		{name: "queued non-capture outcome", setup: ownedSetup, queueMode: "present",
			admitted: core.HookCaptureNotApplicable, wantPrepare: true, wantQueue: true},
		{name: "missing queue uses the exact event directly", setup: ownedSetup,
			admitted: core.HookCaptureCommitted, wantPrepare: true, wantDirect: true},
		{name: "failed direct capture blocks Digest", setup: ownedSetup, commitErr: errors.New("private commit error"),
			admitted: core.HookCaptureCommitted, wantPrepare: true, wantDirect: true, wantErr: "capture_failed"},
		{name: "unknown append never falls back", setup: ownedSetup, queueMode: "unknown",
			admitted: core.HookCaptureCommitted, wantPrepare: true, wantErr: "capture_failed"},
		{name: "other publication refusal never falls back", setup: ownedSetup, queueMode: "invalid",
			admitted: core.HookCaptureCommitted, wantPrepare: true, wantErr: "capture_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeHome := t.TempDir()
			t.Setenv("HOME", fakeHome)
			if tc.setup != "" {
				path := filepath.Join(fakeHome, ".gemini", "config", "hooks.json")
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(tc.setup), 0600); err != nil {
					t.Fatal(err)
				}
			}
			root := home.Root{Dir: filepath.Join(t.TempDir(), "state")}
			if err := os.Mkdir(root.Dir, 0700); err != nil {
				t.Fatal(err)
			}
			root.Database = filepath.Join(root.Dir, home.DatabaseName)
			var queue *storage.HookQueue
			switch tc.queueMode {
			case "present", "unknown":
				root, queue = hookFlushFixture(t)
				if tc.queueMode == "unknown" {
					db, err := sql.Open("sqlite", filepath.Join(root.Dir, "hook-writes.db"))
					if err != nil {
						t.Fatal(err)
					}
					defer db.Close()
					if _, err := db.ExecContext(t.Context(), `CREATE TRIGGER refuse_agy_capture BEFORE INSERT ON hook_writes
						BEGIN SELECT RAISE(ABORT, 'private fixture refusal'); END`); err != nil {
						t.Fatal(err)
					}
					if err := os.Rename(root.Database, root.Database+".fixture-backup"); err != nil {
						t.Fatal(err)
					}
				}
			case "invalid":
				root.Database = filepath.Join(root.Dir, "wrong-database")
			}
			event := hookFlushTestEvent()
			event.Capture.Provider, event.Capture.Session, event.Capture.Start, event.Capture.PID = "agy", session, token, 42
			event.Capture.Admitted = tc.admitted
			id, bindingID := event.Capture.Identity, event.Capture.Binding
			owner := core.ProcessIncarnation{PID: 41, StartIdentity: token}
			main := core.ProcessIncarnation{PID: 42, StartIdentity: token}
			proof := &agyDigestLaunchEvidence{
				launch: core.HookCaptureLaunch{IdentityID: id, BindingID: bindingID, OwnerPID: owner.PID, OwnerStart: token},
				binding: core.Binding{ID: bindingID, IdentityID: id, Session: core.BindingSessionState{
					RuntimeState: "running", Runtime: &main, LaunchOwner: &owner, ProviderSessionID: new(session),
				}},
				runtime: main, selection: "exact-selection",
			}
			fake := &agyBeforeDigestStore{prepareErr: tc.prepareErr, commitErr: tc.commitErr}
			if tc.admitted != "" {
				fake.event = &event
			}
			stop := agy.StopCapture{Session: session, Transcript: new("must-not-open.jsonl")}
			if tc.wantQueue && tc.admitted == core.HookCaptureCommitted {
				// BeforeDigest runs first. No receipt, no empty settlement, and
				// the following Stop can still publish its actual reply.
				if err := (application{}).captureAgyBeforeDigest(t.Context(), root, fake, proof, stop, 76); err != nil {
					t.Fatal(err)
				}
				if entry, err := queue.Next(t.Context()); err != nil || entry != nil || fake.commit != nil || fake.input.Expected.ID == "" {
					t.Fatalf("early empty capture: %+v %v", entry, err)
				}
			}
			stop.Final = &core.HookFinalText{Text: "answer", OriginalBytes: 6}
			event.Capture.Response = stop.Final
			err := (application{}).captureAgyBeforeDigest(t.Context(), root, fake, proof, stop, 77)
			var wantErr error
			if tc.wantErr != "" {
				wantErr = tc.wantErr
			}
			if !errors.Is(err, wantErr) || (fake.input.Expected.ID != "") != tc.wantPrepare ||
				(fake.commit != nil) != tc.wantDirect || fake.input.FollowUp != (core.HookCaptureFollowUp{}) {
				t.Fatalf("capture = %v, preparation = %+v, direct = %+v", err, fake.input, fake.commit)
			}
			if tc.wantDirect && !reflect.DeepEqual(*fake.commit, event) {
				t.Fatal("fallback changed the prepared event")
			}
			if tc.queueMode == "unknown" {
				if entry, err := queue.Next(t.Context()); err != nil || entry != nil {
					t.Fatalf("unknown append left event %+v, %v", entry, err)
				}
			}
			if tc.wantQueue {
				entry, err := queue.Next(t.Context())
				if err != nil || entry == nil || entry.Committed || !reflect.DeepEqual(entry.Event, event) {
					t.Fatalf("queued event = %+v, %v", entry, err)
				}
			}
		})
	}
}

func TestCommitAgyPromptWaitsWithinHookReserve(t *testing.T) {
	ctx, cancel := context.WithDeadline(t.Context(), hookWorkDeadline(time.Now(), false))
	defer cancel()
	root, _ := hookFlushFixture(t)
	store, err := openExistingHookStore(ctx, root)
	if err != nil || store == nil {
		t.Fatalf("open capture store: %v", err)
	}
	defer store.Close()

	const (
		identityID = core.IdentityID("44444444-4444-4444-8444-444444444444")
		bindingID  = core.BindingID("77777777-7777-4777-8777-777777777777")
		requestID  = core.RequestID("req_22222222-2222-4222-8222-222222222222")
		session    = "agy-fixture-session"
		token      = "ps-v1:Mon Jan  1 00:00:00 2026"
		prompt     = "Captured request route"
	)
	now := hookNowMs()
	owner := core.ProcessIncarnation{PID: 41, StartIdentity: token}
	proc := core.ProcessIncarnation{PID: 42, StartIdentity: token}
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	defer db.Close()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO identities(id,name,canonical_name,lifetime,created_at,updated_at) VALUES(?,'Member','member','saved',?,?)`, identityID, now, now)
	exec(`INSERT INTO bindings(id,identity_id,transport,pane_id,server_id,socket_path,server_pid,server_start_time,
		pane_pid,pane_incarnation,bound_at,last_verified_at,runtime_state,runtime_pid,runtime_start_identity,
		launch_owner_pid,launch_owner_start_identity,observed_provider_session_id,last_transition)
		VALUES(?,?,'tmux','%1','11111111-1111-4111-8111-111111111111','/tmp/private',10,'s',11,?,?,'2100','running',?,?,?,?,?,'started')`,
		bindingID, identityID, token, now, proc.PID, proc.StartIdentity, owner.PID, owner.StartIdentity, session)
	exec(`INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,driver_state_version,driver_state)
		VALUES(?,'agy','agy','default',?,4,?)`, identityID, session,
		fmt.Sprintf(`{"activity":{"session":%q,"pid":%d,"start":%q,"state":"idle","sinceMs":%d,"lastActivityMs":%d}}`, session, proc.PID, proc.StartIdentity, now-10, now-10))
	exec(`INSERT INTO request_attempts(attempt_id,request_id,route_kind,recipient_identity_id,wait_active,status,inject_preamble,cadence_reserved,
		prepared_at_ms,expires_at_ms,retention_expires_at_ms,message_text,message_bytes,message_expires_at_ms,wake_state)
		VALUES('55555555-5555-4555-8555-555555555555',?,'inbox',?,1,'queued',0,0,?,?,?,?,?,?,'sent')`,
		requestID, identityID, now, now+60_000, now+60_000, prompt, len(prompt), now+60_000)
	exec(`INSERT INTO request_passthrough(request_id,delivered_at_ms,state,prompt_text,records_reply) VALUES(?,?,'pending',?,1)`,
		requestID, now, prompt)

	target, _, err := readAgyHookTarget(ctx, store, core.EndpointKey{Host: "tmux", ServerID: "11111111-1111-4111-8111-111111111111", PaneID: "%1"})
	if err != nil || target == nil {
		t.Fatalf("read agy hook target: %+v, %v", target, err)
	}

	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	// Hold past openExistingHookStore's 500 ms wait while staying inside the
	// 1.7 s hook commit window.
	time.AfterFunc(650*time.Millisecond, func() {
		_, err := conn.ExecContext(context.Background(), "ROLLBACK")
		done <- err
	})
	promptText := prompt
	admitted, err := commitAgyPrompt(ctx, root, store, *target, &owner, proc, agy.PreInvocation{
		Session: session, Invocation: 1, Prompt: &promptText,
	})
	if rollbackErr := <-done; rollbackErr != nil {
		t.Fatal(rollbackErr)
	}
	if err != nil || !admitted {
		t.Fatalf("commitAgyPrompt under 650 ms writer lock = %t, %v", admitted, err)
	}
	var state string
	if err := conn.QueryRowContext(ctx, "SELECT state FROM request_passthrough WHERE request_id=?", requestID).Scan(&state); err != nil || state != "bound" {
		t.Fatalf("request_passthrough state = %q, %v", state, err)
	}
}
