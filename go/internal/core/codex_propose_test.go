package core

import "testing"

// The cases mirror native drivers/codex.rs tests
// an_embedded_compact_names_a_running_launch_owned_unnamed_key and
// provider_end_then_start_turns_over_the_same_embedded_process for the
// binding's own runtime.
func TestProposeCodexMatchesNativeForTheSameRuntime(t *testing.T) {
	process := ProcessIncarnation{PID: 20, StartIdentity: "embedded-launch"}
	owner := ProcessIncarnation{PID: 19, StartIdentity: "embedded-owner"}
	text := func(value string) *string { return &value }
	launched := BindingSessionState{RuntimeState: "running", LastTransition: text("started"), Runtime: &process, LaunchOwner: &owner}

	named, ok := launched.ProposeCodex(process, "thread", LaunchTransitionCompacted, true)
	if !ok || named.RuntimeState != "running" || *named.LastTransition != "compacted" || *named.ProviderSessionID != "thread" ||
		*named.LaunchOwner != owner || *named.Runtime != process {
		t.Fatalf("compact names the launch key: %+v %v", named, ok)
	}
	if _, ok := named.ProposeCodex(process, "thread", LaunchTransitionCompacted, true); !ok {
		t.Fatal("a compact of the named key is a transition")
	}
	if _, ok := launched.ProposeCodex(ProcessIncarnation{PID: 21, StartIdentity: "other"}, "thread", LaunchTransitionCompacted, true); ok {
		t.Fatal("another process")
	}
	replacement := launched
	replacement.LaunchOwner = nil
	if _, ok := replacement.ProposeCodex(process, "thread", LaunchTransitionCompacted, true); ok {
		t.Fatal("no launch owner")
	}
	providerEnd, ok := launched.ProposeCodex(process, "thread", LaunchTransitionEnded, false)
	if ok {
		t.Fatalf("an unnamed key does not end by a named session: %+v", providerEnd)
	}
	ended := launched
	ended.RuntimeState = "ended"
	if _, ok := ended.ProposeCodex(process, "thread", LaunchTransitionCompacted, true); ok {
		t.Fatal("ended process")
	}

	running := BindingSessionState{RuntimeState: "running", LastTransition: text("started"), Runtime: &process,
		ProviderSessionID: text("old-thread"), LaunchOwner: &owner}
	end, ok := running.ProposeCodex(process, "old-thread", LaunchTransitionEnded, false)
	if !ok || end.RuntimeState != "unknown" || *end.LastTransition != "ended" || *end.ProviderSessionID != "old-thread" {
		t.Fatalf("provider end: %+v %v", end, ok)
	}
	if again, ok := end.ProposeCodex(process, "old-thread", LaunchTransitionEnded, false); !ok || *again.LastTransition != "ended" ||
		again.RuntimeState != "unknown" {
		t.Fatalf("a repeated end recommits: %+v %v", again, ok)
	}
	for _, transition := range []LaunchTransition{LaunchTransitionStarted, LaunchTransitionResumed, LaunchTransitionCleared} {
		next, ok := end.ProposeCodex(process, "new-thread", transition, true)
		if !ok || next.RuntimeState != "running" || *next.ProviderSessionID != "new-thread" || *next.Runtime != process {
			t.Fatalf("%s after end: %+v %v", transition, next, ok)
		}
		if _, ok := next.ProposeCodex(process, "old-thread", LaunchTransitionEnded, false); ok {
			t.Fatalf("%s: the old thread's end", transition)
		}
		if _, ok := next.ProposeCodex(process, "old-thread", LaunchTransitionStarted, true); ok {
			t.Fatalf("%s: the old thread's start", transition)
		}
	}
	if _, ok := end.ProposeCodex(process, "old-thread", LaunchTransitionCompacted, true); ok {
		t.Fatal("a compact cannot reopen an ended conversation")
	}
	for _, transition := range []LaunchTransition{LaunchTransitionCleared, LaunchTransitionResumed} {
		next, ok := running.ProposeCodex(process, "new-thread", transition, true)
		if !ok || *next.LastTransition != string(transition) || *next.ProviderSessionID != "new-thread" || *next.LaunchOwner != owner {
			t.Fatalf("%s renames a live conversation: %+v %v", transition, next, ok)
		}
	}
	if _, ok := running.ProposeCodex(process, "new-thread", LaunchTransitionStarted, true); ok {
		t.Fatal("a startup of another conversation on a named key")
	}

	channel, ok := running.ProposeCodexChannel("old-thread", LaunchTransitionStarted)
	if !ok || *channel.LastTransition != "started" || channel.RuntimeState != "running" {
		t.Fatalf("a verified channel startup keeps the foreground: %+v %v", channel, ok)
	}
	if _, ok := end.ProposeCodexChannel("old-thread", LaunchTransitionStarted); ok {
		t.Fatal("a channel startup needs a running foreground")
	}
	if next, ok := running.ProposeCodexChannel("old-thread", LaunchTransitionCompacted); !ok || *next.LastTransition != "compacted" {
		t.Fatalf("a channel compact: %+v %v", next, ok)
	}
}
