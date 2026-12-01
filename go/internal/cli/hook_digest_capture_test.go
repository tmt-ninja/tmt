package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type hookCaptureFixture struct {
	input  ports.HookCapturePreparation
	event  *core.HookCaptureEvent
	commit *core.HookCaptureEvent
}

func (f *hookCaptureFixture) PrepareHookCapture(_ context.Context, input ports.HookCapturePreparation) (*core.HookCaptureEvent, error) {
	f.input = input
	return f.event, nil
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

	for _, prepared := range []bool{false, true} {
		store := &hookCaptureFixture{}
		if prepared {
			store.event = &core.HookCaptureEvent{ID: "exact-prepared-event"}
		}
		dir := filepath.Join(t.TempDir(), "state")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		root := home.Root{Dir: dir, Database: filepath.Join(dir, flavor.DatabaseName)}
		got, err := (application{}).recordClaudeStop(t.Context(), root, store, capture, stop, runtime)
		if err != nil || got != prepared || store.input != want {
			t.Fatalf("capture result = %t, %v, input = %+v, want %+v", got, err, store.input, want)
		}
		if prepared {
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
		name       string
		envPane    string
		binding    core.Binding
		scope      *core.HookCaptureLaunch
		probeErr   error
		exhausted  bool
		wantProbes int
		refusal    hookDigestRefusal
	}{
		{name: "unbound exact endpoint", envPane: "%9", wantProbes: 1, refusal: "launch:caller"},
		{name: "supplied binding differs", envPane: "%9", binding: bound, scope: scope, wantProbes: 1, refusal: "launch:binding"},
		{name: "discovery found no owner", envPane: "%9", binding: core.Binding{ID: bound.ID, IdentityID: identity.ID, Server: server, PaneID: "%9"}, wantProbes: 1, refusal: "launch:binding"},
		{name: "exhausted endpoint probe", envPane: "%9", probeErr: context.DeadlineExceeded, exhausted: true, wantProbes: 1, refusal: "launch:deadline"},
		{name: "collapsed selector at deadline", envPane: "malformed", exhausted: true},
		{name: "inconclusive probe before deadline", envPane: "%9", probeErr: errors.New("private probe failure"), wantProbes: 1},
		{name: "later session proof unavailable", envPane: "%9", binding: bound, wantProbes: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deadline := time.Now().Add(time.Second)
			if tc.exhausted {
				deadline = time.Now().Add(-time.Second)
			}
			ctx, cancel := context.WithDeadline(t.Context(), deadline)
			defer cancel()
			probes := 0
			env := map[string]string{"TMUX": server.Socket + ",42,0", "TMUX_PANE": tc.envPane}
			app := application{caller: callerSelector{
				lookup: func(key string) (string, bool) { value, ok := env[key]; return value, ok },
				probe: func(context.Context, ports.PaneRef) (core.EndpointProbe, error) {
					probes++
					return core.EndpointProbe{State: core.EndpointProbeLive, Server: server,
						Panes: []core.PaneObservation{{ID: "%9", PID: 44}}}, tc.probeErr
				},
			}}
			store := callerTestStore{tx: callerTestTx{
				identityTxFake: identityTxFake{records: identities.records},
				bindings:       callerBindingRepo{row: tc.binding},
			}}
			_, main, err := app.proveClaudeStop(ctx, store, claude.Stop{Session: "session"}, tc.scope, nil)
			var stderr bytes.Buffer
			if err != nil {
				if status := reportDigestWorkerFailure(&stderr, err); status != 1 {
					t.Fatalf("worker refusal status = %d", status)
				}
			}
			if main.PID != 0 || probes != tc.wantProbes || stderr.String() != string(tc.refusal) ||
				(err != nil) != (tc.refusal != "") {
				t.Fatalf("main = %+v after %d probes, error = %v, stderr = %q, want %q", main, probes, err, stderr.String(), tc.refusal)
			}
		})
	}
}
