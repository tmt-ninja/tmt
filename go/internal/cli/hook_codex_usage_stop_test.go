package cli

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type usageStopCapture struct {
	ports.CaptureStore
	prepared []ports.HookCapturePreparation
	event    *core.HookCaptureEvent
	err      error
	commits  int
}

func (c *usageStopCapture) PrepareHookCapture(_ context.Context, p ports.HookCapturePreparation) (*core.HookCaptureEvent, error) {
	c.prepared = append(c.prepared, p)
	return c.event, c.err
}

func (c *usageStopCapture) CommitCapture(context.Context, core.HookCaptureEvent) (core.HookCaptureReceipt, error) {
	c.commits++
	return core.HookCaptureReceipt{}, nil
}

// A launched Codex Stop that names no turn is native's usage-only event too:
// observe_turn builds it for any Stop with no activity, launched or not
// (provider_hook_command.rs :510-518, :559-561), with the consented usage
// follow-up and the payload's transcript path (:537-541). It is prepared on
// the launch's proved binding, owner and main process and queued; nothing is
// committed directly, also when the queue is unavailable: that arm is silent
// as native's, and its usage sample is a separate open line.
func TestLaunchedCodexStopWithoutATurnQueuesTheUsageOnlyEvent(t *testing.T) {
	const session = "55555555-5555-4555-8555-555555555555"
	owner := core.ProcessIncarnation{PID: 41, StartIdentity: "owner"}
	main := core.ProcessIncarnation{PID: 42, StartIdentity: "main"}
	binding := core.Binding{ID: "binding", IdentityID: "identity", Session: core.BindingSessionState{
		RuntimeState: "running", Runtime: &main, LaunchOwner: &owner, ProviderSessionID: new(session)}}
	evidence := codexHookEvidence{expected: binding, owner: owner, main: main, observedAt: 2900, mode: core.ResumeRuntimeEmbedded}
	transcript := "/world/.codex/sessions/rollout.jsonl"
	prepared := &core.HookCaptureEvent{Version: 1, ID: "event"}
	for name, tc := range map[string]struct {
		session    string
		event      *core.HookCaptureEvent
		prepareErr error
		publishErr error
		prepares   int
		publishes  int
		failed     bool
	}{
		"the launch's own session": {session: session, event: prepared, prepares: 1, publishes: 1},
		"storage admits nothing":   {session: session, prepares: 1},
		"storage fails":            {session: session, prepareErr: errors.New("busy"), prepares: 1, failed: true},
		"another session":          {session: "66666666-6666-4666-8666-666666666666"},
		// Native's unavailable arm records no failure and the callback
		// succeeds (:583-623); its other unpublished arm fails (:625-628).
		"the queue is unavailable":          {session: session, event: prepared, publishErr: fmt.Errorf("open: %w", storage.ErrHookQueueUnavailable), prepares: 1, publishes: 1},
		"the publication fails another way": {session: session, event: prepared, publishErr: errors.New("busy"), prepares: 1, publishes: 1, failed: true},
	} {
		t.Run(name, func(t *testing.T) {
			capture := &usageStopCapture{event: tc.event, err: tc.prepareErr}
			var published []core.HookCaptureEvent
			state := &hookBudgetState{}
			ctx := context.WithValue(t.Context(), hookBudgetKey{}, state)
			queueLaunchedCodexUsageStop(ctx, capture, evidence, tc.session, &transcript,
				func(_ context.Context, event core.HookCaptureEvent) (core.HookPublication, error) {
					published = append(published, event)
					if tc.publishErr != nil {
						return core.HookPublication{Status: core.HookPublicationUnpublished}, tc.publishErr
					}
					return core.HookPublication{Status: core.HookPublicationQueued}, nil
				})
			if len(capture.prepared) != tc.prepares || len(published) != tc.publishes || capture.commits != 0 || state.failed != tc.failed {
				t.Fatalf("prepared %d, published %d, direct commits %d, failure noted %t; want %d, %d, 0, %t",
					len(capture.prepared), len(published), capture.commits, state.failed, tc.prepares, tc.publishes, tc.failed)
			}
			if tc.prepares == 1 {
				want := ports.HookCapturePreparation{Expected: binding, Owner: owner, Runtime: main, Driver: core.DriverCodex,
					ProviderSession: session, ObservedAtMs: 2900, UsageOnly: true,
					FollowUp: core.HookCaptureFollowUp{Usage: true, Transcript: &transcript}}
				if !reflect.DeepEqual(capture.prepared[0], want) {
					t.Errorf("preparation = %+v\nwant %+v", capture.prepared[0], want)
				}
			}
			if tc.publishes == 1 && !reflect.DeepEqual(published[0], *prepared) {
				t.Errorf("published %+v, want the prepared event", published[0])
			}
		})
	}
}
