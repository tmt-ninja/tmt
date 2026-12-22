package ops

import (
	"strings"
	"testing"
)

// A queued request is not in the committed conversation yet. Its preview is
// the whole prompt unless Core cut it, so nothing warns that text is missing
// (#8704).
func TestSentTextWarnsOnlyWhenSourceIsIncomplete(t *testing.T) {
	long := strings.Repeat("字", 300)
	cut := strings.Repeat("字", sentPreview)
	const sender, agent = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	item := `{"requestId":"r1","kind":"request","preparedAtMs":1,"sender":{"identityId":"` + sender + `"},"recipientId":"` + agent + `","preview":"%"}`
	for _, c := range []struct {
		name, preview, full, want string
		streamed, truncated       bool
		shows                     int
	}{
		{name: "short", preview: "check this", want: "check this"},
		{name: "long", preview: cut, full: long, want: long, shows: 1},
		{name: "streamed", preview: cut, streamed: true, want: cut + "…"},
		{name: "expired", preview: cut, want: cut + "…", truncated: true, shows: 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			core := fakeTMT(t, "cat >/dev/null; printf '%s\\n' '{\"items\":["+strings.Replace(item, "%", c.preview, 1)+"]}'")
			shows := 0
			texts := &sentTexts{known: map[string]*string{}}
			sends, err := sentKey{sender, agent}.readWith(core, texts, func(string) bool { return c.streamed }, func(string) (any, *SquadError) {
				shows++
				if c.full == "" {
					return Obj("prompt", Obj("status", "expired")), nil
				}
				return Obj("prompt", Obj("status", "retained", "message", c.full)), nil
			})
			if err != nil || len(sends) != 1 {
				t.Fatalf("sends = %v, %v", sends, err)
			}
			text, _ := Str(sends[0].Get("text"))
			if text != c.want || sends[0].Get("truncated") != c.truncated || shows != c.shows {
				t.Fatalf("text = %q truncated = %v shows = %d", text, sends[0].Get("truncated"), shows)
			}
		})
	}
}

// A kept request that can still go waits; only a refused one failed (#8703).
func TestQueuedRequestIsNotMarkedFailed(t *testing.T) {
	state := func(text string, sendNow bool) *deliveryFeedback {
		return messageState(Obj("messageState", Obj("state", "not_sent", "canSendNow", sendNow, "reason", Obj("text", text))))
	}
	if got := state("queued, the agent could not be reached", true).String(); got != "○ queued, the agent could not be reached" {
		t.Errorf("queued = %q", got)
	}
	if got := state("not sent, nothing reached the agent", false).String(); got != "✕ not sent, nothing reached the agent" {
		t.Errorf("refused = %q", got)
	}
}

// Send now's result, the message above it and the action change together, and
// a held answer ends "not sent" even before the sends are read again (#8710).
func TestAnswerEndsNotSentAndSendNowTogether(t *testing.T) {
	draw := func(a *boardApp) string { return screenOf(a, 120, 40) }
	check := func(t *testing.T, a *boardApp) {
		t.Helper()
		got := draw(a)
		if strings.Contains(got, "could not be reached") || strings.Contains(got, "Send now") || a.conversation.sendNowHit != nil {
			t.Fatalf("answered request still offers to send:\n%s", got)
		}
	}
	const waiting = `{"state":"not_sent","canSendNow":true,"reason":{"text":"queued, the agent could not be reached"}}`
	restored := func(t *testing.T, a *boardApp) {
		t.Helper()
		send, err := Decode([]byte(`{"requestId":"` + sentRequest + `","preparedAtMs":1,"text":"hello","truncated":false,"messageState":` + waiting + `}`))
		if err != nil {
			t.Fatal(err)
		}
		a.applySent(sentKey(*a.conversationFinals()), []*Object{send.(*Object)}, nil)
	}
	for name, setup := range map[string]func(*testing.T) *boardApp{
		"sent in this session": func(t *testing.T) *boardApp { return chatCase(t, "chat-fallback", boardLooks()[0].look) },
		"restored": func(t *testing.T) *boardApp {
			a := chatCase(t, "chat-fallback", boardLooks()[0].look)
			a.conversation.sessions = nil
			draw(a)
			restored(t, a)
			return a
		},
	} {
		t.Run(name+"/send now", func(t *testing.T) {
			a := setup(t)
			if got := draw(a); a.conversation.sendNowHit == nil || !strings.Contains(got, "could not be reached") {
				t.Fatalf("no Send now:\n%s", got)
			}
			a.jobs = nil
			revision := a.selected.revision
			a.pressSendNow()
			runJobs(t, a, fakeTMT(t, `case "$1" in send-now) echo '{}';; *) cat >/dev/null; echo '{"requestId":"`+sentRequest+`","messageState":{"state":"answered","canSendNow":false,"reason":{"text":"answered"}}}';; esac`))
			if a.notice == nil || !strings.Contains(a.notice.text, "answered") {
				t.Fatalf("notice = %+v", a.notice)
			}
			if a.selected.revision == revision || !a.rowDetails.sentStale {
				t.Fatal("an older read can still bring the old state back")
			}
			check(t, a)
		})
		t.Run(name+"/reply first", func(t *testing.T) {
			a := setup(t)
			draw(a)
			a.view.replies = append(a.view.replies, Obj("recipientId", sceneMember, "requestId", sentRequest, "submittedAtMs", Num(2), "response", "done"))
			check(t, a)
		})
	}
}
