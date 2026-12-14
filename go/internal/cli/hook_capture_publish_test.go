package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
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

type directCaptureWriterFixture struct {
	ports.CaptureStore
	commit func(context.Context, core.HookCaptureEvent) (core.HookCaptureReceipt, error)
}

func (f directCaptureWriterFixture) CommitCapture(ctx context.Context, event core.HookCaptureEvent) (core.HookCaptureReceipt, error) {
	return f.commit(ctx, event)
}

func TestDirectProviderCaptureClosesBeforeFollowUpAndDisposition(t *testing.T) {
	event := hookFlushTestEvent()
	event.Capture.Provider = "agy"
	event.Capture.Admitted = core.HookCaptureCommitted
	openErr := errors.New("private direct open failure")
	commitErr := errors.New("private direct commit failure")
	closeErr := errors.New("private direct close failure")
	unavailable := core.HookPublication{Status: core.HookPublicationUnpublished}
	for _, tc := range []struct {
		name, steps                                       string
		publication                                       core.HookPublication
		publishErr, openErr, commitErr, closeErr, wantErr error
		accepted, absentWriter, borrow                    bool
	}{
		{name: "commits once and closes before follow-up", steps: "publish open commit close follow-up",
			publication: unavailable, publishErr: storage.ErrHookQueueUnavailable, accepted: true},
		{name: "open failure records without capture", steps: "publish open failure",
			publication: unavailable, publishErr: storage.ErrHookQueueUnavailable, openErr: openErr, wantErr: openErr},
		{name: "absent writer records without borrowing", steps: "publish open failure",
			publication: unavailable, publishErr: storage.ErrHookQueueUnavailable, absentWriter: true},
		{name: "commit error wins over close error", steps: "publish open commit close failure",
			publication: unavailable, publishErr: storage.ErrHookQueueUnavailable,
			commitErr: commitErr, closeErr: closeErr, wantErr: commitErr},
		{name: "close-only failure skips follow-up after commit", steps: "publish open commit close failure",
			publication: unavailable, publishErr: storage.ErrHookQueueUnavailable, closeErr: closeErr, wantErr: closeErr},
		{name: "queued event never opens direct writer", steps: "publish",
			publication: core.HookPublication{Status: core.HookPublicationQueued}, accepted: true},
		{name: "recorded receipt never opens direct writer", steps: "publish",
			publication: core.HookPublication{Status: core.HookPublicationRecorded,
				Receipt: &core.HookCaptureReceipt{Outcome: core.HookCaptureDuplicate}}, accepted: true},
		{name: "unknown append never opens direct writer", steps: "publish",
			publication: core.HookPublication{Status: core.HookPublicationUnknown},
			publishErr:  storage.ErrHookQueueUnavailable, wantErr: storage.ErrHookQueueUnavailable},
		{name: "other definite publication failure only records", steps: "publish failure",
			publication: unavailable, publishErr: os.ErrPermission, wantErr: os.ErrPermission},
		{name: "existing borrowed path does not take ownership", steps: "publish commit follow-up",
			publication: unavailable, publishErr: storage.ErrHookQueueUnavailable, borrow: true, accepted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var steps []string
			commit := func(_ context.Context, got core.HookCaptureEvent) (core.HookCaptureReceipt, error) {
				steps = append(steps, "commit")
				if !reflect.DeepEqual(got, event) {
					t.Fatal("direct commit changed the prepared event")
				}
				return core.HookCaptureReceipt{EventID: got.ID, Outcome: core.HookCaptureCommitted}, tc.commitErr
			}
			var borrowed ports.CaptureStore
			var open directCaptureOpener
			if tc.borrow {
				borrowed = directCaptureWriterFixture{commit: commit}
			} else {
				open = func(context.Context) (ports.CaptureStore, func() error, error) {
					steps = append(steps, "open")
					if tc.absentWriter || tc.openErr != nil {
						return nil, nil, tc.openErr
					}
					return directCaptureWriterFixture{commit: commit}, func() error {
						steps = append(steps, "close")
						return tc.closeErr
					}, nil
				}
			}
			accepted, err := settlePreparedProviderCapture(t.Context(), event,
				func(_ context.Context, got core.HookCaptureEvent) (core.HookPublication, error) {
					steps = append(steps, "publish")
					if !reflect.DeepEqual(got, event) {
						t.Fatal("publication changed the prepared event")
					}
					return tc.publication, tc.publishErr
				}, func(ctx context.Context, event core.HookCaptureEvent) (core.HookCaptureReceipt, error) {
					return commitDirectProviderCapture(ctx, event, borrowed, open,
						func(_ context.Context, got core.HookCaptureEvent) {
							steps = append(steps, "follow-up")
							if !reflect.DeepEqual(got, event) {
								t.Fatal("follow-up changed the prepared event")
							}
						})
				}, func(got core.HookPublication, cause error) {
					steps = append(steps, "failure")
					if got != tc.publication || cause == nil || !tc.absentWriter && cause != tc.wantErr {
						t.Fatalf("failure disposition received %+v, %v", got, cause)
					}
				})
			if accepted != tc.accepted || (!tc.absentWriter && err != tc.wantErr) || (tc.absentWriter && err == nil) ||
				strings.Join(steps, " ") != tc.steps {
				t.Fatalf("accepted=%t err=%v stages=%v, want %t %v %q", accepted, err, steps, tc.accepted, tc.wantErr, tc.steps)
			}
		})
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
	waitForPrivateHookCaptureState(t, ctx, root, nil)
}

// A committed Stop can still have a detached writer doing follow-up work
// or its final WAL checkpoint. runHookFlush removes its log only after
// runHookFlushDatabase closes the store. Wait for both before the next hook.
func waitPrivateHookFlush(t *testing.T, ctx context.Context, root home.Root) {
	t.Helper()
	waitForPrivateHookCaptureState(t, ctx, root, func(context.Context) (string, error) {
		entries, err := os.ReadDir(root.Dir)
		if err != nil {
			return "read hook flusher logs", err
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), "hook-flush-") && strings.HasSuffix(entry.Name(), ".log") {
				return "hook flusher has not completed: " + entry.Name(), nil
			}
		}
		return "", nil
	})
}

func waitForPrivateHookCaptureState(t *testing.T, ctx context.Context, root home.Root, afterQueue func(context.Context) (string, error)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var queue *storage.HookQueue
	defer func() {
		if queue != nil {
			_ = queue.Close()
		}
	}()
	err := pollPrivateHookReadiness(ctx, func() (string, error) {
		if queue == nil {
			var err error
			queue, err = storage.OpenHookQueue(ctx, root, 100*time.Millisecond)
			if err != nil {
				return "queue open", err
			}
		}
		entry, err := queue.NextUncommitted(ctx, nil)
		if err != nil {
			return "queue read", err
		}
		if entry != nil {
			return "uncommitted event remains", nil
		}
		if afterQueue != nil {
			return afterQueue(ctx)
		}
		return "", nil
	})
	if err != nil {
		t.Fatalf("fixture Stop readiness wait: %v", err)
	}
}

func pollPrivateHookReadiness(ctx context.Context, probe func() (string, error)) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	waiting := "first read"
	var busy error
	for ctx.Err() == nil {
		stage, err := probe()
		if stage == "" && err == nil {
			return nil
		}
		if err != nil && ctx.Err() != nil && errors.Is(err, ctx.Err()) {
			break
		}
		// Only SQLite BUSY is transient here, including its extended codes.
		const sqliteBusy = 5
		var coded interface{ Code() int }
		if err != nil && (!errors.As(err, &coded) || coded.Code()&0xff != sqliteBusy) {
			return fmt.Errorf("%s: %w", stage, err)
		}
		waiting, busy = stage, err
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	if busy != nil {
		return fmt.Errorf("%s still returned SQLITE_BUSY at deadline: %w (last read: %v)", waiting, ctx.Err(), busy)
	}
	return fmt.Errorf("%s: %w", waiting, ctx.Err())
}

type privateHookSQLiteError int

func (e privateHookSQLiteError) Code() int     { return int(e) }
func (e privateHookSQLiteError) Error() string { return fmt.Sprintf("fixture SQLite code %d", e) }

func TestPrivateHookReadinessRetriesOnlyBusy(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	var calls int
	err := pollPrivateHookReadiness(ctx, func() (string, error) {
		calls++
		switch calls {
		case 1:
			return "queue open", privateHookSQLiteError(5)
		case 2:
			return "queue read", privateHookSQLiteError(5 | 2<<8)
		default:
			return "", nil
		}
	})
	if err != nil || calls != 3 {
		t.Fatalf("transient BUSY: calls=%d, err=%v", calls, err)
	}
	err = pollPrivateHookReadiness(ctx, func() (string, error) {
		return "queue read", privateHookSQLiteError(6)
	})
	if !errors.Is(err, privateHookSQLiteError(6)) {
		t.Fatalf("non-BUSY: %v", err)
	}

	expiring, expire := context.WithCancel(t.Context())
	defer expire()
	calls = 0
	err = pollPrivateHookReadiness(expiring, func() (string, error) {
		calls++
		expire()
		return "queue open", privateHookSQLiteError(5)
	})
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "queue open still returned SQLITE_BUSY") || calls != 1 {
		t.Fatalf("persistent BUSY: calls=%d, err=%v", calls, err)
	}
}
