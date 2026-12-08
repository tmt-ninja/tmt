package storage

import (
	"context"
	"errors"
	"reflect"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var _ ports.HookUsageStore = (*Storage)(nil)

var errQueuedHookReceipt = errors.New("queued hook follow-up requires its durable capture receipt")

func (s *Storage) ReadHookUsageTarget(ctx context.Context, event core.HookCaptureEvent) (*core.HookUsageTarget, error) {
	capture := event.Capture
	if event.FollowUp.Transcript != nil || (capture != nil && capture.Response != nil) {
		return nil, errUsageEvidence
	}
	if capture == nil || capture.Interrupted || !event.FollowUp.Usage {
		return nil, nil
	}
	if !event.Valid() {
		return nil, errUsageEvidence
	}
	var target *core.HookUsageTarget
	var checked bool
	err := s.readCaptureSnapshot(ctx, func(r records) error {
		receipt, err := requireHookReceipt(r, event.ID, capture.Identity)
		if err != nil {
			return err
		}
		adopt := capture.Provisional && capture.Admitted == core.HookCaptureCommitted &&
			receipt.BatchID == nil && receipt.Outcome == core.HookCaptureCommitted
		if !adopt && !equalOptionalText(receipt.BatchID, capture.Batch) {
			return errQueuedHookReceipt
		}
		checked = true
		var current *core.RuntimeUsageTarget
		var adoptedBatch *string
		if adopt {
			current, adoptedBatch, err = adoptDirectHookUsageBatch(r, capture)
		} else {
			current, err = currentHookUsage(r, capture)
		}
		if err != nil || current == nil {
			return err
		}
		target = &core.HookUsageTarget{
			EventID: event.ID, Batch: receipt.BatchID, AdoptedBatch: adoptedBatch,
			Provisional:        capture.Provisional && adoptedBatch == nil,
			BindingFingerprint: capture.BindingFingerprint, Usage: *current,
		}
		if capture.Admitted == core.HookCaptureCommitted && hookUsageClosesWake(receipt.Outcome) {
			ended := capture.NowMs
			target.WakeEndedAtMs = &ended
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !checked {
		return nil, errQueuedHookReceipt
	}
	return target, nil
}

func (s *Storage) CommitHookUsage(ctx context.Context, expected core.HookUsageTarget, sample *core.RuntimeUsageObservation) (bool, error) {
	binding := expected.Usage.Binding
	runtime := binding.Session.Runtime
	if runtime == nil || !core.ValidUUID(string(expected.EventID)) {
		return false, errUsageEvidence
	}
	if sample != nil && !reflect.DeepEqual(sample.Expected, expected.Usage) {
		return false, errUsageEvidence
	}
	capture := core.HookPendingCapture{
		Identity: binding.IdentityID, Binding: binding.ID, Batch: expected.Batch,
		Provisional: expected.Provisional, BindingFingerprint: expected.BindingFingerprint,
		Provider: string(expected.Usage.Driver), Session: expected.Usage.Session,
		PID: runtime.PID, Start: runtime.StartIdentity,
	}
	var committed bool
	err := s.transact(ctx, false, func(r records) error {
		receipt, err := requireQueuedHookReceipt(r, expected.EventID, binding.IdentityID, expected.Batch)
		if err != nil {
			return err
		}
		if stopped := expected.WakeEndedAtMs; stopped != nil &&
			(!safeTime(*stopped) || !hookUsageClosesWake(receipt.Outcome)) {
			return errUsageEvidence
		}
		var current *core.RuntimeUsageTarget
		if expected.AdoptedBatch != nil {
			if expected.Batch != nil || expected.Provisional || expected.WakeEndedAtMs == nil ||
				receipt.Outcome != core.HookCaptureCommitted {
				return errUsageEvidence
			}
			capture.Batch = expected.AdoptedBatch
			current, err = currentDirectHookUsage(r, &capture)
		} else {
			current, err = currentHookUsage(r, &capture)
		}
		// For an adopted batch, the whole snapshot includes the exact Idle
		// activity document proved by the read. A newer turn cannot reuse it.
		if err != nil || current == nil || !reflect.DeepEqual(*current, expected.Usage) {
			return err
		}
		var readAt *uint64
		if sample != nil {
			if err := writeRuntimeUsageSample(r, current, *sample); err != nil {
				return err
			}
			if sample.Reading != nil {
				readAt = &sample.ObservedAtMs
			}
		}
		if ended := expected.WakeEndedAtMs; ended != nil {
			if err := closeWakeTurn(r, binding.IdentityID, *ended, readAt); err != nil {
				return err
			}
		}
		committed = true
		return ctx.Err()
	})
	return committed && err == nil, err
}

func (s *Storage) ReadDirectUsageOnlyHookTarget(ctx context.Context, event core.HookCaptureEvent) (*core.RuntimeUsageTarget, error) {
	if !validDirectUsageOnlyHook(event) {
		return nil, errUsageEvidence
	}
	var target *core.RuntimeUsageTarget
	err := s.readCaptureSnapshot(ctx, func(r records) error {
		var err error
		target, err = currentDirectHookUsage(r, event.Capture)
		return err
	})
	return target, err
}

func (s *Storage) CommitDirectUsageOnlyHookSample(ctx context.Context, event core.HookCaptureEvent,
	sample core.RuntimeUsageObservation,
) (bool, error) {
	if !validDirectUsageOnlyHook(event) || sample.Family != nil {
		return false, errUsageEvidence
	}
	var committed bool
	err := s.transact(ctx, false, func(r records) error {
		current, err := currentDirectHookUsage(r, event.Capture)
		if err != nil || current == nil || !reflect.DeepEqual(*current, sample.Expected) {
			return err
		}
		if err := writeRuntimeUsageSample(r, current, sample); err != nil {
			return err
		}
		committed = true
		return ctx.Err()
	})
	return committed && err == nil, err
}

func validDirectUsageOnlyHook(event core.HookCaptureEvent) bool {
	return event.FollowUp.Transcript == nil && event.Capture != nil && event.Valid() &&
		usageOnlyCapture(event.Capture, event.FollowUp.Usage)
}

func currentDirectHookUsage(r records, capture *core.HookPendingCapture) (*core.RuntimeUsageTarget, error) {
	// Native current_turn uses the remembered binding key to select its
	// batch, including when the event and the current key both have none.
	batch, err := currentRememberedCaptureBatch(r, capture.Identity)
	if err != nil {
		return nil, err
	}
	return hookUsageForCurrentBatch(r, capture, batch)
}

// adoptDirectHookUsageBatch mirrors native adopt_direct_batch. The batch
// created by the direct writer has its own ID and is current only for the
// exact Idle activity written by this Stop.
func adoptDirectHookUsageBatch(r records, capture *core.HookPendingCapture) (*core.RuntimeUsageTarget, *string, error) {
	batch, err := currentRememberedCaptureBatch(r, capture.Identity)
	if err != nil || batch == nil {
		return nil, nil, err
	}
	adopted := *capture
	adopted.Batch, adopted.Provisional = batch, false
	current, err := hookUsageForCurrentBatch(r, &adopted, batch)
	if err != nil || current == nil || current.Binding.Session.LaunchOwner != nil {
		return nil, nil, err
	}
	state := readDriverState(current.State)
	if state == nil || state.activity == nil {
		return nil, nil, nil
	}
	activity := state.activity
	if activity.State != "idle" || activity.PID != capture.PID || activity.Start != capture.Start ||
		activity.Session != capture.Session || !equalOptionalText(activity.Turn, capture.Turn) ||
		activity.LastActivityMs != capture.NowMs {
		return nil, nil, nil
	}
	return current, batch, nil
}

func requireQueuedHookReceipt(r records, id core.HookEventID, identity core.IdentityID, batch *string) (*core.HookCaptureReceipt, error) {
	receipt, err := requireHookReceipt(r, id, identity)
	if err != nil {
		return nil, err
	}
	if !equalOptionalText(receipt.BatchID, batch) {
		return nil, errQueuedHookReceipt
	}
	return receipt, nil
}

func requireHookReceipt(r records, id core.HookEventID, identity core.IdentityID) (*core.HookCaptureReceipt, error) {
	receipt, err := readHookReceipt(r, id)
	if err != nil {
		return nil, err
	}
	if receipt == nil || receipt.IdentityID == nil || *receipt.IdentityID != identity {
		return nil, errQueuedHookReceipt
	}
	return receipt, nil
}

func hookUsageClosesWake(outcome core.HookCaptureOutcome) bool {
	return outcome == core.HookCaptureCommitted || outcome == core.HookCaptureDuplicate
}

// currentHookUsage mirrors native follow_up_context and does not apply the
// live sampler's endpoint and process proof policy to the durable Stop.
func currentHookUsage(r records, capture *core.HookPendingCapture) (*core.RuntimeUsageTarget, error) {
	var batch *string
	err := r.one("SELECT id FROM capture_batches WHERE identity_id=? AND closed_ms IS NULL", capture.Identity).Scan(&batch)
	if err != nil && !isNoRows(err) {
		return nil, err
	}
	return hookUsageForCurrentBatch(r, capture, batch)
}

func hookUsageForCurrentBatch(r records, capture *core.HookPendingCapture, batch *string) (*core.RuntimeUsageTarget, error) {
	current, err := currentCapture(r, capture, batch)
	if err != nil || !current {
		return nil, err
	}
	binding, err := r.Bindings().FindByIdentity(capture.Identity)
	if err != nil || binding == nil {
		return nil, err
	}
	usage, err := readBoundRuntimeUsage(r, *binding)
	if err != nil || usage == nil || string(usage.Driver) != capture.Provider {
		return nil, err
	}
	return usage, nil
}
