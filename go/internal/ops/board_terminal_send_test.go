package ops

import (
	"slices"
	"testing"
)

func historySend(state string) *Object {
	return Obj("requestId", "r", "preparedAtMs", Num(10), "sender", Obj("identityId", "a"),
		"terminalSend", Obj("terminalId", "t", "memberId", "m", "line", "ls", "state", state, "expiresAtMs", Num(600_010), "settledAtMs", nil))
}

func TestATerminalSendThreadRereadsForANewRequestOrAWaitingLineOnly(t *testing.T) {
	if terminalSendFromHistory(Obj("requestId", "r", "preparedAtMs", Num(1))) != nil {
		t.Fatal("a history item without a terminal send is not one")
	}
	var sends terminalSends
	if !sends.due("a", nil, 0) {
		t.Fatal("first open")
	}
	sends.publish("a", []terminalSend{*terminalSendFromHistory(historySend("pending"))}, 0)
	switch {
	case sends.due("a", []string{"r"}, 1_000):
		t.Fatal("not before the interval")
	case !sends.due("a", []string{"r"}, terminalSendRereadMS):
		t.Fatal("a waiting line rereads")
	case sends.due("a", []string{"r", "new"}, 1_000):
		t.Fatal("once per interval")
	}
	sends.failed("a", terminalSendRereadMS)
	if sends.due("a", []string{"r", "new"}, terminalSendRereadMS+1) || len(sends.sends) != 1 {
		t.Fatal("a failed read keeps what was shown")
	}
	sends.publish("a", []terminalSend{*terminalSendFromHistory(historySend("denied"))}, 0)
	if sends.due("a", nil, 60_000) {
		t.Fatal("settled lines are not reread")
	}
	sends.answering, sends.stale = ptr("r"), true
	if sends.due("a", nil, 0) {
		t.Fatal("never while an answer is in flight")
	}
}

func TestTypedLinesShowEveryControlCharacterAsText(t *testing.T) {
	for line, want := range map[string]string{
		"a\tb\x1b[2J\r\u0085":  "a⇥b\\x1b[2J⏎\\u{85}",
		"  ls -a ":             "␠␠ls -a␠",
		"a\u202eb\u200b\ufeff": "a\\u{202e}b\\u{200b}\\u{feff}",
	} {
		if got := unitsText(visibleUnits(line)); got != want {
			t.Fatalf("%q: %q", line, got)
		}
	}
	var rows []string
	for _, row := range hardWrap(visibleUnits("ab\x1b"), 4) {
		rows = append(rows, unitsText(row))
	}
	if !slices.Equal(rows, []string{"ab", "\\x1b"}) {
		t.Fatalf("a stand-in stays whole: %q", rows)
	}
}
