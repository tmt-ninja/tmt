package pi

import (
	"encoding/json"
	"strings"
	"testing"
)

const hookFixtureSession = "33333333-3333-4333-8333-333333333333"

func decodeFixtureHook(t *testing.T, event HookKind, fields map[string]any) Hook {
	t.Helper()
	payload := map[string]any{"event": event, "session_id": hookFixtureSession}
	for key, value := range fields {
		payload[key] = value
	}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	hook, ok := DecodeHook(body)
	if !ok || hook.Kind != event || hook.Session != hookFixtureSession {
		t.Fatalf("decode %s: %+v, %t", event, hook, ok)
	}
	return hook
}

// Native drivers/pi.rs::hooks_decode_lifecycle_and_activity_and_transcript_usage.
func TestPiHookLifecycleAndActivity(t *testing.T) {
	for _, sample := range []struct {
		reason string
		want   HookTransition
	}{
		{"", HookStarted}, {"startup", HookStarted}, {"reload", HookStarted},
		{"resume", HookResumed}, {"new", HookCleared}, {"fork", HookForked}, {"future-reason", HookStarted},
	} {
		args := map[string]any{"model": "claude-sonnet-4-5"}
		if sample.reason != "" {
			args["reason"] = sample.reason
		}
		hook := decodeFixtureHook(t, HookSessionStart, args)
		if hook.StartupReady || hook.Transition != sample.want || hook.Model != "claude-sonnet-4-5" {
			t.Fatalf("start %q: %+v", sample.reason, hook)
		}
		args["startup_ready"] = true
		hook = decodeFixtureHook(t, HookSessionStart, args)
		if hook.StartupReady != (sample.reason == "startup") || hook.Transition != sample.want {
			t.Fatalf("ready %q: %+v", sample.reason, hook)
		}
	}
	for _, sample := range []struct {
		event HookKind
		want  HookActivity
	}{
		{HookBeforeAgent, HookTurnStarted}, {HookPromptStart, HookInputPrompt},
		{HookPromptEnd, HookToolEnded}, {HookAgentSettled, HookTurnEnded}, {HookModelSelect, ""},
	} {
		hook := decodeFixtureHook(t, sample.event, map[string]any{"model": "gemini-4-hydrogen"})
		if hook.Activity != sample.want || hook.Model != "gemini-4-hydrogen" ||
			hook.InitialPrompt || hook.Transition != "" || hook.StartupReady {
			t.Fatalf("activity %s: %+v", sample.event, hook)
		}
	}
	if prompt := decodeFixtureHook(t, HookPromptStart, map[string]any{"startup_ready": true}); !prompt.InitialPrompt {
		t.Fatal("initial UI prompt lost its startup flag")
	}
	if idle := decodeFixtureHook(t, HookPromptEnd, map[string]any{"idle": true}); idle.Activity != HookTurnEnded {
		t.Fatal("an idle UI prompt end must decode as turn ended")
	}
	if end := decodeFixtureHook(t, HookSessionShutdown, nil); end.Transition != HookEnded || end.Activity != "" {
		t.Fatalf("shutdown: %+v", end)
	}
}

// Native drivers/pi.rs::prompt_text_and_settled_final_text_respect_bounds_abort_and_tool_turns.
func TestPiHookPromptAndSettledFinal(t *testing.T) {
	for _, text := range []string{"hello pi", ""} {
		hook := decodeFixtureHook(t, HookBeforeAgent, map[string]any{"prompt": text})
		if hook.Prompt != text || hook.Turn != nil {
			t.Fatalf("prompt: %+v", hook)
		}
	}

	const path = "/tmp/session.jsonl"
	plain := decodeFixtureHook(t, HookAgentSettled, map[string]any{"session_file": path, "final_text": "All done"})
	if plain.Turn == nil || plain.Turn.Interrupted || plain.Turn.Final == nil ||
		plain.Turn.Final.Text != "All done" || plain.Turn.Final.OriginalBytes != 8 ||
		plain.SourcePath == nil || *plain.SourcePath != path {
		t.Fatalf("normal turn: %+v", plain)
	}
	kept := strings.Repeat("a", hookFinalLimit)
	truncated := decodeFixtureHook(t, HookAgentSettled, map[string]any{
		"final_text": kept, "final_text_bytes": hookFinalLimit + 250,
	})
	if final := truncated.Turn.Final; final == nil || final.Text != kept || final.OriginalBytes != hookFinalLimit+250 {
		t.Fatal("provider truncation provenance was lost")
	}
	kept = kept[:hookFinalLimit-2]
	raw := kept + "🦀tail"
	bounded := decodeFixtureHook(t, HookAgentSettled, map[string]any{"final_text": raw, "final_text_bytes": 1})
	if final := bounded.Turn.Final; final == nil || final.Text != kept || final.OriginalBytes != uint64(len(raw)) {
		t.Fatal("invalid provenance did not fall back to scalar-safe truncation")
	}
	tool := decodeFixtureHook(t, HookAgentSettled, map[string]any{"session_file": path})
	if tool.Turn == nil || tool.Turn.Interrupted || tool.Turn.Final != nil || tool.SourcePath == nil {
		t.Fatal("tool-only turn lost its source or gained a final")
	}
	aborted := decodeFixtureHook(t, HookAgentSettled, map[string]any{
		"session_file": path, "aborted": true, "final_text": "must be ignored",
	})
	if aborted.Turn == nil || !aborted.Turn.Interrupted || aborted.Turn.Final != nil || aborted.SourcePath != nil {
		t.Fatal("aborted turn retained final or transcript evidence")
	}
}

// Decoder assertions from drivers/pi.rs::placeholder_models_are_rejected_and_omitted_on_resume.
func TestPiHookOmitsPlaceholderModels(t *testing.T) {
	for _, event := range []HookKind{HookSessionStart, HookBeforeAgent} {
		for _, model := range []string{"unknown", "Unknown", "auto", "AUTO", "default", "DEFAULT", "??", "-model"} {
			if hook := decodeFixtureHook(t, event, map[string]any{"model": model}); hook.Model != "" {
				t.Fatalf("%s accepted placeholder %q", event, model)
			}
		}
	}
	if hook := decodeFixtureHook(t, HookModelSelect, map[string]any{"model": "  claude-sonnet-4-5  "}); hook.Model != "claude-sonnet-4-5" {
		t.Fatalf("trimmed model: %+v", hook)
	}
}

func TestPiHookPinsWireBounds(t *testing.T) {
	const body = `{"event":"session_start","session_id":"fixture","extra":true}`
	limit := body + strings.Repeat(" ", hookInputLimit-len(body))
	if got, ok := DecodeHook([]byte(limit)); !ok || got.Session != "fixture" {
		t.Fatal("valid maximum-size payload or forward-compatible field was refused")
	}
	for _, bad := range []string{
		limit + " ", `[{}`, `{"event":"future","session_id":"fixture"}`,
		`{"event":"session_start","session_id":"\t"}`, `{"event":"session_start","session_id":"abc\u0085"}`,
		`{"event":"session_start","session_id":"` + strings.Repeat("x", 257) + `"}`,
		`{"event":"session_start","session_id":"fixture","idle":null}`,
		`{"event":"agent_settled","session_id":"fixture","final_text_bytes":-1}`,
		`{"event":"session_start","session_id":"` + "\xff" + `"}`,
	} {
		if _, ok := DecodeHook([]byte(bad)); ok {
			t.Fatal("malformed or oversized Pi payload was admitted")
		}
	}
}
