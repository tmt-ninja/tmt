package cli

import (
	"context"
	"errors"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestPreparedProviderCaptureReplaysOnlyUnavailableQueue(t *testing.T) {
	receipt := func(outcome core.HookCaptureOutcome) *core.HookCaptureReceipt {
		return &core.HookCaptureReceipt{Outcome: outcome}
	}
	for _, test := range []struct {
		name        string
		admitted    core.HookCaptureOutcome
		interrupted bool
		publication core.HookPublication
		failure     error
		accepted    bool
		publish     int
		commit      int
	}{
		{"durably queued", core.HookCaptureCommitted, false,
			core.HookPublication{Status: core.HookPublicationQueued}, os.ErrPermission, true, 1, 0},
		{"queued but would not capture", core.HookCaptureNotApplicable, false,
			core.HookPublication{Status: core.HookPublicationQueued}, nil, false, 1, 0},
		{"recorded duplicate", core.HookCaptureNotApplicable, false,
			core.HookPublication{Status: core.HookPublicationRecorded, Receipt: receipt(core.HookCaptureDuplicate)}, nil, true, 1, 0},
		{"recorded missing batch", core.HookCaptureCommitted, false,
			core.HookPublication{Status: core.HookPublicationRecorded, Receipt: receipt(core.HookCaptureMissingBatch)}, nil, false, 1, 0},
		{"unavailable before append", core.HookCaptureCommitted, false,
			core.HookPublication{Status: core.HookPublicationUnpublished}, storage.ErrHookQueueUnavailable, true, 1, 1},
		{"permission refusal", core.HookCaptureCommitted, false,
			core.HookPublication{Status: core.HookPublicationUnpublished}, os.ErrPermission, false, 1, 0},
		{"unknown append", core.HookCaptureCommitted, false,
			core.HookPublication{Status: core.HookPublicationUnknown}, storage.ErrHookQueueUnavailable, false, 1, 0},
		{"refused interrupt", core.HookCaptureNoAdmittedStart, true,
			core.HookPublication{Status: core.HookPublicationUnpublished}, nil, false, 0, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			event := core.HookCaptureEvent{ID: "fixture",
				Capture: &core.HookPendingCapture{Admitted: test.admitted, Interrupted: test.interrupted}}
			published, applied, failures := 0, 0, 0
			result, err := settlePreparedProviderCapture(t.Context(), event,
				func(_ context.Context, seen core.HookCaptureEvent) (core.HookPublication, error) {
					published++
					if seen.ID != event.ID || seen.Capture != event.Capture {
						t.Fatal("publication changed the prepared capture")
					}
					return test.publication, test.failure
				},
				func(_ context.Context, seen core.HookCaptureEvent) (core.HookCaptureReceipt, error) {
					applied++
					if seen.ID != event.ID || seen.Capture != event.Capture {
						t.Fatal("fallback changed the prepared capture")
					}
					return *receipt(core.HookCaptureCommitted), nil
				},
				func(publication core.HookPublication, cause error) {
					failures++
					if publication.Status != core.HookPublicationUnpublished || !errors.Is(cause, test.failure) {
						t.Fatalf("failure callback received %+v, %v", publication, cause)
					}
				})
			var wantErr error
			wantFailures := 0
			if test.publication.Status == core.HookPublicationUnpublished && test.commit == 0 ||
				test.publication.Status == core.HookPublicationUnknown {
				wantErr = test.failure
			}
			if test.publication.Status == core.HookPublicationUnpublished && test.commit == 0 && test.failure != nil {
				wantFailures = 1
			}
			if !errors.Is(err, wantErr) || result != test.accepted || published != test.publish ||
				applied != test.commit || failures != wantFailures {
				t.Fatalf("accepted = %t, %v; publish=%d, fallback=%d, failures=%d", result, err, published, applied, failures)
			}
		})
	}
}

func TestPreparedProviderCaptureReportsDirectErrorToSelectedFailureRecorder(t *testing.T) {
	event := hookFlushTestEvent()
	publication := core.HookPublication{Status: core.HookPublicationUnpublished}
	directError := errors.New("private direct capture failure")
	for _, selected := range []bool{true, false} {
		attempts, failures := 0, 0
		var recordFailure func(core.HookPublication, error)
		if selected {
			recordFailure = func(got core.HookPublication, cause error) {
				failures++
				if got != publication || cause != directError {
					t.Fatalf("failure recorder received %+v, %v", got, cause)
				}
			}
		}
		accepted, err := settlePreparedProviderCapture(t.Context(), event,
			func(context.Context, core.HookCaptureEvent) (core.HookPublication, error) {
				return publication, storage.ErrHookQueueUnavailable
			},
			func(_ context.Context, got core.HookCaptureEvent) (core.HookCaptureReceipt, error) {
				attempts++
				if got.ID != event.ID || got.Capture != event.Capture {
					t.Fatal("direct commit changed the prepared event")
				}
				return core.HookCaptureReceipt{}, directError
			}, recordFailure)
		wantFailures := 0
		if selected {
			wantFailures = 1
		}
		if accepted || err != directError || attempts != 1 || failures != wantFailures {
			t.Fatalf("selected=%t: accepted=%t err=%v attempts=%d failures=%d", selected, accepted, err, attempts, failures)
		}
	}
}

func TestPreparedProviderCaptureQueuesOnceAndDrainsByIdentity(t *testing.T) {
	root, queue := hookFlushFixture(t)
	ctx := t.Context()
	store, err := storage.OpenExistingCapture(ctx, root, 0)
	if err != nil || store == nil {
		t.Fatalf("open private capture store = %v, %v", store, err)
	}
	defer store.Close()
	event := hookFlushTestEvent()
	event.Capture.Admitted = core.HookCaptureCommitted
	// Leave the flusher executable unset so only the explicit drains below
	// can settle the exact entry.
	app := application{}
	if accepted, err := app.publishPreparedProviderCapture(ctx, root, store, event); err != nil || !accepted {
		t.Fatalf("prepared capture = %t, %v", accepted, err)
	}
	assertEntry := func(committed bool) {
		t.Helper()
		entry, err := queue.Next(ctx)
		if err != nil || entry == nil || entry.Committed != committed || !reflect.DeepEqual(entry.Event, event) {
			t.Fatalf("queued prepared capture, committed=%t: %+v, %v", committed, entry, err)
		}
	}
	assertEntry(false)
	if err := app.drainHookCapturesForDigest(ctx, root, store, "11111111-1111-4111-8111-111111111111"); err != nil {
		t.Fatal(err)
	}
	assertEntry(false)
	app.drainProviderSnapshot(ctx, root, store)
	assertEntry(true)
}

// Fixture assertions read durable Stop state only after its queue entry has
// committed. Refused stages still check their exact prior state.
func waitPrivateHookCaptures(t *testing.T, ctx context.Context, root home.Root) {
	t.Helper()
	queue, err := storage.OpenHookQueue(ctx, root, 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	defer queue.Close()
	waitForPrivateFake(t, ctx, func() (bool, error) {
		entry, err := queue.NextUncommitted(ctx, nil)
		return entry == nil, err
	})
}
