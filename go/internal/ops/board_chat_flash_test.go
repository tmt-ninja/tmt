package ops

import (
	"strings"
	"testing"
)

// An answer that comes into the chat in front of the person is never unread,
// in no frame between Core's list, the chat and the write that says so (#9562).
func TestAnAnswerInTheOpenChatNeverCountsAsUnread(t *testing.T) {
	frozenNowMS = 1_791_600_000_000
	t.Cleanup(func() { frozenNowMS = 0 })
	for _, c := range []struct {
		name string
		away func(*boardApp)
		want bool
	}{
		{name: "reads the chat"},
		{"board in the background", func(a *boardApp) { a.unread.unfocused = true }, true},
		{"the list has the keys", func(a *boardApp) { a.focus = 0 }, true},
		{"reads further up", func(a *boardApp) { a.conversation.sessions[*a.conversation.active].follow = false }, true},
		{"another chat", func(a *boardApp) { a.conversation.active = ptr(keyOf(a.view.meID, "another")) }, true},
	} {
		a := chatCase(t, "chat-fallback", boardLooks()[0].look)
		a.focus = 1
		actor := *a.view.meID
		screenOf(a, 160, 44)
		a.unreadDrawn()
		if c.away != nil {
			c.away(a)
		}
		frozenNowMS += 5_000
		a.nowMS = frozenNowMS
		answer := func(acknowledged bool) *Object {
			return Obj("items", []any{Obj("requestId", "late", "kind", "request", "sender", Obj("identityId", actor), "recipientId", sceneMember,
				"answeredAtMs", Num(frozenNowMS-500), "answer", "final", "revision", Num(2), "acknowledged", acknowledged)}, "nextBefore", nil)
		}
		testLeadPages(t, a, actor, Obj("items", []any{}, "nextBefore", nil), answer(false))
		counts := func(when string, want bool) {
			t.Helper()
			if got := a.unreadCount(sceneMember).total > 0; got != want || a.unreadIdentities()[sceneMember] != want {
				t.Errorf("%s, %s: unread %v, want %v", c.name, when, got, want)
			}
		}
		counts("in Core's list before the chat has it", c.want)
		if c.want {
			continue
		}
		a.unread.displayed = []answerBody{{actor: actor, member: sceneMember, request: "late", kind: answerFinal, revision: ptr(uint64(2))}}
		a.nowMS += 60_000
		counts("in the chat", false)
		a.unread.displayed = nil
		a.unread.writer.seen(actor, *a.unreadPage().answer(sceneMember, "late"))
		counts("on its way to Core", false)
		a.unread.writer.updates = nil
		counts("in no chat after its time", true)
		if a.unread.local.mark(actor, *a.unreadPage().answer(sceneMember, "late")) != nil {
			t.Fatal("no mark")
		}
		a.unread.displayed = []answerBody{{actor: actor, member: sceneMember, request: "late", kind: answerFinal, revision: ptr(uint64(2))}}
		counts("marked unread by the person", true)
	}
}

// What the person sent now is delivered in the footer: the same frame offers no
// Send now, also when an older read of the messages comes after it (#9562).
func TestDeliveredAndSendNowNeverStandTogether(t *testing.T) {
	const waiting = `{"state":"not_sent","canSendNow":true,"reason":{"text":"queued, the agent could not be reached"}}`
	for _, restored := range []bool{false, true} {
		a := chatCase(t, "chat-fallback", boardLooks()[0].look)
		if restored {
			a.conversation.sessions = nil
			screenOf(a, 120, 40)
		}
		read := func() {
			send, err := Decode([]byte(`{"requestId":"` + sentRequest + `","preparedAtMs":1,"text":"hello","truncated":false,"messageState":` + waiting + `}`))
			if err != nil {
				t.Fatal(err)
			}
			a.applySent(sentKey(*a.conversationFinals()), []*Object{send.(*Object)}, nil)
		}
		read()
		if got := screenOf(a, 120, 40); !strings.Contains(got, "Send now") {
			t.Fatalf("restored %v: no Send now:\n%s", restored, got)
		}
		a.jobs = nil
		a.pressSendNow()
		runJobs(t, a, fakeTMT(t, `case "$1" in send-now) echo '{}';; *) cat >/dev/null; echo '{"requestId":"`+sentRequest+`","messageState":{"state":"delivered","canSendNow":false,"reason":{"text":"delivered"}}}';; esac`))
		if a.notice == nil || !strings.Contains(a.notice.text, "delivered") {
			t.Fatalf("notice = %+v", a.notice)
		}
		for _, when := range []string{"at once", "after an older read"} {
			if got := screenOf(a, 120, 40); strings.Contains(got, "Send now") || strings.Contains(got, "could not be reached") {
				t.Errorf("restored %v, %s:\n%s", restored, when, got)
			}
			read()
		}
	}
}
