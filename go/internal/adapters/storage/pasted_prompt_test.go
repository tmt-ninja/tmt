package storage

import (
	"testing"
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
