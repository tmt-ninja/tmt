//go:build darwin || linux

package claude

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func lifecyclePayload(t *testing.T, fields map[string]any) []byte {
	t.Helper()
	data, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// Native drivers/claude/tests.rs lifecycle_mapping_keeps_clear_and_resume_nonterminal.
func TestClaudeLifecycleMappingMatchesNative(t *testing.T) {
	for _, row := range []struct {
		event, key, value string
		want              core.LaunchTransition
		starting          bool
	}{
		{"SessionStart", "source", "startup", core.LaunchTransitionStarted, true},
		{"SessionStart", "source", "resume", core.LaunchTransitionResumed, true},
		{"SessionStart", "source", "clear", core.LaunchTransitionCleared, true},
		{"SessionStart", "source", "compact", core.LaunchTransitionCompacted, true},
		{"SessionStart", "source", "fork", core.LaunchTransitionForked, true},
		{"SessionEnd", "reason", "clear", core.LaunchTransitionCleared, false},
		{"SessionEnd", "reason", "resume", core.LaunchTransitionResumed, false},
		{"SessionEnd", "reason", "other", core.LaunchTransitionEnded, false},
		{"SessionEnd", "reason", "logout", core.LaunchTransitionEnded, false},
		{"SessionEnd", "reason", "prompt_input_exit", core.LaunchTransitionEnded, false},
	} {
		payload := lifecyclePayload(t, map[string]any{"hook_event_name": row.event, "session_id": "exact-session",
			row.key: row.value, "transcript_path": "/not/read", "cwd": "/not/identity/evidence"})
		got, ok := DecodeLifecycle(payload)
		if !ok || got != (Lifecycle{Session: "exact-session", Transition: row.want, Starting: row.starting}) {
			t.Errorf("%s %s = %+v, %t", row.event, row.value, got, ok)
		}
	}
}

// Native malformed_unknown_and_oversized_events_do_not_guess_a_transition and
// unknown_session_end_is_no_observation_and_known_end_still_decodes.
func TestClaudeLifecycleRefusesUnsupportedPayloads(t *testing.T) {
	for name, payload := range map[string][]byte{
		"malformed":       []byte("{oops"),
		"oversized":       []byte(strings.Repeat(" ", hookInputLimit+1)),
		"stop":            lifecyclePayload(t, map[string]any{"hook_event_name": "Stop", "session_id": "session"}),
		"future source":   lifecyclePayload(t, map[string]any{"hook_event_name": "SessionStart", "session_id": "session", "source": "future"}),
		"end, no reason":  lifecyclePayload(t, map[string]any{"hook_event_name": "SessionEnd", "session_id": "session"}),
		"future reason":   lifecyclePayload(t, map[string]any{"hook_event_name": "SessionEnd", "session_id": "exact-session", "reason": "future-provider-reason"}),
		"empty session":   []byte(`{"hook_event_name":"SessionStart","session_id":"","source":"startup"}`),
		"empty stdin":     nil,
		"activity event":  lifecyclePayload(t, map[string]any{"hook_event_name": "Notification", "session_id": "session"}),
		"unknown event":   lifecyclePayload(t, map[string]any{"hook_event_name": "FutureEvent", "session_id": "session"}),
		"subagent string": lifecyclePayload(t, map[string]any{"hook_event_name": "SessionEnd", "session_id": "s", "reason": 7}),
	} {
		if got, ok := DecodeLifecycle(payload); ok {
			t.Errorf("%s decoded as %+v", name, got)
		}
	}
	if !IsActivityEvent(lifecyclePayload(t, map[string]any{"hook_event_name": "PermissionRequest"})) ||
		IsActivityEvent(lifecyclePayload(t, map[string]any{"hook_event_name": "SessionEnd"})) {
		t.Fatal("activity event names differ from native ACTIVITY_EVENTS")
	}
}

// Native provider_end_then_start_turns_over_the_same_claude_process and
// clear_keeps_the_binding_runtime_and_stale_end_cannot_end_the_new_session,
// for the non-starting proposals; core binding/session.rs transition.
func TestClaudeEndProposalMatchesNative(t *testing.T) {
	process := core.ProcessIncarnation{PID: 42, StartIdentity: "start-A"}
	session := func(value string) *string { return &value }
	started := string(core.LaunchTransitionStarted)
	running := core.BindingSessionState{RuntimeState: "running", LastTransition: &started, Runtime: &process,
		ProviderSessionID: session("old-session"), LaunchOwner: &core.ProcessIncarnation{PID: 7, StartIdentity: "owner"}}
	end := func(reason core.LaunchTransition, provider string) Lifecycle {
		return Lifecycle{Session: provider, Transition: reason}
	}
	ended, ok := ProposeEnd(running, process, end(core.LaunchTransitionEnded, "old-session"))
	if !ok || ended.RuntimeState != "unknown" || *ended.LastTransition != "ended" ||
		*ended.Runtime != process || *ended.ProviderSessionID != "old-session" || *ended.LaunchOwner != *running.LaunchOwner {
		t.Fatalf("end = %+v, %t", ended, ok)
	}
	// Native: only a recorded `ended` runtime refuses; a repeated end of the
	// same key on an unknown runtime after its end proposes the same state,
	// and the binding CAS commits it (go-2's hosted probe3 evidence).
	again, ok := ProposeEnd(ended, process, end(core.LaunchTransitionEnded, "old-session"))
	if !ok || again.RuntimeState != "unknown" || *again.LastTransition != "ended" {
		t.Fatalf("repeated end = %+v, %t", again, ok)
	}
	for _, transition := range []core.LaunchTransition{core.LaunchTransitionCleared, core.LaunchTransitionResumed} {
		if _, ok := ProposeEnd(ended, process, end(transition, "old-session")); ok {
			t.Fatalf("%s end after an end was admitted", transition)
		}
		switched, ok := ProposeEnd(running, process, end(transition, "old-session"))
		if !ok || switched.RuntimeState != "unknown" || *switched.LastTransition != string(transition) ||
			*switched.ProviderSessionID != "old-session" {
			t.Fatalf("%s end = %+v, %t", transition, switched, ok)
		}
	}
	terminal := running
	terminal.RuntimeState = "ended"
	if _, ok := ProposeEnd(terminal, process, end(core.LaunchTransitionEnded, "old-session")); ok {
		t.Fatal("an ended runtime accepted another end")
	}
	if _, ok := ProposeEnd(running, process, end(core.LaunchTransitionEnded, "new-session")); ok {
		t.Fatal("a stale end ended another conversation")
	}
	if _, ok := ProposeEnd(running, core.ProcessIncarnation{PID: 43, StartIdentity: "start-B"}, end(core.LaunchTransitionEnded, "old-session")); ok {
		t.Fatal("another process ended the conversation")
	}
	if _, ok := ProposeEnd(running, process, Lifecycle{Session: "old-session", Transition: core.LaunchTransitionEnded, Starting: true}); ok {
		t.Fatal("a starting event took the end proposal")
	}
}

// Native decode_hook: compaction, clear and fork are starts, never
// startup-ready; a fork carries its reported context usage.
func TestClaudeStartupDecodesCompactionWithoutReadiness(t *testing.T) {
	compact := decodeStartup(lifecyclePayload(t, map[string]any{"hook_event_name": "SessionStart", "source": "compact", "session_id": "current"}))
	if compact.session != "current" || compact.transition != core.LaunchTransitionCompacted || compact.idle {
		t.Fatalf("compact start = %+v", compact)
	}
	clear := decodeStartup(lifecyclePayload(t, map[string]any{"hook_event_name": "SessionStart", "source": "clear", "session_id": "next"}))
	if clear.session != "next" || clear.transition != core.LaunchTransitionCleared || clear.idle {
		t.Fatalf("clear start = %+v", clear)
	}
	tokens := uint64(42)
	if fork := decodeStartup(lifecyclePayload(t, map[string]any{"hook_event_name": "SessionStart", "source": "fork",
		"session_id": "f", "context_tokens": tokens})); fork.session != "f" || fork.transition != core.LaunchTransitionForked ||
		fork.idle || fork.contextTokens == nil || *fork.contextTokens != tokens {
		t.Fatalf("fork start = %+v", fork)
	}
	startup := decodeStartup(lifecyclePayload(t, map[string]any{"hook_event_name": "SessionStart", "source": "startup", "session_id": "current"}))
	if !startup.idle || startup.transition != core.LaunchTransitionStarted {
		t.Fatalf("startup = %+v", startup)
	}
}
