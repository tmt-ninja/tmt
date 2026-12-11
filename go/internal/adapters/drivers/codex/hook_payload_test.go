package codex

import (
	"fmt"
	"strings"
	"testing"
)

func TestCodexLifecycleHookDecodesNativeTransitions(t *testing.T) {
	for _, test := range []struct {
		source string
		want   HookTransition
	}{
		{"startup", HookStarted}, {"resume", HookResumed}, {"clear", HookCleared}, {"compact", HookCompacted},
		{"fork", HookForked}, {"future-source", ""}, {"Fork", ""}, {"", ""},
	} {
		input := fmt.Appendf(nil, `{"hook_event_name":"SessionStart","source":%q,"session_id":"0199a213-81c0-7800-8aa1-bbab2a035a54","model":"gpt-5.4"}`, test.source)
		got, ok := DecodeLifecycleHook(input)
		if ok != (test.want != "") || ok && (got.Transition != test.want ||
			got.Session != "0199a213-81c0-7800-8aa1-bbab2a035a54" || got.Model == nil || *got.Model != "gpt-5.4") {
			t.Errorf("source %q: %+v, %t", test.source, got, ok)
		}
	}
	ended, ok := DecodeLifecycleHook([]byte(`{"hook_event_name":"SessionEnd","session_id":"opaque session","reason":"other"}`))
	if !ok || ended.Transition != HookEnded || ended.Session != "opaque session" {
		t.Fatalf("SessionEnd = %+v, %t", ended, ok)
	}
	for _, input := range []string{
		`{"hook_event_name":"SessionStart","session_id":"session"}`,
		`{"hook_event_name":"SessionEnd","session_id":" "}`,
		`{"hook_event_name":"SessionEnd","session_id":"s\n"}`,
		`{"hook_event_name":"SessionEnd","session_id":"s","model":123}`,
		`{"hook_event_name":"UserPromptSubmit","session_id":"s"}`,
		strings.Repeat(" ", hookInputLimit+1),
	} {
		if _, ok := DecodeLifecycleHook([]byte(input)); ok {
			t.Error("accepted an invalid lifecycle payload")
		}
	}
}

func TestCodexPromptTextIsOptionalAndTurnScoped(t *testing.T) {
	for _, tc := range []struct {
		event, field string
		want         *string
	}{
		{"UserPromptSubmit", `"typed prompt"`, new("typed prompt")},
		{"UserPromptSubmit", `""`, nil},
		{"UserPromptSubmit", `null`, nil},
		{"UserPromptSubmit", `123`, nil},
		{"Stop", `"ignored"`, nil},
	} {
		input := []byte(`{"hook_event_name":"` + tc.event + `","session_id":"session","turn_id":"turn","prompt":` + tc.field + `}`)
		event, ok := DecodeActivityHook(input)
		if !ok || (event.Prompt == nil) != (tc.want == nil) || tc.want != nil && *event.Prompt != *tc.want {
			t.Fatalf("%s: decoded %v, prompt %v", input, ok, event.Prompt)
		}
	}
}

func TestCodexActivityHookRequiresTurnCorrelation(t *testing.T) {
	for _, test := range []struct {
		event, extra string
		want         HookActivity
		model        string
	}{
		{"UserPromptSubmit", `,"turn_id":"turn","model":"gpt-5.4"`, HookTurnStarted, "gpt-5.4"},
		{"UserPromptSubmit", `,"turn_id":"turn","model":"gpt-5.4","agent_type":null`, HookTurnStarted, ""},
		{"Stop", `,"turn_id":"turn","model":42`, HookTurnEnded, ""},
		{"Stop", `,"turn_id":"turn","stop_hook_active":true`, HookContinuationEnded, ""},
		{"Stop", `,"turn_id":"turn","stop_hook_active":null`, 0, ""},
		{"Stop", "", 0, ""},
		{"Interrupt", `,"turn_id":"turn","model":"--option"`, HookTurnEnded, ""},
		{"Interrupt", `,"turn_id":"turn","agent_id":null`, 0, ""},
		{"Interrupt", `,"turn_id":"turn","agent_type":"reviewer"`, 0, ""},
		{"Interrupt", "", 0, ""},
		{"SubagentStop", `,"turn_id":"turn"`, 0, ""},
		{"Notification", `,"turn_id":"turn","notification_type":"permission_prompt"`, 0, ""},
	} {
		input := fmt.Appendf(nil, `{"hook_event_name":%q,"session_id":"opaque"%s}`, test.event, test.extra)
		got, ok := DecodeActivityHook(input)
		if ok != (test.want != 0) || ok && (got.Kind != test.want || got.Turn != "turn" || got.Session != "opaque" || got.Model != test.model) {
			t.Errorf("%s%s: %+v, %t", test.event, test.extra, got, ok)
		}
	}
}

func TestCodexDigestHookAcceptsOnlyUncontinuedStopWithTurn(t *testing.T) {
	for _, test := range []struct {
		event, fields string
		want          string
	}{
		{"Stop", `,"stop_hook_active":false,"turn_id":"turn"`, "opaque"},
		{"Stop", `,"stop_hook_active":true,"turn_id":"turn"`, ""},
		{"Stop", `,"turn_id":"turn"`, ""},
		{"Stop", `,"stop_hook_active":false`, ""},
		{"Stop", `,"stop_hook_active":false,"turn_id":""`, ""},
		{"Interrupt", `,"stop_hook_active":false,"turn_id":"turn"`, ""},
		{"SubagentStop", `,"stop_hook_active":false,"turn_id":"turn"`, ""},
	} {
		input := fmt.Appendf(nil, `{"hook_event_name":%q,"session_id":"opaque"%s}`, test.event, test.fields)
		if got := DigestHookSession(input); got != test.want {
			t.Errorf("%s%s: session=%q, want %q", test.event, test.fields, got, test.want)
		}
	}
}

func TestCodexStopBoundsFinalAtScalarBoundary(t *testing.T) {
	kept := strings.Repeat("x", 16*1024-2)
	final := kept + "界!"
	for _, event := range []string{"Stop", "Interrupt"} {
		input := fmt.Appendf(nil, `{"hook_event_name":%q,"session_id":"fixture","turn_id":"turn","last_assistant_message":%q}`, event, final)
		got, ok := DecodeActivityHook(input)
		if !ok {
			t.Fatalf("%s did not decode", event)
		}
		if event == "Stop" {
			if got.Interrupted || got.Final == nil || got.Final.Text != kept || got.Final.OriginalBytes != uint64(len(final)) {
				t.Fatal("Stop did not preserve the bounded final and original byte count")
			}
		} else if !got.Interrupted || got.Final != nil {
			t.Fatal("Interrupt imported a final response")
		}
	}
}

// A prompt's transcript_path is the source of the prompt's own usage reading
// (native consumption_locator at the prompt, provider_hook_command.rs
// :2847-2849), as a Stop's is the source of its follow-up. Other events
// carry none.
func TestCodexActivityHookCarriesThePromptsTranscriptPath(t *testing.T) {
	const head = `{"session_id":"60000000-0000-4000-8000-000000000001","turn_id":"turn-one",`
	for input, want := range map[string]string{
		head + `"hook_event_name":"UserPromptSubmit","transcript_path":"/s/rollout.jsonl"}`:              "/s/rollout.jsonl",
		head + `"hook_event_name":"UserPromptSubmit"}`:                                                   "",
		head + `"hook_event_name":"UserPromptSubmit","transcript_path":""}`:                              "",
		head + `"hook_event_name":"UserPromptSubmit","transcript_path":7}`:                               "",
		head + `"hook_event_name":"Stop","stop_hook_active":false,"transcript_path":"/s/rollout.jsonl"}`: "/s/rollout.jsonl",
		head + `"hook_event_name":"Interrupt","transcript_path":"/s/rollout.jsonl"}`:                     "",
	} {
		event, ok := DecodeActivityHook([]byte(input))
		if !ok {
			t.Errorf("DecodeActivityHook(%s) refused", input)
			continue
		}
		got := ""
		if event.Transcript != nil {
			got = *event.Transcript
		}
		if got != want {
			t.Errorf("DecodeActivityHook(%s).Transcript = %q, want %q", input, got, want)
		}
	}
}
