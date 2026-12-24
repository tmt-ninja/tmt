package ops

import (
	"fmt"
	"strings"
	"testing"
)

const waitingPeer = "56565656-5656-4656-8656-565656565656"

// waitingTalk is a member's chat with nothing in it but what one history list
// of Core holds.
func waitingTalk(t *testing.T, items []string, cut bool) *boardApp {
	t.Helper()
	a := sceneBoard(t, boardLooks()[0].look)
	screenOf(a, 160, 40)
	owner := a.conversationFinals()
	if owner == nil {
		t.Fatal("no selected conversation")
	}
	next := "null"
	if cut {
		next = `{"preparedAtMs":1,"requestId":"r"}`
	}
	page := strings.NewReplacer("AGENT", owner.agent, "ME", owner.sender).Replace(`{"items":[` + strings.Join(items, ",") + `],"nextBefore":` + next + `}`)
	key, core := sentKey(*owner), fakeTMT(t, "cat >/dev/null; cat <<'END'\n"+page+"\nEND")
	sends, err := key.readWith(core, &sentTexts{known: map[string]*string{}}, func(string) bool { return false }, func(string) (any, *SquadError) {
		t.Fatal("a waiting message of someone else costs no read of its own")
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	a.applyFinals(*owner, nil, nil)
	a.applySent(key, sends, nil)
	return a
}

func historyItem(index int, sender, state, text string) string {
	identity, kind := "null", "unknown"
	if sender != "" {
		kind = "verified"
		identity = `"` + sender + `"`
	}
	return fmt.Sprintf(`{"requestId":"req-%d","kind":"request","preparedAtMs":%d,"sender":{"kind":"%s","identityId":%s},"recipientId":"AGENT","preview":"%s","messageState":{"state":"%s","canSendNow":true,"reason":{"text":"waiting for delivery"}}}`,
		index, oracleNow-60_000+uint64(index), kind, identity, text, state)
}

// A message waits in Core until the agent can take it, whoever sent it. The
// chat must not say that there is none.
func TestTalkListsWaitingMessagesOfOthers(t *testing.T) {
	items := []string{historyItem(3, waitingPeer, "batched", "from-peer"), historyItem(2, "", "sent", "from-a-shell"), historyItem(1, "", "delivered", "already-there")}
	a := waitingTalk(t, items, false)
	screen := screenOf(a, 160, 40)
	for _, want := range []string{"from-peer", "from a sender without an identity", "from-a-shell", "waiting for delivery"} {
		if !strings.Contains(screen, want) {
			t.Errorf("no %q", want)
		}
	}
	for _, never := range []string{"already-there", "No messages here yet", "no response in loaded history", "Send now"} {
		if strings.Contains(screen, never) {
			t.Errorf("shows %q", never)
		}
	}
	a.toggleOnlyUs()
	only := screenOf(a, 160, 40)
	if strings.Contains(only, "from-peer") || !strings.Contains(only, "1 hidden") || strings.Contains(only, "between agents") || !strings.Contains(only, "from-a-shell") {
		t.Errorf("the filter leaves out agents only:\n%s", only)
	}
	if t.Failed() {
		t.Log(screen)
	}

	if empty := screenOf(waitingTalk(t, nil, false), 160, 40); !strings.Contains(empty, "No messages here yet") {
		t.Errorf("no empty text without messages:\n%s", empty)
	}
}

func TestTalkCountsTheWaitingMessagesItDoesNotList(t *testing.T) {
	var items []string
	for index := waitingShown + 5; index > 0; index-- {
		items = append(items, historyItem(index, "", "sent", fmt.Sprintf("text-%02d.", index)))
	}
	for _, c := range []struct {
		cut  bool
		want string
	}{{false, "○ 5 more waiting for delivery"}, {true, "○ 5+ more waiting for delivery"}} {
		a := waitingTalk(t, items, c.cut)
		screen := screenOf(a, 160, 160)
		if !strings.Contains(screen, c.want) || strings.Contains(screen, "text-05.") || !strings.Contains(screen, "text-06.") || !strings.Contains(screen, "text-25.") {
			t.Errorf("want %q:\n%s", c.want, screen)
		}
	}
}
