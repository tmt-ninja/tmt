//go:build darwin || linux

package runtime

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const codexHookSnapshot = "10 1 10 20 sh\n15 10 20 20 tmt-go\n20 15 20 20 codex\n30 20 20 20 sh\n40 30 20 20 tmt-go\n50 15 20 20 tmt-go"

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
			if got := embeddedCodexHookPID(parseProcessRows([]byte(test.rows), true), test.caller, 10, test.own); got != test.want {
				t.Fatalf("provider PID = %d, want %d", got, test.want)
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
		name, pidReuse, args, failStage, callerStatus  string
		move, optIn, noCandidate, nonzero              bool
		differentPID, sessionMismatch, stopBeforeOwner bool
		wantErr, callerError                           bool
		want                                           int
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
		{name: "empty inventory stays quiet", optIn: true, noCandidate: true},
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
		{name: "owner error stays raw", optIn: true, failStage: "owner", wantErr: true},
		{name: "placement recheck error stays raw", optIn: true, failStage: "later", wantErr: true},
		{name: "argv error stays raw", optIn: true, args: "/fixture/other", wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			snapshots := 0
			expected := binding
			if test.differentPID {
				expected.Session.Runtime = &core.ProcessIncarnation{PID: 21, StartIdentity: start}
			}
			observer := Observer{ReportCallerProbeFailure: test.optIn, Process: codexHookProbeRunner(func(spec ports.ProcessSpec) (ports.Bounded, error) {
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
			})}
			got, err := observer.ProveEmbeddedCodexHook(t.Context(), identity, expected, probe, Incarnation{PID: 15, Start: start}, 40)
			var callerError *EmbeddedCodexCallerProbeError
			if (err != nil) != test.wantErr || errors.As(err, &callerError) != test.callerError ||
				errors.Is(err, ErrEmbeddedCodexDigestSessionMismatch) != test.sessionMismatch || got.PID != test.want {
				t.Fatalf("proof = %+v, %v, want PID %d and typed caller error %t", got, err, test.want, test.callerError)
			}
		})
	}
}
