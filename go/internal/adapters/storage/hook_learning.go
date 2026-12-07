package storage

import (
	"context"
	"errors"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var (
	_ ports.HookLearningStore   = (*Storage)(nil)
	_ ports.DigestLearningStore = (*Storage)(nil)
)

var errHookLearningEvidence = errors.New("invalid queued hook learning evidence")

// PrepareHookDiagnostic mirrors native CaptureEvent::diagnostic. It freezes
// the current batch in the read-only capture snapshot without publishing.
func PrepareHookDiagnostic(ctx context.Context, root home.Root, learning core.HookCaptureLearning) (*core.HookCaptureEvent, error) {
	id, err := newStorageUUID()
	if err != nil {
		return nil, err
	}
	event := core.HookCaptureEvent{Version: 1, ID: core.HookEventID(id), DiagnosticFence: &core.HookDiagnosticFence{},
		FollowUp: core.HookCaptureFollowUp{Learning: &learning}}
	if !event.Valid() {
		return nil, errHookLearningEvidence
	}
	launch := learning.Launch
	var prepared bool
	reader := Storage{path: root.Database}
	err = reader.readCaptureSnapshot(ctx, func(r records) error {
		binding, err := r.Bindings().FindByIdentity(launch.IdentityID)
		if err != nil {
			return err
		}
		if binding == nil || binding.ID != launch.BindingID {
			return errHookLearningEvidence
		}
		var present bool
		err = r.one(`SELECT EXISTS(SELECT 1 FROM launch_observations
			WHERE binding_id=? AND owner_pid=? AND owner_start=? AND driver=?)`,
			binding.ID, launch.OwnerPID, launch.OwnerStart, learning.Provider).Scan(&present)
		if err != nil {
			return err
		}
		if !present {
			return errHookLearningEvidence
		}
		event.DiagnosticFence.Batch, err = currentRememberedCaptureBatch(r, launch.IdentityID)
		prepared = err == nil
		return err
	})
	if err != nil {
		return nil, err
	}
	if !prepared || !event.Valid() {
		return nil, errHookLearningEvidence
	}
	return &event, nil
}

// RecordHookWorkerFailure matches the non-deferred failure update in native
// session_learning.rs::diagnostic_fenced. The caller proves the owner and
// opens the existing database with zero wait before calling this writer.
func (s *Storage) RecordHookWorkerFailure(ctx context.Context, launch core.HookCaptureLaunch, driver core.DriverName) (bool, error) {
	return s.recordDirectHookLearning(ctx, core.HookCaptureLearning{
		Provider: string(driver), Launch: launch, Failure: new("worker_error"),
	}, "")
}

// RecordHookNotCurrent applies the native non-deferred note for an Agy
// PreInvocation whose admitted session differs from the event's session.
func (s *Storage) RecordHookNotCurrent(ctx context.Context, launch core.HookCaptureLaunch, driver core.DriverName) (bool, error) {
	return s.recordDirectHookLearning(ctx, core.HookCaptureLearning{
		Provider: string(driver), Launch: launch, Detail: new("stopped:unknown:not_current"),
	}, "")
}

// RecordHookUnbound applies native observe_main_event's non-deferred note
// when caller verification finds no binding for an Agy PreInvocation.
func (s *Storage) RecordHookUnbound(ctx context.Context, launch core.HookCaptureLaunch, driver core.DriverName) (bool, error) {
	return s.recordDirectHookLearning(ctx, core.HookCaptureLearning{
		Provider: string(driver), Launch: launch, Detail: new("stopped:unknown:unbound_session"),
	}, "")
}

// RecordAgyToolNotWaiting notes a named PostToolUse on the exact managed
// Working session. The read-only Waiting shortcut alone confers no authority.
func (s *Storage) RecordAgyToolNotWaiting(ctx context.Context, launch core.HookCaptureLaunch, session string) (bool, error) {
	if session == "" {
		return false, nil
	}
	return s.recordDirectHookLearning(ctx, core.HookCaptureLearning{
		Provider: string(core.DriverAgy), Launch: launch, Detail: new("stopped:activity_session:PostToolUse:not_waiting"),
	}, session)
}

// RecordHookNote applies one native Run::stopped or Refused note (a
// non-deferred learning.note) to the exact launch row. Only a detail native
// can store is written.
func (s *Storage) RecordHookNote(ctx context.Context, launch core.HookCaptureLaunch, driver core.DriverName, detail string) (bool, error) {
	if !core.ValidHookLearningDetail(detail) {
		return false, nil
	}
	return s.recordDirectHookLearning(ctx, core.HookCaptureLearning{
		Provider: string(driver), Launch: launch, Detail: &detail,
	}, "")
}

// RecordHookFailure is native execute's learning.fail for a failed hook:
// worker_error, or budget_timeout once the work deadline passed. A binding
// event (native Role::Binding) also replaces what an earlier run stored for a
// launch that is not admitted yet; an observer never does.
func (s *Storage) RecordHookFailure(ctx context.Context, launch core.HookCaptureLaunch, driver core.DriverName,
	reason string, binding bool,
) (bool, error) {
	if reason != "worker_error" && reason != "budget_timeout" {
		return false, nil
	}
	return s.recordDirectHookLearningAs(ctx, core.HookCaptureLearning{
		Provider: string(driver), Launch: launch, Failure: &reason,
	}, "", binding)
}

// RecordHookInputStage is native Learning::stage(Input) for a callback that
// is not a turn end (provider_hook_command.rs execute). A cleanly admitted or
// settled launch keeps its row; an admitted launch with a diagnostic returns
// to input/in_progress (a no-admitted-start note is cleared instead); a
// launch not admitted yet records input/not_admitted unless an observer
// would overwrite what an earlier run stored there.
func (s *Storage) RecordHookInputStage(ctx context.Context, launch core.HookCaptureLaunch, driver core.DriverName, bindingRole bool) (bool, error) {
	if !core.ValidUUID(string(launch.IdentityID)) || !core.ValidUUID(string(launch.BindingID)) ||
		launch.OwnerPID == 0 || !safeTime(launch.OwnerPID) || !validStart(launch.OwnerStart) {
		return false, nil
	}
	var changed bool
	err := s.transact(ctx, false, func(r records) error {
		var status string
		var old storedHookDiagnostic
		err := r.one(`SELECT status,step,reason,detail FROM launch_observations
			WHERE binding_id=? AND owner_pid=? AND owner_start=? AND driver=?`,
			launch.BindingID, launch.OwnerPID, launch.OwnerStart, driver).
			Scan(&status, &old.step, &old.reason, &old.detail)
		if isNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		var detail string
		if old.detail != nil {
			detail = *old.detail
		}
		admitted := status == "admitted"
		digestOwned := strings.HasPrefix(detail, "digest_stop:") || strings.HasPrefix(detail, "digest_empty:")
		if status == "settled" || admitted && (digestOwned || old.step == nil) ||
			!bindingRole && !admitted && old.step != nil {
			return nil
		}
		var step, reason *string
		switch {
		case admitted && detail == core.HookLearningNoAdmittedStart:
		case admitted:
			step, reason = new("input"), new("in_progress")
		default:
			step, reason = new("input"), new("not_admitted")
		}
		changed, err = affectedOne(r.exec(`UPDATE launch_observations SET step=?1,reason=?2,detail=NULL
			WHERE binding_id=?3 AND owner_pid=?4 AND owner_start=?5 AND driver=?6
			AND (step IS NOT ?1 OR reason IS NOT ?2 OR detail IS NOT NULL)`,
			step, reason, launch.BindingID, launch.OwnerPID, launch.OwnerStart, driver))
		return err
	})
	return changed && err == nil, err
}

func (s *Storage) recordDirectHookLearning(ctx context.Context, learning core.HookCaptureLearning, workingSession string) (bool, error) {
	return s.recordDirectHookLearningAs(ctx, learning, workingSession, false)
}

func (s *Storage) recordDirectHookLearningAs(ctx context.Context, learning core.HookCaptureLearning, workingSession string, binding bool) (bool, error) {
	launch := learning.Launch
	if learning.Provider == "" || !core.ValidUUID(string(launch.IdentityID)) || !core.ValidUUID(string(launch.BindingID)) ||
		launch.OwnerPID == 0 || !safeTime(launch.OwnerPID) || !validStart(launch.OwnerStart) {
		return false, nil
	}
	owner := core.ProcessIncarnation{PID: launch.OwnerPID, StartIdentity: launch.OwnerStart}
	var changed bool
	err := s.transact(ctx, false, func(r records) error {
		if workingSession != "" {
			bindingID, activity, err := readToolActivity(r, agyDriver, workingSession)
			if err != nil || bindingID != launch.BindingID || activity == nil || activity.State != "working" {
				return err
			}
			binding, err := r.Bindings().FindByIdentity(launch.IdentityID)
			if err != nil || binding == nil || binding.ID != bindingID {
				return err
			}
			current := binding.Session
			if current.RuntimeState != "running" || current.LaunchOwner == nil || *current.LaunchOwner != owner ||
				current.Runtime == nil || current.Runtime.PID != activity.PID || current.Runtime.StartIdentity != activity.Start {
				return nil
			}
		}
		var err error
		changed, err = writeHookLearningAs(r, learning, owner, core.HookCaptureNotApplicable, binding)
		return err
	})
	return changed && err == nil, err
}

// RecordDigestOutcome follows native session_learning.rs::digest_outcome.
// A pre-existing launch row is the only authority for this diagnostic write.
func (s *Storage) RecordDigestOutcome(ctx context.Context, launch core.HookCaptureLaunch, driver core.DriverName,
	outcome core.DigestLearningOutcome,
) (bool, error) {
	step, reason, detail, valid := outcome.Diagnostic()
	if !valid || !core.ValidUUID(string(launch.IdentityID)) || !core.ValidUUID(string(launch.BindingID)) ||
		launch.OwnerPID == 0 || !safeTime(launch.OwnerPID) || !validStart(launch.OwnerStart) {
		return false, nil
	}
	var changed bool
	err := s.transact(ctx, false, func(r records) error {
		const exactLaunch = "binding_id=?1 AND owner_pid=?2 AND owner_start=?3 AND driver=?4 AND status='admitted'"
		var old *string
		err := r.one("SELECT detail FROM launch_observations WHERE "+exactLaunch,
			launch.BindingID, launch.OwnerPID, launch.OwnerStart, driver).Scan(&old)
		if isNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		var previous string
		if old != nil {
			previous = *old
		}
		if outcome.Kind == core.DigestLearningEmpty && strings.HasPrefix(previous, "digest_stop:") {
			return nil
		}
		next := storedHookDiagnostic{step: &step, reason: &reason, detail: &detail}
		if outcome.Kind == core.DigestLearningDelivered {
			if !strings.HasPrefix(previous, "digest_stop:") && !strings.HasPrefix(previous, "digest_empty:") {
				return nil
			}
			next = storedHookDiagnostic{}
		}
		changed, err = affectedOne(r.exec("UPDATE launch_observations SET step=?5,reason=?6,detail=?7 WHERE "+exactLaunch+
			" AND (step IS NOT ?5 OR reason IS NOT ?6 OR detail IS NOT ?7)",
			launch.BindingID, launch.OwnerPID, launch.OwnerStart, driver, next.step, next.reason, next.detail))
		return err
	})
	return changed && err == nil, err
}

func hookLearningOwner(event core.HookCaptureEvent) (*core.ProcessIncarnation, error) {
	if event.FollowUp.Learning == nil {
		return nil, nil
	}
	if event.FollowUp.Transcript != nil || (event.Capture != nil && event.Capture.Response != nil) || !event.Valid() {
		return nil, errHookLearningEvidence
	}
	launch := event.FollowUp.Learning.Launch
	return &core.ProcessIncarnation{PID: launch.OwnerPID, StartIdentity: launch.OwnerStart}, nil
}

func (s *Storage) ReadHookLearningOwner(ctx context.Context, event core.HookCaptureEvent) (*core.ProcessIncarnation, error) {
	owner, err := hookLearningOwner(event)
	if err != nil || owner == nil {
		return nil, err
	}
	var checked bool
	var current *core.HookCaptureReceipt
	err = s.readCaptureSnapshot(ctx, func(r records) error {
		checked = true
		var err error
		current, err = currentHookLearningReceipt(r, event)
		return err
	})
	if err != nil {
		return nil, err
	}
	if !checked {
		return nil, errQueuedHookReceipt
	}
	if current == nil {
		return nil, nil
	}
	return owner, nil
}

func (s *Storage) CommitHookLearning(ctx context.Context, event core.HookCaptureEvent, provedOwner core.ProcessIncarnation) (bool, error) {
	owner, err := hookLearningOwner(event)
	if err != nil || owner == nil || *owner != provedOwner {
		return false, err
	}
	learning := *event.FollowUp.Learning
	var changed bool
	err = s.transact(ctx, false, func(r records) error {
		receipt, err := currentHookLearningReceipt(r, event)
		if err != nil || receipt == nil {
			return err
		}
		changed, err = writeHookLearning(r, learning, provedOwner, receipt.Outcome)
		return err
	})
	return changed && err == nil, err
}

// CommitHookDiagnostic applies a prepared diagnostic when the hook queue is
// unavailable, as in native session_learning.rs::enqueue_terminal. The same
// binding and batch fence applies without a capture receipt.
func (s *Storage) CommitHookDiagnostic(ctx context.Context, event core.HookCaptureEvent, provedOwner core.ProcessIncarnation) (bool, error) {
	if event.Capture != nil || event.FollowUp.Usage {
		return false, errHookLearningEvidence
	}
	owner, err := hookLearningOwner(event)
	if err != nil || owner == nil || *owner != provedOwner {
		return false, err
	}
	var changed bool
	err = s.transact(ctx, false, func(r records) error {
		current, err := currentHookDiagnostic(r, event)
		if err != nil || !current {
			return err
		}
		changed, err = writeHookLearning(r, *event.FollowUp.Learning, provedOwner, core.HookCaptureNotApplicable)
		return err
	})
	return changed && err == nil, err
}

// Match native CaptureEvent::current_event. Diagnostic-only events use the
// active binding and recorded batch, while capture uses the full turn fence.
func currentHookLearningReceipt(r records, event core.HookCaptureEvent) (*core.HookCaptureReceipt, error) {
	var receiptBatch *string
	if event.Capture != nil {
		receiptBatch = event.Capture.Batch
	}
	receipt, err := requireQueuedHookReceipt(r, event.ID, *event.Identity(), receiptBatch)
	if err != nil {
		return nil, err
	}
	if capture := event.Capture; capture != nil {
		var batch *string
		err = r.one("SELECT id FROM capture_batches WHERE identity_id=? AND closed_ms IS NULL", *event.Identity()).Scan(&batch)
		if err != nil && !isNoRows(err) {
			return nil, err
		}
		current, err := currentCapture(r, capture, batch)
		if err != nil || !current {
			return nil, err
		}
	} else {
		current, err := currentHookDiagnostic(r, event)
		if err != nil || !current {
			return nil, err
		}
	}
	return receipt, nil
}

func currentHookDiagnostic(r records, event core.HookCaptureEvent) (bool, error) {
	launch := event.FollowUp.Learning.Launch
	binding, err := r.Bindings().FindByIdentity(launch.IdentityID)
	if err != nil || binding == nil || binding.ID != launch.BindingID {
		return false, err
	}
	batch, err := currentRememberedCaptureBatch(r, launch.IdentityID)
	return err == nil && equalOptionalText(batch, event.DiagnosticFence.Batch), err
}

type storedHookDiagnostic struct {
	step, reason, detail *string
}

func writeHookLearning(r records, learning core.HookCaptureLearning, owner core.ProcessIncarnation, outcome core.HookCaptureOutcome) (bool, error) {
	return writeHookLearningAs(r, learning, owner, outcome, false)
}

func writeHookLearningAs(r records, learning core.HookCaptureLearning, owner core.ProcessIncarnation,
	outcome core.HookCaptureOutcome, bindingRole bool,
) (bool, error) {
	binding := learning.Launch.BindingID
	var status string
	var diagnostic storedHookDiagnostic
	err := r.one(`SELECT status,step,reason,detail FROM launch_observations
		WHERE binding_id=? AND owner_pid=? AND owner_start=? AND driver=?`, binding, owner.PID, owner.StartIdentity, learning.Provider).
		Scan(&status, &diagnostic.step, &diagnostic.reason, &diagnostic.detail)
	if isNoRows(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	next, apply := nextHookDiagnostic(status, diagnostic, core.ResolveHookLearningUpdate(learning, outcome), bindingRole)
	if !apply {
		return false, nil
	}
	return affectedOne(r.exec(`UPDATE launch_observations SET step=?1,reason=?2,detail=?3
		WHERE binding_id=?4 AND owner_pid=?5 AND owner_start=?6 AND driver=?7
		AND (step IS NOT ?1 OR reason IS NOT ?2 OR detail IS NOT ?3)`,
		next.step, next.reason, next.detail, binding, owner.PID, owner.StartIdentity, learning.Provider))
}

// binding is native Role::Binding: only an observer keeps what an earlier run
// stored for a launch that is not admitted yet (session_learning.rs `keeps`).
func nextHookDiagnostic(status string, old storedHookDiagnostic, update core.HookLearningUpdate, binding bool) (storedHookDiagnostic, bool) {
	admitted := status == "admitted"
	var detail string
	if old.detail != nil {
		detail = *old.detail
	}
	digestOwned := strings.HasPrefix(detail, "digest_stop:") || strings.HasPrefix(detail, "digest_empty:")
	if status == "settled" || (admitted && digestOwned) {
		return old, false
	}
	if update.Kind == core.HookLearningClear {
		return storedHookDiagnostic{}, admitted && old.step != nil && detail != core.HookLearningNoAdmittedStart
	}
	if !binding && !admitted && old.step != nil && (update.Kind != core.HookLearningNote || old.detail != nil) {
		return old, false
	}
	if old.step == nil {
		old = storedHookDiagnostic{step: new("input"), reason: new("not_admitted")}
	}
	switch update.Kind {
	case core.HookLearningStage:
		reason := "not_admitted"
		if admitted {
			reason = "in_progress"
		}
		return storedHookDiagnostic{step: &update.Step, reason: &reason, detail: &update.Detail}, true
	case core.HookLearningNote:
		if admitted && update.Detail == core.HookLearningNoAdmittedStart {
			return storedHookDiagnostic{step: new("storage"), reason: new("not_admitted"), detail: &update.Detail}, true
		}
		old.detail = &update.Detail
	case core.HookLearningFail:
		if *old.reason == "not_admitted" || *old.reason == "in_progress" {
			old.reason = &update.Failure
		}
	}
	return old, true
}
