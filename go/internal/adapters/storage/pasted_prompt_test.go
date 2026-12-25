package storage

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// Claude Code reports a pasted text of several lines inside marks of its own.
// The message is still the one that was sent, and stands before its answer.
func TestPastedPromptKeepsItsPlaceBeforeTheAnswer(t *testing.T) {
	const text = "first line\nsecond line\n\nlast line"
	for _, test := range []struct{ name, prompt string }{
		{"as sent", text},
		{"in marks", "\n\n<pasted_content id=\"1a2b\">\n" + text + "\n</pasted_content id=\"1a2b\">\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			w := newTurnWorld(t)
			w.sendAs("asked", text, test.prompt)
			w.final("the answer")
			page, err := w.store.ReadResponseTimeline(w.Context(), ResponseTimelineQuery{IdentityID: bindingOwnerID, Limit: 50, NowMs: uint64(w.clock.ms)})
			if err != nil {
				t.Fatal(err)
			}
			var kinds []string
			for _, entry := range page.Entries {
				kinds = append(kinds, entry.Kind)
			}
			if len(kinds) != 2 || kinds[0] != "input" || kinds[1] != "final" {
				t.Errorf("the timeline holds %v, want the message and then its answer", kinds)
			}
			var state string
			if err := w.store.db.QueryRowContext(t.Context(), "SELECT state FROM request_passthrough WHERE request_id='asked'").Scan(&state); err != nil || state != "answered" {
				t.Errorf("the message is %q, %v", state, err)
			}
		})
	}
}

// A text that is sent while the turn runs joins it, also when it is pasted.
func TestPastedPromptJoinsTheRunningTurn(t *testing.T) {
	w := newTurnWorld(t)
	w.send("asked", "please check", false)
	w.sendAs("more", "one\ntwo", "\n\n<pasted_content id=\"1a2b\">\none\ntwo\n</pasted_content id=\"1a2b\">\n")
	w.want("asked", core.RequestHistoryPassthroughBound, "")
	w.want("more", core.RequestHistoryPassthroughBound, "")
	w.final("all done")
	w.want("asked", core.RequestHistoryPassthroughAnswered, "answered_by_turn")
	w.want("more", core.RequestHistoryPassthroughAnswered, "answered_by_folded_turn")
}

// A message that itself holds such marks is found as it was sent.
func TestMessageWithPasteMarksMatchesExactly(t *testing.T) {
	w := newTurnWorld(t)
	w.send("asked", "see <pasted_content id=\"7\">\nx\n</pasted_content id=\"7\">", false)
	w.want("asked", core.RequestHistoryPassthroughBound, "")
}

func TestOnlyCompletePasteMarksGo(t *testing.T) {
	const open, end = "<pasted_content id=\"a1\">\n", "\n</pasted_content id=\"a1\">"
	for _, test := range []struct {
		name, prompt, want string
		marked             bool
	}{
		{"no marks", "one\ntwo", "one\ntwo", false},
		{"typed on both sides", "typed before \n\n" + open + "one\n\ntwo" + end + "\n\n typed after", "typed before one\n\ntwo typed after", true},
		{"two pastes", "\n\n" + open + "one" + end + "\n\n\n\n" + open + "two" + end + "\n", "onetwo", true},
		{"carriage returns", "<pasted_content id=\"a1\">\r\none\r\n</pasted_content id=\"a1\">\r\n", "one", true},
		{"another id", open + "one\n</pasted_content id=\"b2\">", open + "one\n</pasted_content id=\"b2\">", false},
		{"never closed", "see " + open + "one", "see " + open + "one", false},
		{"never closed before a pair", "<pasted_content id=\"b2\">\n" + open + "one" + end, "<pasted_content id=\"b2\">\none", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got, marked := withoutPasteMarks(test.prompt); got != test.want || marked != test.marked {
				t.Errorf("%q %t, want %q %t", got, marked, test.want, test.marked)
			}
		})
	}
}
