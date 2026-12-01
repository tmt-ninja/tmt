package agy

import (
	"strings"
	"testing"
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
