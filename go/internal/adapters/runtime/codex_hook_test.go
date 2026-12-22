//go:build darwin || linux

package runtime

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const codexHookSnapshot = "10 1 10 20 sh\n15 10 20 20 tmt-go\n20 15 20 20 codex\n30 20 20 20 sh\n40 30 20 20 tmt-go\n50 15 20 20 tmt-go"

func TestObserveCodexDigestHostUsesBoundedCallerChain(t *testing.T) {
	const chain = "40 35 tmt\n35 30 sh\n30 20 codex\n20 10 /private/tool dir/codex\n10 1 codex"
	const hidden = "never-print-this-argv"
	failure := errors.New("private process probe failure")
	type argvStep struct {
		pid    int
		stdout string
		exit   int
		err    error
	}
	for _, tc := range []struct {
		name, rows string
		argv       []argvStep
		want       CodexDigestHostEvidence
		readErr    error
		wantErr    bool
	}{
		{name: "first app-server overrides a nearer independent Codex",
			rows: chain, argv: []argvStep{{pid: 30, stdout: "/private/bin/codex --profile example"},
				{pid: 20, stdout: "/private/tool dir/codex --profile example app-server"}},
			want: CodexDigestHostEvidence{Kind: CodexDigestHostShared, PID: 20}},
		{name: "nearest independent Codex when all are independent",
			rows: chain, argv: []argvStep{{pid: 30, stdout: "/private/bin/codex exec"},
				{pid: 20, stdout: "/private/tool dir/codex exec"},
				{pid: 10, stdout: "codex --profile example"}},
			want: CodexDigestHostEvidence{Kind: CodexDigestHostIndependent, PID: 30}},
		{name: "first app-server stops the walk",
			rows: chain, argv: []argvStep{{pid: 30, stdout: "/private/bin/codex exec app-server"}},
			want: CodexDigestHostEvidence{Kind: CodexDigestHostShared, PID: 30}},
		{name: "no Codex in the caller chain", rows: "40 35 tmt\n35 1 sh\n30 35 codex\n1 0 codex"},
		{name: "missing ancestor", rows: "40 30 tmt", wantErr: true},
		{name: "ambiguous ancestor", rows: "40 30 tmt\n30 1 codex\n30 1 codex", wantErr: true},
		{name: "ancestry observation failed", readErr: failure, wantErr: true},
		{name: "argv observation failed", rows: chain, argv: []argvStep{{pid: 30, err: failure}}, wantErr: true},
		{name: "nonzero argv does not leak output", rows: chain,
			argv: []argvStep{{pid: 30, stdout: hidden, exit: 1}}, wantErr: true},
		{name: "contradictory argv is unavailable", rows: chain, argv: []argvStep{{pid: 30, stdout: hidden}}, wantErr: true},
		{name: "invalid UTF-8 is unavailable", rows: chain,
			argv: []argvStep{{pid: 30, stdout: "codex " + string([]byte{255})}}, wantErr: true},
		{name: "oversize argv is unavailable", rows: chain,
			argv: []argvStep{{pid: 30, stdout: "codex " + strings.Repeat(hidden, 16*1024/len(hidden)+1)}}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			deadline, _ := ctx.Deadline()
			calls := 0
			runner := codexHookProbeRunner(func(spec ports.ProcessSpec) (ports.Bounded, error) {
				calls++
				if spec.Timeout <= 0 || spec.Timeout > 2*time.Second || time.Until(deadline) > spec.Timeout {
					t.Fatalf("probe is outside the caller budget: %s", spec.Timeout)
				}
				if calls == 1 {
					if spec.MaxOut != ancestryLimit || !slices.Equal(spec.Args, []string{"-A", "-o", "pid=,ppid=,comm="}) {
						t.Fatalf("unexpected ancestry probe %v, cap %d", spec.Args, spec.MaxOut)
					}
					return ports.Bounded{Stdout: []byte(tc.rows)}, tc.readErr
				}
				if calls-2 >= len(tc.argv) {
					t.Fatalf("unexpected extra probe %v", spec.Args)
				}
				step := tc.argv[calls-2]
				if spec.MaxOut != 16*1024 || !slices.Equal(spec.Args, []string{"-o", "args=", "-p", strconv.Itoa(step.pid)}) {
					t.Fatalf("unexpected Codex argv probe %v, cap %d", spec.Args, spec.MaxOut)
				}
				return ports.Bounded{Stdout: []byte(step.stdout), ExitCode: step.exit}, step.err
			})
			got, err := (Observer{Process: runner}).ObserveCodexDigestHost(ctx, 40)
			if got != tc.want || (err != nil) != tc.wantErr || calls != len(tc.argv)+1 {
				t.Fatalf("host evidence = %+v, error %v, probes %d, want %+v, error %t, probes %d",
					got, err, calls, tc.want, tc.wantErr, len(tc.argv)+1)
			}
			if err != nil && strings.Contains(err.Error(), hidden) {
				t.Fatal("host observation error contains argv")
			}
		})
	}
}

func TestCodexDigestWorkerHostReuse(t *testing.T) {
	const pid = 20
	original := liveLink(10, 42, 100)
	reparented, replaced, stopped := original, original, original
	reparented.Parent = 1
	replaced.Micros++
	stopped.State = 'T'
	tickOriginal := tickLink(10, 42, 100, 42_000)
	tickForward, tickBackward, tickReused, tickReparented, tickStopped := tickOriginal, tickOriginal, tickOriginal, tickOriginal, tickOriginal
	tickForward.Seconds += 3600
	tickBackward.Seconds -= 3600
	tickReused.StartTicks++
	tickReparented.Parent = 1
	tickStopped.State = 'T'
	independent := CodexDigestHostEvidence{Kind: CodexDigestHostIndependent, PID: pid}
	shared := CodexDigestHostEvidence{Kind: CodexDigestHostShared, PID: pid}
	for _, tc := range []struct {
		name                        string
		first, second               *sys.ProcessStart
		host                        CodexDigestHostEvidence
		retryAfterError, expired    bool
		wantErr                     bool
		wantAttributions, wantReads int
	}{
		{name: "same link", first: &original, second: &original, host: independent, wantAttributions: 1, wantReads: 2},
		{name: "parent changes", first: &original, second: &reparented, host: shared, wantAttributions: 1, wantReads: 2},
		{name: "same stopped link", first: &stopped, second: &stopped, host: independent, wantAttributions: 1, wantReads: 2},
		{name: "precise start changes", first: &original, second: &replaced, host: independent, wantErr: true, wantAttributions: 1, wantReads: 2},
		{name: "process stops", first: &original, second: &stopped, host: shared, wantErr: true, wantAttributions: 1, wantReads: 2},
		{name: "ticks unchanged after forward clock step", first: &tickOriginal, second: &tickForward, host: independent, wantAttributions: 1, wantReads: 2},
		{name: "ticks unchanged after backward clock step", first: &tickOriginal, second: &tickBackward, host: independent, wantAttributions: 1, wantReads: 2},
		{name: "ticks parent changes", first: &tickOriginal, second: &tickReparented, host: shared, wantAttributions: 1, wantReads: 2},
		{name: "ticks changed with same wall clock", first: &tickOriginal, second: &tickReused, host: independent, wantErr: true, wantAttributions: 1, wantReads: 2},
		{name: "ticks process stops", first: &tickOriginal, second: &tickStopped, host: shared, wantErr: true, wantAttributions: 1, wantReads: 2},
		{name: "process goes missing", first: &original, host: independent, wantErr: true, wantAttributions: 1, wantReads: 2},
		{name: "missing initial link reattributes", second: &original, host: independent, wantAttributions: 2, wantReads: 2},
		{name: "unsupported has no link", wantAttributions: 1},
		{name: "failed attribution is not cached", first: &original, host: independent, retryAfterError: true, wantAttributions: 2, wantReads: 1},
		{name: "expired before recheck", first: &original, host: independent, expired: true, wantErr: true, wantAttributions: 1, wantReads: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := map[int]sys.ProcessStart{}
			if tc.first != nil {
				tree[pid] = *tc.first
			}
			runner := newNativeLinkRunner(t, tree).then(pid, tc.second)
			ctx := soonContext(t)
			observer := Observer{Process: runner}
			var host CodexDigestWorkerHost
			attributions := 0
			attribute := func() (CodexDigestHostEvidence, error) {
				attributions++
				if attributions == 1 && tc.retryAfterError {
					return CodexDigestHostEvidence{}, errCallerAncestry
				}
				return tc.host, nil
			}
			first, err := host.observe(ctx, observer, attribute)
			if (err != nil) != tc.retryAfterError || err == nil && first != tc.host {
				t.Fatalf("capture host = %+v, %v", first, err)
			}
			if tc.expired {
				expired, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
				defer cancel()
				ctx = expired
			}
			second, err := host.observe(ctx, observer, attribute)
			if (err != nil) != tc.wantErr || err == nil && second != tc.host {
				t.Fatalf("launch host = %+v, %v", second, err)
			}
			if attributions != tc.wantAttributions || runner.reads[pid] != tc.wantReads {
				t.Fatalf("attributions = %d, link reads = %d, want %d and %d",
					attributions, runner.reads[pid], tc.wantAttributions, tc.wantReads)
			}
		})
	}
}

func TestEmbeddedCodexHookRequiresExactOwnerAndForeground(t *testing.T) {
	const snapshot = codexHookSnapshot
	for _, test := range []struct {
		name, rows  string
		caller, own int
		want        int
	}{
		{"owned", snapshot, 40, 15, 20},
		{"sibling callback", snapshot, 50, 15, 0},
		{"wrong owner", snapshot, 40, 50, 0},
		{"callback is not a separate process", snapshot, 20, 15, 0},
		{"owner cannot be the provider", snapshot, 40, 20, 0},
		{"nested provider", strings.Replace(snapshot, "30 20 20 20 sh", "30 20 20 20 codex", 1), 40, 15, 0},
		{"background provider", strings.Replace(snapshot, "20 15 20 20 codex", "20 15 21 20 codex", 1), 40, 15, 0},
		{"shared server outside pane", strings.Replace(snapshot, "20 15 20 20 codex", "20 1 20 0 codex", 1), 40, 15, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got, placed := embeddedCodexHookPlacement(parseProcessRows([]byte(test.rows), true), test.caller, 10, test.own); placed != (test.want != 0) || placed && got != test.want {
				t.Fatalf("provider PID = %d, placed = %t, want placed PID %d", got, placed, test.want)
			}
		})
	}
}

type codexHookProbeRunner func(ports.ProcessSpec) (ports.Bounded, error)

func (r codexHookProbeRunner) Run(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	return r(spec)
}

func TestEmbeddedCodexHookRechecksIncarnationsAndPlacement(t *testing.T) {
	const start = "ps-v1:Sun Nov 29 10:30:00 2026"
	const live = "Sun Nov 29 10:30:00 2026 S"
	identity := core.Identity{ID: "identity", Name: "Fixture", CanonicalName: "fixture"}
	server := core.ServerEvidence{Host: "tmux", ID: "server", Socket: "/test/private", PID: 9, StartTime: "1700000000"}
	runtime := core.ProcessIncarnation{PID: 20, StartIdentity: start}
	owner := core.ProcessIncarnation{PID: 15, StartIdentity: start}
	binding := core.Binding{ID: "binding", IdentityID: identity.ID, Server: server, PaneID: "%1", PanePID: 10,
		PaneIncarnation: new(start), Session: core.BindingSessionState{RuntimeState: "running", Runtime: &runtime, LaunchOwner: &owner}}
	marker := binding.Marker(identity)
	probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: server, Panes: []core.PaneObservation{{
		ID: binding.PaneID, PID: binding.PanePID, Incarnation: binding.PaneIncarnation, Marker: &marker,
	}}}
	failure := errors.New("private process probe failure")
	for _, test := range []struct {
		name, pidReuse, args, failStage, callerStatus                     string
		move, optIn, noCandidate, nonzero, requireLive                    bool
		differentPID, sessionMismatch, stopBeforeOwner, misplaced, nested bool
		wantErr, callerError                                              bool
		awaiting, checkAwaiting, awaitingMismatch                         bool
		want                                                              int
	}{
		{name: "owned", want: 20},
		{name: "runtime PID reused", pidReuse: "20"},
		{name: "launcher PID reused", pidReuse: "15"},
		{name: "hook moved after proof", move: true},
		{name: "shared app-server", args: "/fixture/codex --profile example app-server"},
		{name: "argv contradicts executable", args: "/fixture/other", wantErr: true},
		{name: "inventory error typed", optIn: true, failStage: "initial", wantErr: true, callerError: true},
		{name: "ordinary inventory error remains raw", failStage: "initial", wantErr: true},
		{name: "nonzero initial inventory typed", optIn: true, nonzero: true, wantErr: true, callerError: true},
		{name: "ordinary nonzero inventory stays quiet", nonzero: true},
		{name: "empty inventory stays quiet outside full Digest", optIn: true, noCandidate: true},
		{name: "full Digest absent caller", optIn: true, requireLive: true, noCandidate: true, wantErr: true, callerError: true},
		{name: "full Digest nested caller", optIn: true, requireLive: true, nested: true, wantErr: true, callerError: true},
		{name: "full Digest unknown caller", optIn: true, requireLive: true, callerStatus: "?", wantErr: true, callerError: true, stopBeforeOwner: true},
		{name: "full Digest proved caller with wrong placement keeps launch refusal", optIn: true, requireLive: true, misplaced: true, stopBeforeOwner: true},
		{name: "full Digest unknown caller precedes wrong placement", optIn: true, requireLive: true, misplaced: true,
			callerStatus: "?", wantErr: true, callerError: true, stopBeforeOwner: true},
		{name: "full Digest late placement error stays raw", optIn: true, requireLive: true, failStage: "later", wantErr: true},
		{name: "initial caller observation error typed", optIn: true, failStage: "caller", wantErr: true, callerError: true},
		{name: "stopped caller typed", optIn: true, callerStatus: "T", wantErr: true, callerError: true},
		{name: "gone caller typed", optIn: true, callerStatus: "Z", wantErr: true, callerError: true},
		{name: "unknown caller stays quiet", optIn: true, callerStatus: "?"},
		{name: "ordinary stopped caller stays quiet", callerStatus: "T"},
		{name: "proved reused runtime is a session refusal", optIn: true, pidReuse: "20",
			wantErr: true, sessionMismatch: true, stopBeforeOwner: true},
		{name: "proved different runtime PID is a session refusal", optIn: true, differentPID: true,
			wantErr: true, sessionMismatch: true, stopBeforeOwner: true},
		{name: "ordinary different PID stays quiet", differentPID: true, stopBeforeOwner: true},
		{name: "different app-server PID stays quiet", optIn: true, differentPID: true,
			args: "/fixture/codex app-server", stopBeforeOwner: true},
		{name: "different PID with inconclusive argv stays quiet", optIn: true, differentPID: true,
			args: "/fixture/other", stopBeforeOwner: true},
		{name: "awaiting different runtime PID stops before owner", awaiting: true, checkAwaiting: true, differentPID: true,
			wantErr: true, awaitingMismatch: true, stopBeforeOwner: true},
		{name: "awaiting reused PID stops before owner", awaiting: true, checkAwaiting: true, pidReuse: "20",
			wantErr: true, awaitingMismatch: true, stopBeforeOwner: true},
		{name: "awaiting same runtime still probes launcher", awaiting: true, checkAwaiting: true, failStage: "owner", wantErr: true},
		{name: "awaiting shared argv yields no runtime mismatch", awaiting: true, checkAwaiting: true, differentPID: true,
			args: "/fixture/codex app-server", stopBeforeOwner: true},
		{name: "awaiting inconclusive argv retains raw error", awaiting: true, checkAwaiting: true, differentPID: true,
			args: "/fixture/other", wantErr: true, stopBeforeOwner: true},
		{name: "ordinary awaiting runtime drift retains its proof", awaiting: true, differentPID: true, want: 20},
		{name: "owner error stays raw", optIn: true, failStage: "owner", wantErr: true},
		{name: "placement recheck error stays raw", optIn: true, failStage: "later", wantErr: true},
		{name: "argv error stays raw", optIn: true, args: "/fixture/other", wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			snapshots := 0
			expected := binding
			if test.awaiting {
				expected.Session.RuntimeState = "unknown"
				expected.Session.LastTransition = new("ended")
			}
			if test.differentPID {
				expected.Session.Runtime = &core.ProcessIncarnation{PID: 21, StartIdentity: start}
			}
			runner := codexHookProbeRunner(func(spec ports.ProcessSpec) (ports.Bounded, error) {
				if spec.Args[0] == "-A" {
					snapshots++
					if test.stopBeforeOwner && snapshots > 1 {
						t.Fatal("refused session reached the placement recheck")
					}
					if test.failStage == "initial" && snapshots == 1 || test.failStage == "later" && snapshots == 2 {
						return ports.Bounded{}, failure
					}
					if test.nonzero && snapshots == 1 {
						return ports.Bounded{ExitCode: 1}, nil
					}
					selected := codexHookSnapshot
					if test.noCandidate {
						selected = ""
					}
					if test.nested {
						selected = strings.Replace(selected, "30 20 20 20 sh", "30 20 20 20 codex", 1)
					}
					if test.misplaced {
						selected = strings.Replace(selected, "20 15 20 20", "20 15 21 20", 1)
					}
					if test.move && snapshots == 2 {
						selected = strings.Replace(selected, "40 30 20 20", "40 50 20 20", 1)
					}
					return ports.Bounded{Stdout: []byte(selected)}, nil
				}
				if test.stopBeforeOwner && spec.Args[1] == "15" {
					t.Fatal("refused session reached the launcher probe")
				}
				switch spec.Args[3] {
				case "comm=":
					return ports.Bounded{Stdout: []byte("/fixture/codex")}, nil
				case "args=":
					args := test.args
					if args == "" {
						args = "/fixture/codex --no-daemon"
					}
					return ports.Bounded{Stdout: []byte(args)}, nil
				}
				if test.failStage == "caller" && spec.Args[1] == "20" || test.failStage == "owner" && spec.Args[1] == "15" {
					return ports.Bounded{}, failure
				}
				if spec.Args[1] == test.pidReuse {
					return ports.Bounded{Stdout: []byte("Sun Nov 29 10:31:00 2026 S")}, nil
				}
				if spec.Args[1] == "20" && test.callerStatus != "" {
					return ports.Bounded{Stdout: []byte("Sun Nov 29 10:30:00 2026 " + test.callerStatus)}, nil
				}
				return ports.Bounded{Stdout: []byte(live)}, nil
			})
			observer := Observer{Process: runner, ReportCallerProbeFailure: test.optIn,
				RequireLiveCaller: test.requireLive, CheckAwaitingCodexRuntime: test.checkAwaiting}
			got, err := observer.ProveEmbeddedCodexHook(t.Context(), identity, expected, probe, Incarnation{PID: 15, Start: start}, 40)
			var callerError *EmbeddedCodexCallerProbeError
			if (err != nil) != test.wantErr || errors.As(err, &callerError) != test.callerError ||
				errors.Is(err, ErrEmbeddedCodexDigestSessionMismatch) != test.sessionMismatch ||
				errors.Is(err, ErrEmbeddedCodexDigestAwaitingRuntimeMismatch) != test.awaitingMismatch || got.PID != test.want {
				t.Fatalf("proof = %+v, %v, want PID %d and typed caller error %t", got, err, test.want, test.callerError)
			}
		})
	}
}
