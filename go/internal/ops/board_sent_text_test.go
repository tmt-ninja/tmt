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
