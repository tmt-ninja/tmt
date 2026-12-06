package core

import "strings"

// HookLearningUpdate is the native observer's content-free queued diagnostic.
type HookLearningUpdate struct {
	Kind                  HookLearningUpdateKind
	Step, Detail, Failure string
}

type HookLearningUpdateKind uint8

const (
	HookLearningClear HookLearningUpdateKind = iota
	HookLearningStage
	HookLearningNote
	HookLearningFail
)

type DigestLearningOutcomeKind uint8

const (
	DigestLearningRefused DigestLearningOutcomeKind = iota + 1
	DigestLearningEmpty
	DigestLearningDelivered
)

// DigestLearningOutcome carries only a closed native refusal or empty token.
// A delivered outcome has no token.
type DigestLearningOutcome struct {
	Kind DigestLearningOutcomeKind
	Name string
}

// Diagnostic matches SessionLearningDigestStop and SessionLearningDigestEmpty
// in native binding/session/launch.rs.
func (o DigestLearningOutcome) Diagnostic() (step, reason, detail string, valid bool) {
	switch o.Kind {
	case DigestLearningRefused:
		detail = "digest_stop:" + o.Name
		if !validHookLearningDetail(detail) {
			return "", "", "", false
		}
		step, reason = "context", "worker_error"
		switch {
		case o.Name == "capture_failed":
			step = "storage"
		case strings.HasPrefix(o.Name, "launch:"):
			step = "provider_verification"
		}
		switch o.Name {
		case "worker_spawn":
			reason = "spawn_failed"
		case "worker_timeout", "launch:deadline":
			reason = "budget_timeout"
		case "notice_unavailable", "checklist_changed":
			reason = "conflict"
		}
		return step, reason, detail, true
	case DigestLearningEmpty:
		detail = "digest_empty:" + o.Name
		if validHookLearningDetail(detail) {
			return "context", "in_progress", detail, true
		}
	case DigestLearningDelivered:
		return "", "", "", o.Name == ""
	}
	return "", "", "", false
}

const HookLearningNoAdmittedStart = "stopped:turn:Stop:no_admitted_start"

// HookLearningEvent is native launch.rs SessionLearningEvent::from_hook_name
// with its decoder: the event part of a refused or stopped detail, by name
// only ("activity_session:PostToolUse", "unknown").
func HookLearningEvent(name string) string {
	switch name {
	case "SessionStart", "SessionEnd":
		return "lifecycle:" + name
	case "UserPromptSubmit":
		return "prompt:" + name
	case "Stop", "Interrupt":
		return "turn:" + name
	case "Notification", "PostToolUse", "PostToolUseFailure":
		return "activity_session:" + name
	}
	return "unknown"
}

// ResolveHookLearningUpdate mirrors session_learning.rs::apply_queued. Unknown
// queue tokens do not reach SQLite, and an invalid detail may fall back to a
// valid failure, as native does.
func ResolveHookLearningUpdate(value HookCaptureLearning, outcome HookCaptureOutcome) HookLearningUpdate {
	if outcome == HookCaptureNoAdmittedStart {
		return HookLearningUpdate{Kind: HookLearningNote, Detail: HookLearningNoAdmittedStart}
	}
	if value.Detail != nil && validHookLearningDetail(*value.Detail) {
		if value.Step != nil && validHookLearningStep(*value.Step) {
			return HookLearningUpdate{Kind: HookLearningStage, Step: *value.Step, Detail: *value.Detail}
		}
		return HookLearningUpdate{Kind: HookLearningNote, Detail: *value.Detail}
	}
	if value.Failure != nil && validHookLearningFailure(*value.Failure) {
		return HookLearningUpdate{Kind: HookLearningFail, Failure: *value.Failure}
	}
	return HookLearningUpdate{Kind: HookLearningClear}
}

func validHookLearningStep(value string) bool {
	switch value {
	case "input",
		"decode",
		"driver_admission",
		"host_discovery",
		"pane_snapshot",
		"provider_verification",
		"storage",
		"context":
		return true
	default:
		return false
	}
}

func validHookLearningFailure(value string) bool {
	switch value {
	case "in_progress",
		"not_admitted",
		"worker_error",
		"budget_timeout",
		"spawn_failed",
		"launch_ended",
		"conflict":
		return true
	default:
		return false
	}
}

// Closed SessionLearningDetail::parse tokens in native launch.rs and schema 099.

// ValidHookLearningDetail reports whether native can store detail.
func ValidHookLearningDetail(value string) bool { return validHookLearningDetail(value) }

func validHookLearningDetail(value string) bool {
	switch value {
	case "refused:lifecycle:SessionStart",
		"refused:lifecycle:SessionEnd",
		"refused:prompt:UserPromptSubmit",
		"refused:turn:Stop",
		"refused:turn:Interrupt",
		"refused:activity_session:Notification",
		"refused:activity_session:PostToolUse",
		"refused:activity_session:PostToolUseFailure",
		"refused:unknown",
		"host_unsupported",
		"stopped:turn:Stop:observer_owns_stop",
		"stopped:turn:Stop:unbound_session",
		"stopped:turn:Stop:not_current",
		"stopped:turn:Stop:no_admitted_start",
		"stopped:turn:Interrupt:observer_owns_stop",
		"stopped:turn:Interrupt:unbound_session",
		"stopped:turn:Interrupt:not_current",
		"stopped:prompt:UserPromptSubmit:unbound_session",
		"stopped:prompt:UserPromptSubmit:not_current",
		"stopped:activity_session:Notification:activity_missing",
		"stopped:activity_session:Notification:unbound_session",
		"stopped:activity_session:Notification:not_current",
		"stopped:activity_session:PostToolUse:activity_missing",
		"stopped:activity_session:PostToolUse:not_waiting",
		"stopped:activity_session:PostToolUse:unbound_session",
		"stopped:activity_session:PostToolUse:not_current",
		"stopped:activity_session:PostToolUseFailure:activity_missing",
		"stopped:activity_session:PostToolUseFailure:not_waiting",
		"stopped:activity_session:PostToolUseFailure:unbound_session",
		"stopped:activity_session:PostToolUseFailure:not_current",
		"stopped:unknown:activity_missing",
		"stopped:unknown:not_waiting",
		"stopped:unknown:observer_owns_stop",
		"stopped:unknown:unbound_session",
		"stopped:unknown:not_current",
		"digest_stop:worker_spawn",
		"digest_stop:worker_timeout",
		"digest_stop:worker_error",
		"digest_stop:worker_stderr",
		"digest_stop:capture_failed",
		"digest_stop:launch:argument",
		"digest_stop:launch:host",
		"digest_stop:launch:caller",
		"digest_stop:launch:caller_probe",
		"digest_stop:launch:binding",
		"digest_stop:launch:process",
		"digest_stop:launch:session",
		"digest_stop:launch:remembered",
		"digest_stop:launch:endpoint",
		"digest_stop:launch:owner",
		"digest_stop:launch:owner_probe",
		"digest_stop:launch:owner_not_live",
		"digest_stop:launch:deadline",
		"digest_stop:notice_unavailable",
		"digest_stop:handoff_invalid",
		"digest_stop:checklist_changed",
		"digest_stop:worker_exit",
		"digest_stop:worker_signal",
		"digest_stop:worker_io",
		"digest_stop:worker_output_limit",
		"digest_stop:worker:config",
		"digest_stop:worker:serialize",
		"digest_stop:worker:output",
		"digest_stop:worker:open:error",
		"digest_stop:worker:open:busy",
		"digest_stop:worker:ingest:error",
		"digest_stop:worker:ingest:busy",
		"digest_stop:worker:fitting:error",
		"digest_stop:worker:fitting:busy",
		"digest_stop:worker:claim:error",
		"digest_stop:worker:claim:busy",
		"digest_stop:worker:render:error",
		"digest_stop:worker:render:busy",
		"digest_stop:worker:close:error",
		"digest_stop:worker:close:busy",
		"digest_stop:launch:caller:config",
		"digest_stop:launch:caller:host",
		"digest_stop:launch:caller:pane",
		"digest_stop:launch:caller:storage",
		"digest_stop:launch:caller:storage_busy",
		"digest_stop:launch:caller:process",
		"digest_stop:launch:continuation:owner_probe",
		"digest_stop:launch:continuation:open:error",
		"digest_stop:launch:continuation:open:busy",
		"digest_stop:launch:continuation:write:error",
		"digest_stop:launch:continuation:write:busy",
		"digest_stop:launch:continuation:close:error",
		"digest_stop:launch:continuation:close:busy",
		"digest_stop:launch:continuation:read:error",
		"digest_stop:launch:continuation:read:busy",
		"digest_empty:active_claim",
		"digest_empty:due_unclaimable",
		"digest_empty:claim_nothing":
		return true
	default:
		return false
	}
}
