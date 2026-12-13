package agy

import (
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// Match native drivers/agy.rs's Stop, continuation and canceled vectors, plus
// the shape constraints in parse_main_payload and Payload::is_stop.
func TestAgyDigestHookAcceptsOnlyEligibleMainStop(t *testing.T) {
	const base = `"conversationId":"thread"`
	for _, tc := range []struct {
		name, fields string
		want         bool
	}{
		{"native main stop", `"executionNum":1,"terminationReason":"NO_TOOL_CALL","fullyIdle":true,"finalModelOutput":"Done!"`, true},
		{"explicit Stop and absent idle", `"hookEventName":"Stop","executionNum":null`, true},
		{"optional null", `"fullyIdle":null,"invocationNum":null,"parentConversationId":null,"terminationReason":"done"`, true},
		{"empty parent", `"parentConversationId":"","isBattleMode":false,"fullyIdle":true`, true},
		{"continuation false", `"executionNum":1,"continuationActive":false`, true},
		{"continuation string", `"executionNum":1,"continuationActive":"true"`, true},
		{"continuation number", `"executionNum":1,"continuationActive":1`, true},
		{"continuation true", `"executionNum":1,"continuationActive":true`, false},
		{"canceled", `"fullyIdle":true,"terminationReason":"USER_CANCELED"`, false},
		{"nonidle", `"executionNum":1,"fullyIdle":false`, false},
		{"subagent", `"executionNum":1,"parentConversationId":"parent"`, false},
		{"battle", `"executionNum":1,"isBattleMode":true`, false},
		{"other event", `"executionNum":1,"hookEventName":"PreInvocation"`, false},
		{"Stop label alone", `"hookEventName":"Stop"`, false},
		{"invocation", `"executionNum":1,"invocationNum":0`, false},
		{"tool present", `"executionNum":1,"toolCall":null`, false},
		{"model present", `"executionNum":1,"modelOutput":false`, false},
		{"thinking present", `"executionNum":1,"modelThinking":null`, false},
		{"null battle flag", `"executionNum":1,"isBattleMode":null`, false},
		{"malformed idle", `"executionNum":1,"fullyIdle":"true"`, false},
		{"malformed source", `"executionNum":1,"transcriptPath":42`, false},
		{"malformed invocation", `"executionNum":1,"invocationNum":-1`, false},
		{"duplicate field", `"executionNum":1,"executionNum":null`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := DigestHookSession([]byte("{" + base + "," + tc.fields + "}"))
			want := ""
			if tc.want {
				want = "thread"
			}
			if got != want {
				t.Fatalf("session = %q, want %q", got, want)
			}
		})
	}
}

func TestAgyDigestHookSessionBoundsAndTypes(t *testing.T) {
	const valid = `{"conversationId":" exact thread ","fullyIdle":true}`
	padded := valid + strings.Repeat(" ", digestHookInputLimit-len(valid))
	if got := DigestHookSession([]byte(padded)); got != " exact thread " {
		t.Fatalf("bounded session = %q", got)
	}
	for _, body := range []string{
		padded + " ", `{"fullyIdle":true}`, `{"conversationId":null,"fullyIdle":true}`,
		`{"conversationId":"  ","fullyIdle":true}`, `{"conversationId":"line\nfeed","fullyIdle":true}`,
		`{"conversationId":"` + strings.Repeat("é", 129) + `","fullyIdle":true}`,
		valid + "{}", `{"conversationId":"thread","executionNum":`, "\xff",
	} {
		if got := DigestHookSession([]byte(body)); got != "" {
			t.Fatalf("malformed payload of length %d selected %q", len(body), got)
		}
	}
}

func TestAgyDigestHookMatchesNativeSerdeFieldSemantics(t *testing.T) {
	for _, input := range []string{
		`{"conversationId":"thread","fullyIdle":true,"future":1,"future":"\uD800"}`,
		`{"conversationId":"thread","modelName":1e999,"executionNum":"\uD800"}`,
		`["thread",null,null,null,null,null,false,null,"done"]`,
	} {
		if got := DigestHookSession([]byte(input)); got != "thread" {
			t.Fatalf("native payload %q selected %q", input, got)
		}
	}
	for _, input := range []string{
		`{"conversationId":"thread","fullyIdle":true,"continuationActive":"\uD800"}`,
		`["thread",null,null,null,null,null,null,null,"done"]`,
		`["thread",null,null,null,null,null,false,null,"done",null,null,null,null,null,null,null,null,true]`,
	} {
		if got := DigestHookSession([]byte(input)); got != "" {
			t.Fatalf("invalid native payload %q selected %q", input, got)
		}
	}
}

func TestAgyDigestTurnEncodesNativeContinueBytes(t *testing.T) {
	const want = `{"decision":"continue","reason":"Keep <this> & \"that\".\n次"}`
	if got := string(EncodeDigestTurn("Keep <this> & \"that\".\n次")); got != want {
		t.Fatalf("continue bytes = %q, want %q", got, want)
	}
	boundary := strings.Repeat("é", digestOutputLimit/2)
	if got := string(EncodeDigestTurn(boundary)); got != `{"decision":"continue","reason":"`+boundary+`"}` {
		t.Fatalf("exact byte limit was refused or changed: %d bytes", len(got))
	}
	for _, reason := range []string{"", boundary + "x", "\xff"} {
		if got := EncodeDigestTurn(reason); got != nil {
			t.Fatalf("invalid reason of length %d produced %d bytes", len(reason), len(got))
		}
	}
}

// Mirrors native decode_turn and the continuation detection in decode_activity.
func TestAgyStopCaptureMatchesNativeTurnEvidence(t *testing.T) {
	const session = "thread"
	const base = "{" + `"conversationId":"thread","executionNum":null`
	answer := &core.HookFinalText{Text: "Done!", OriginalBytes: 5}
	for _, tc := range []struct {
		name, fields string
		want         StopCapture
	}{
		{"camelCase takes precedence", `,"transcriptPath":"new.jsonl","transcript_path":"old.jsonl","finalModelOutput":"Done!"`,
			StopCapture{Session: session, Final: answer, Transcript: new("new.jsonl")}},
		{"empty camelCase still takes precedence", `,"transcriptPath":"","transcript_path":"old.jsonl"`,
			StopCapture{Session: session, Transcript: new("")}},
		{"null camelCase falls back", `,"transcriptPath":null,"transcript_path":"old.jsonl"`,
			StopCapture{Session: session, Transcript: new("old.jsonl")}},
		{"non-string final", `,"finalModelOutput":{"text":"ignored"}`, StopCapture{Session: session}},
		{"empty final", `,"finalModelOutput":""`, StopCapture{Session: session}},
		{"continuation retains capture", `,"continuationActive":true,"finalModelOutput":"Done!"`,
			StopCapture{Session: session, Continuation: true, Final: answer}},
		{"string is not continuation", `,"continuationActive":"true"`, StopCapture{Session: session}},
		{"nonidle still captures", `,"fullyIdle":false,"finalModelOutput":"Done!"`, StopCapture{Session: session, Final: answer}},
		{"interruption drops final and transcript", `,"terminationReason":"USER_CANCELED","continuationActive":true,"finalModelOutput":"Done!","transcriptPath":"new.jsonl"`,
			StopCapture{Session: session, Interrupted: true, Continuation: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := DecodeStopCapture([]byte(base + tc.fields + "}"))
			if !ok || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("capture = %+v, %t, want %+v", got, ok, tc.want)
			}
		})
	}
	for _, fields := range []string{
		`,"parentConversationId":"parent"`, `,"isBattleMode":true`,
		`,"hookEventName":"SessionStart"`, `,"transcriptPath":42`, `,"toolCall":null`,
	} {
		if got, ok := DecodeStopCapture([]byte(base + fields + "}")); ok || got != (StopCapture{}) {
			t.Fatalf("non-main or malformed Stop %q returned %+v", fields, got)
		}
	}
}

func TestAgyStopCaptureBoundsFinalOnScalarBoundary(t *testing.T) {
	const limit = 16 * 1024
	for _, tc := range []struct{ answer, kept string }{
		{strings.Repeat("x", limit-2) + "🦀tail", strings.Repeat("x", limit-2)},
		{strings.Repeat("x", limit-4) + "🦀", strings.Repeat("x", limit-4) + "🦀"},
	} {
		raw := `{"conversationId":"thread","fullyIdle":true,"finalModelOutput":"` + tc.answer + `"}`
		got, ok := DecodeStopCapture([]byte(raw))
		want := core.HookFinalText{Text: tc.kept, OriginalBytes: uint64(len(tc.answer))}
		if !ok || got.Final == nil || *got.Final != want {
			t.Fatalf("final text bound for %d original bytes did not match %d retained bytes", len(tc.answer), len(tc.kept))
		}
		if got, ok := DecodeStopCapture([]byte(raw + strings.Repeat(" ", digestHookInputLimit))); ok || got != (StopCapture{}) {
			t.Fatal("over-limit Stop payload produced evidence")
		}
	}
}

// Native drivers/agy.rs::session_start_and_pre_invocation_and_stop_decode_cleanly
// and the provider's concrete_model rules share this main-event boundary.
func TestAgyStartupMatchesNativeShapeAndModel(t *testing.T) {
	const session = "50fec1a2-581c-4adc-924d-15c31cef4da4"
	for _, tc := range []struct {
		name, fields, model string
		transition          StartupTransition
	}{
		{"unnamed", `,"modelName":"claude-opus-4-6","transcriptPath":"/unused"`, "claude-opus-4-6", StartupStarted},
		{"named", `,"hookEventName":"SessionStart","modelName":" Gemini 2.5 Pro (High) "`, "gemini-2.5-pro-high", StartupStarted},
		{"concrete preserved", `,"modelName":"Claude/Model[1m]@latest"`, "Claude/Model[1m]@latest", StartupStarted},
		{"malformed display", `,"modelName":"Claude [High]"`, "", StartupStarted},
		{"non-string model", `,"modelName":{"name":"some-model"}`, "", StartupStarted},
		{"null optionals", `,"invocationNum":null,"fullyIdle":null,"terminationReason":null`, "", StartupStarted},
		{"first invocation", `,"invocationNum":1,"modelName":"auto","lastUserInput":"hello world"`, "", StartupResumed},
		{"named first invocation", `,"hookEventName":"PreInvocation","invocationNum":1,"modelName":"gemini-2.5-pro"`, "gemini-2.5-pro", StartupResumed},
		{"later invocation", `,"invocationNum":2`, "", ""},
		{"zero invocation", `,"invocationNum":0`, "", StartupResumed},
		{"post-tool invocation", `,"invocationNum":1,"initialNumSteps":13`, "", ""},
		{"wrong named invocation", `,"hookEventName":"SessionStart","invocationNum":1`, "", ""},
		{"stop", `,"terminationReason":"NO_TOOL_CALL","executionNum":1,"fullyIdle":true`, "", ""},
		{"stop event", `,"hookEventName":"Stop"`, "", ""},
		{"execution present", `,"executionNum":null`, "", ""},
		{"thinking present", `,"modelThinking":null`, "", ""},
		{"output present", `,"modelOutput":null`, "", ""},
		{"tool present", `,"toolCall":null`, "", ""},
		{"subagent", `,"parentConversationId":"parent"`, "", ""},
		{"battle", `,"isBattleMode":true`, "", ""},
		{"duplicate model", `,"modelName":"one","modelName":"two"`, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := DecodeStartup([]byte(`{"conversationId":"` + session + `"` + tc.fields + `}`))
			var want Startup
			if tc.transition != "" {
				want.Session, want.Transition = session, tc.transition
				if tc.model != "" {
					want.Model = &tc.model
				}
			}
			if ok != (tc.transition != "") || !reflect.DeepEqual(got, want) {
				t.Fatalf("startup = %+v, %t, want %+v", got, ok, want)
			}
		})
	}
	if _, ok := DecodeStartup([]byte(`{"conversationId":"` + session + `"}` + strings.Repeat(" ", digestHookInputLimit))); ok {
		t.Fatal("oversized startup accepted")
	}
}

func TestAgyZeroBasedPreInvocation(t *testing.T) {
	for _, name := range []string{"", `"hookEventName":"PreInvocation",`} {
		got, ok := DecodePreInvocation([]byte(`{"conversationId":"s",` + name + `"invocationNum":0,"initialNumSteps":10,"lastUserInput":"hello"}`))
		if !ok || got.Session != "s" || got.Invocation != 1 || got.Prompt == nil || *got.Prompt != "hello" || got.QueuedInput != nil {
			t.Fatalf("zero invocation: %+v %v", got, ok)
		}
	}
}

func TestAgyPreInvocationMatchesNativePromptShape(t *testing.T) {
	for _, tc := range []struct {
		name, fields  string
		invocation    uint64
		model, prompt string
	}{
		{"named first", `"hookEventName":"PreInvocation","invocationNum":1,"lastUserInput":"hello world","modelName":"auto"`, 1, "", "hello world"},
		{"unnamed first", `"invocationNum":1,"modelName":"Gemini 2.5 Pro (High)"`, 1, "gemini-2.5-pro-high", ""},
		{"empty prompt", `"invocationNum":1,"lastUserInput":""`, 1, "", ""},
		{"whitespace retained", `"invocationNum":1,"lastUserInput":" "`, 1, "", " "},
		{"first post-tool call", `"hookEventName":"PreInvocation","invocationNum":1,"initialNumSteps":13,"lastUserInput":"candidate"`, 2, "", "candidate"},
		{"later tool completion", `"invocationNum":2,"lastUserInput":"candidate","modelName":"gemini-2.5-pro"`, 2, "gemini-2.5-pro", "candidate"},
		{"null optional fields", `"invocationNum":1,"fullyIdle":null,"terminationReason":null,"lastUserInput":null`, 1, "", ""},
		{"ordinal overflow", `"invocationNum":18446744073709551615,"initialNumSteps":3`, 0, "", ""},
		{"negative steps", `"invocationNum":0,"initialNumSteps":-1`, 0, "", ""},
		{"negative", `"invocationNum":-1`, 0, "", ""},
		{"session start", `"hookEventName":"SessionStart","invocationNum":1`, 0, "", ""},
		{"subagent", `"invocationNum":1,"parentConversationId":"parent"`, 0, "", ""},
		{"battle", `"invocationNum":1,"isBattleMode":true`, 0, "", ""},
		{"tool present", `"invocationNum":1,"toolCall":null`, 0, "", ""},
		{"model output present", `"invocationNum":1,"modelOutput":null`, 0, "", ""},
		{"thinking present", `"invocationNum":1,"modelThinking":null`, 0, "", ""},
		{"execution present", `"invocationNum":1,"executionNum":null`, 0, "", ""},
		{"termination", `"invocationNum":1,"terminationReason":"done"`, 0, "", ""},
		{"idle present", `"invocationNum":1,"fullyIdle":false`, 0, "", ""},
		{"malformed prompt", `"invocationNum":1,"lastUserInput":42`, 0, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := DecodePreInvocation([]byte(`{"conversationId":"agy-session",` + tc.fields + `}`))
			var want PreInvocation
			if tc.invocation > 0 {
				want.Session, want.Invocation = "agy-session", tc.invocation
			}
			if tc.model != "" {
				want.Model = &tc.model
			}
			if tc.invocation > 1 && tc.prompt != "" {
				want.QueuedInput = &tc.prompt
			} else if tc.prompt != "" {
				want.Prompt = &tc.prompt
			}
			if ok != (tc.invocation > 0) || !reflect.DeepEqual(got, want) {
				t.Fatalf("PreInvocation = %+v, %t, want %+v", got, ok, want)
			}
		})
	}
}

func TestAgyToolActivityMatchesNativeFormShape(t *testing.T) {
	const head = `{"conversationId":"c1","hookEventName":"PreToolUse","toolCall":`
	got, ok := DecodeToolActivity([]byte(head + `{"id":"call_1","name":"ask_question","args":{"questions":[
		{"question":"Which?","options":["A","B"]},{"question":"Which ones?","is_multi_select":true,"options":[]}]}}}`))
	if !ok || got.Session != "c1" || got.ToolUseID == nil || *got.ToolUseID != "call_1" || got.Form == nil ||
		got.Form.Kind != core.FormQuestion || got.Form.Truncated || len(got.Form.Questions) != 2 ||
		got.Form.Questions[0].Text != "Which?" || got.Form.Questions[0].Choice != core.FormSingle ||
		got.Form.Questions[0].Options[0].Label != "A" || !got.Form.Questions[0].FreeText ||
		got.Form.Questions[1].Choice != core.FormMultiple || got.Form.Questions[1].Options == nil || !got.Form.Questions[1].FreeText {
		t.Fatalf("question = %+v, %t", got, ok)
	}
	question := `{"question":"` + strings.Repeat("界", 900) + `","options":["` + strings.Repeat("界", 100) + `"` + strings.Repeat(`,"x"`, 8) + `]}`
	many := head + `{"id":"` + strings.Repeat("x", 257) + `","name":"ask_question","args":{"questions":[` + question + strings.Repeat(","+question, 3) + `,false]}}}`
	got, ok = DecodeToolActivity([]byte(many))
	if !ok || got.ToolUseID != nil || !got.Form.Truncated || len(got.Form.Questions) != 4 ||
		len(got.Form.Questions[0].Text) != 2046 || len(got.Form.Questions[0].Options) != 8 ||
		len(got.Form.Questions[0].Options[0].Label) != 255 {
		t.Fatalf("bounded question = %+v, %t", got, ok)
	}
	for _, suffix := range []string{`"toolCall":null`, `"toolCall":{"name":"run_command"}`} {
		got, ok := DecodeToolActivity([]byte(`{"conversationId":"c1","hookEventName":"PostToolUse",` + suffix + `}`))
		if !ok || got.Form != nil || got.Session != "c1" {
			t.Fatalf("tool completion = %+v, %t", got, ok)
		}
	}
	for _, data := range []string{
		head + `{"name":"run_command"}}`, head + `{"name":"ask_question","args":{"questions":[]}}}`,
		head + `{"name":"ask_question","args":{"questions":[{"question":"q","options":[null]}]}}}`,
		head + `{"name":"ask_question","args":{"questions":[{"question":"q","options":[]}]}},"isBattleMode":true}`,
		head + `{"name":"ask_question","args":{"questions":[{"question":"q","options":[]}]}},"parentConversationId":"p"}`,
		`{"conversationId":"c1","hookEventName":"PostToolUse"}`,
		many + strings.Repeat(" ", digestHookInputLimit),
	} {
		if _, ok := DecodeToolActivity([]byte(data)); ok {
			t.Fatalf("admitted excluded tool callback of %d bytes", len(data))
		}
	}
}

// Native agy.rs hook_event_name and launch.rs from_hook_name: the learning
// event of a payload is named without admitting it.
func TestAgyHookEventNameNamesTheLearningEventOnly(t *testing.T) {
	for _, tc := range []struct{ input, name, event string }{
		{`{"hookEventName":"PostToolUse","conversationId":""}`, "PostToolUse", "activity_session:PostToolUse"},
		{`{"hookEventName":"Stop"}`, "Stop", "turn:Stop"},
		{`{"hookEventName":"PreToolUse"}`, "PreToolUse", "unknown"},
		{`{"hookEventName":"Mystery","conversationId":"thread"}`, "Mystery", "unknown"},
		{`{"hookEventName":1}`, "", "unknown"},
		{`not json`, "", "unknown"},
		{`{"hookEventName":"` + strings.Repeat("x", digestHookInputLimit) + `"}`, "", "unknown"},
	} {
		name := HookEventName([]byte(tc.input))
		if name != tc.name || core.HookLearningEvent(name) != tc.event {
			t.Fatalf("%.40s: name %q event %q, want %q %q", tc.input, name, core.HookLearningEvent(name), tc.name, tc.event)
		}
	}
}
