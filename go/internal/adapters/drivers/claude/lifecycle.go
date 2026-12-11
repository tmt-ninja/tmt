//go:build darwin || linux

package claude

import (
	"context"
	"encoding/json/v2"
	"errors"
	"os"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Lifecycle is native drivers/claude.rs ClaudeObservation's decoded event.
type Lifecycle struct {
	Session    string
	Transition core.LaunchTransition
	Starting   bool
}

// activityEvents is native ACTIVITY_EVENTS: they decode as activity, never as
// an unsupported lifecycle payload.
var activityEvents = []string{"Notification", "PostToolUse", "PostToolUseFailure", "PreToolUse", "PermissionRequest"}

// DecodeLifecycle is native decode_hook: SessionStart by source and
// SessionEnd by reason. Anything else, including an unknown source or reason,
// is unsupported and names no transition.
func DecodeLifecycle(input []byte) (Lifecycle, bool) {
	if len(input) > hookInputLimit || !utf8.Valid(input) {
		return Lifecycle{}, false
	}
	var event struct {
		Name    string  `json:"hook_event_name"`
		Session string  `json:"session_id"`
		Source  *string `json:"source"`
		Reason  *string `json:"reason"`
	}
	if json.Unmarshal(input, &event) != nil || len(event.Session) > 256 ||
		strings.TrimSpace(event.Session) == "" || strings.ContainsFunc(event.Session, unicode.IsControl) {
		return Lifecycle{}, false
	}
	value := func(field *string) string {
		if field == nil {
			return ""
		}
		return *field
	}
	transitions := map[string]core.LaunchTransition{}
	starting := false
	switch event.Name {
	case "SessionStart":
		starting = true
		transitions = map[string]core.LaunchTransition{"startup": core.LaunchTransitionStarted,
			"resume": core.LaunchTransitionResumed, "clear": core.LaunchTransitionCleared,
			"compact": core.LaunchTransitionCompacted, "fork": core.LaunchTransitionForked}
		event.Reason = event.Source
	case "SessionEnd":
		transitions = map[string]core.LaunchTransition{"clear": core.LaunchTransitionCleared,
			"resume": core.LaunchTransitionResumed, "logout": core.LaunchTransitionEnded,
			"prompt_input_exit": core.LaunchTransitionEnded, "other": core.LaunchTransitionEnded}
	}
	transition, ok := transitions[value(event.Reason)]
	if !ok {
		return Lifecycle{}, false
	}
	return Lifecycle{Session: event.Session, Transition: transition, Starting: starting}, true
}

// IsActivityEvent reports a native activity event name, decoded or not.
func IsActivityEvent(input []byte) bool {
	var event struct {
		Name string `json:"hook_event_name"`
	}
	return len(input) <= hookInputLimit && json.Unmarshal(input, &event) == nil && slices.Contains(activityEvents, event.Name)
}

// ProposeEnd is native ClaudeObservation::propose for a non-starting event:
// the exact observed key takes the transition, and a clear or resume end
// leaves input undeliverable until its matching start.
func ProposeEnd(current core.BindingSessionState, process core.ProcessIncarnation, event Lifecycle) (core.BindingSessionState, bool) {
	if event.Starting {
		return core.BindingSessionState{}, false
	}
	session := event.Session
	next, ok := current.Transition(process, &session, event.Transition, nil)
	if ok && (event.Transition == core.LaunchTransitionCleared || event.Transition == core.LaunchTransitionResumed) {
		next.RuntimeState = "unknown"
	}
	return next, ok
}

// ErrLifecycleRefused is native's Err for a verified end whose proposal or
// commit admits nothing.
var ErrLifecycleRefused = errors.New("Claude lifecycle observation refused")

// ObserveEnd proves the caller is the pane's main Claude process of this
// launch, then commits native's end proposal. An unproven caller observes
// nothing (nil, false); a refused proposal or commit is ErrLifecycleRefused.
func ObserveEnd(ctx context.Context, event Lifecycle, capture StartupCapture, observer runtime.Observer, store ports.Store) (bool, error) {
	reportedPID, present := os.LookupEnv("CLAUDE_PID")
	return observeEnd(ctx, event, capture, observer, store, os.Getpid(), reportedPID, present)
}

func observeEnd(ctx context.Context, event Lifecycle, capture StartupCapture, observer readinessObserver,
	store ports.Store, hookPID int, reportedPID string, hasReportedPID bool,
) (bool, error) {
	binding := capture.Binding
	if binding.Session.LaunchOwner == nil || *binding.Session.LaunchOwner != capture.Owner || binding.Session.PlainProgram != nil {
		return false, nil
	}
	main, err := proveManagedHook(ctx, capture.Identity, binding, capture.Probe, recordedIncarnation(&capture.Owner),
		observer, hookPID, reportedPID, hasReportedPID)
	if err != nil || !main.Valid() {
		return false, err
	}
	process := core.ProcessIncarnation{PID: uint64(main.PID), StartIdentity: main.Start}
	next, ok := ProposeEnd(binding.Session, process, event)
	if !ok {
		return false, ErrLifecycleRefused
	}
	if store == nil {
		return false, errors.New("Claude lifecycle requires a binding writer")
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	var committed bool
	err = store.Write(ctx, func(tx ports.StoreTx) error {
		var err error
		committed, err = tx.Bindings().ObserveClaudeLifecycle(ports.ClaudeLifecycleObservation{
			Expected: binding, Next: next, ObservedAtMs: capture.ObservedAtMs,
		})
		return err
	})
	if err != nil {
		return false, err
	}
	if !committed {
		return false, ErrLifecycleRefused
	}
	return true, nil
}
