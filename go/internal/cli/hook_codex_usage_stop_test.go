package cli

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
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
// captured directly. When the queue is definitely unavailable that arm is
// silent as native's and runs the usage follow-up without a receipt
// (:586-592, :619-623); no other publication answer does.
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
		// status is the publication's own answer beside publishErr;
		// zero means unpublished.
		status    core.HookPublicationStatus
		publishes int
		failed    bool
		// direct is whether the receipt-free usage follow-up is run.
		direct bool
	}{
		"the launch's own session": {session: session, event: prepared, prepares: 1, publishes: 1},
		"storage admits nothing":   {session: session, prepares: 1},
		"storage fails":            {session: session, prepareErr: errors.New("busy"), prepares: 1, failed: true},
		"another session":          {session: "66666666-6666-4666-8666-666666666666"},
		// Native's unavailable arm records no failure and the callback
		// succeeds (:583-623); its other unpublished arm fails (:625-628).
		"the queue is unavailable": {session: session, event: prepared, publishErr: fmt.Errorf("open: %w", storage.ErrHookQueueUnavailable), prepares: 1, publishes: 1, direct: true},
		// The fence is the publication's status, not the error alone: an
		// append whose outcome is unknown never authorizes a direct read.
		"an unknown publication naming the queue unavailable": {session: session, event: prepared, status: core.HookPublicationUnknown,
			publishErr: fmt.Errorf("append: %w", storage.ErrHookQueueUnavailable), prepares: 1, publishes: 1, failed: true},
		"the publication fails another way": {session: session, event: prepared, publishErr: errors.New("busy"), prepares: 1, publishes: 1, failed: true},
	} {
		t.Run(name, func(t *testing.T) {
			capture := &usageStopCapture{event: tc.event, err: tc.prepareErr}
			var published, direct []core.HookCaptureEvent
			state := &hookBudgetState{}
			ctx := context.WithValue(t.Context(), hookBudgetKey{}, state)
			queueLaunchedCodexUsageStop(ctx, capture, evidence, tc.session, &transcript,
				func(_ context.Context, event core.HookCaptureEvent) (core.HookPublication, error) {
					published = append(published, event)
					if tc.publishErr != nil {
						status := tc.status
						if status == "" {
							status = core.HookPublicationUnpublished
						}
						return core.HookPublication{Status: status}, tc.publishErr
					}
					return core.HookPublication{Status: core.HookPublicationQueued}, nil
				}, func(_ context.Context, event core.HookCaptureEvent) { direct = append(direct, event) })
			if (len(direct) == 1) != tc.direct || len(direct) > 1 || tc.direct && !reflect.DeepEqual(direct[0], *prepared) {
				t.Errorf("the direct usage follow-up ran with %+v, want it run with the prepared event: %t", direct, tc.direct)
			}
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

type directUsageStore struct {
	// The queued methods are not reached by the direct follow-up.
	ports.HookUsageStore
	target    *core.RuntimeUsageTarget
	readErr   error
	read      []core.HookCaptureEvent
	committed []core.HookCaptureEvent
	samples   []core.RuntimeUsageObservation
}

func (s *directUsageStore) ReadDirectUsageOnlyHookTarget(_ context.Context, event core.HookCaptureEvent) (*core.RuntimeUsageTarget, error) {
	s.read = append(s.read, event)
	return s.target, s.readErr
}

func (s *directUsageStore) CommitDirectUsageOnlyHookSample(_ context.Context, event core.HookCaptureEvent,
	sample core.RuntimeUsageObservation,
) (bool, error) {
	s.committed, s.samples = append(s.committed, event), append(s.samples, sample)
	return true, nil
}

// The usage follow-up of a Stop with no activity on an unavailable queue
// needs no receipt (native flush_capture_follow_up after the skipped
// capture, provider_hook_command.rs :586-592, :619-623, :648-683): the
// current target is read for the event's coordinates, the collector reads
// the payload's transcript, and the sample is committed against the same
// coordinates. Nothing is committed without a target or a sample.
func TestDirectUsageOnlyHookReadsCollectsAndCommitsWithoutAReceipt(t *testing.T) {
	transcript := "/world/.codex/sessions/rollout.jsonl"
	event := core.HookCaptureEvent{Version: 1, ID: "event", FollowUp: core.HookCaptureFollowUp{Usage: true, Transcript: &transcript},
		Capture: &core.HookPendingCapture{Provider: "codex", Identity: "identity", Binding: "binding"}}
	coordinates := hookFollowUpCoordinates(event)
	target := &core.RuntimeUsageTarget{Driver: core.DriverCodex, Session: "session", Fence: "fence"}
	sample := &core.RuntimeUsageObservation{Expected: *target, ObservedAtMs: 9}
	for name, tc := range map[string]struct {
		event    core.HookCaptureEvent
		target   *core.RuntimeUsageTarget
		readErr  error
		sample   *core.RuntimeUsageObservation
		collectE error
		reads    int
		collects int
		commits  int
	}{
		"a current target and a sample": {event: event, target: target, sample: sample, reads: 1, collects: 1, commits: 1},
		"no current target":             {event: event, sample: sample, reads: 1},
		"the read fails":                {event: event, target: target, readErr: errors.New("busy"), sample: sample, reads: 1},
		"the collector reads nothing":   {event: event, target: target, reads: 1, collects: 1},
		"the collector fails":           {event: event, target: target, sample: sample, collectE: errors.New("io"), reads: 1, collects: 1},
		"no usage follow-up":            {event: core.HookCaptureEvent{Version: 1, ID: "event", Capture: event.Capture}, target: target, sample: sample},
	} {
		t.Run(name, func(t *testing.T) {
			store := &directUsageStore{target: tc.target, readErr: tc.readErr}
			collects := 0
			finishDirectUsageOnlyHook(t.Context(), home.Root{Dir: "/root"}, store, tc.event,
				func(_ context.Context, root home.Root, got core.RuntimeUsageTarget, path *string, _ uint64) (*core.RuntimeUsageObservation, error) {
					collects++
					if root.Dir != "/root" || !reflect.DeepEqual(got, *target) || path != &transcript {
						t.Errorf("collector given %q, %+v, %v; want the root, the read target and the payload's transcript", root.Dir, got, path)
					}
					return tc.sample, tc.collectE
				})
			if len(store.read) != tc.reads || collects != tc.collects || len(store.committed) != tc.commits {
				t.Fatalf("reads %d, collects %d, commits %d; want %d, %d, %d", len(store.read), collects, len(store.committed),
					tc.reads, tc.collects, tc.commits)
			}
			if tc.reads == 1 && !reflect.DeepEqual(store.read[0], coordinates) {
				t.Errorf("read with %+v, want the event's coordinates without its transcript", store.read[0])
			}
			if tc.commits == 1 && (!reflect.DeepEqual(store.committed[0], coordinates) || !reflect.DeepEqual(store.samples[0], *sample)) {
				t.Errorf("committed %+v with %+v, want the same coordinates and the collector's sample", store.committed[0], store.samples[0])
			}
		})
	}
}
