package ops

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// The faults of the Chat that the board alone makes (#9365).

// busyChat has many messages between agents, and few of the viewer's.
func busyChat(t *testing.T, size [2]uint16) *chatFilm {
	f := newChatFilm(t, size, false, 0)
	f.entries, f.responses = nil, nil
	for n := range 24 { // a page of Core has 50 entries
		batch := fmt.Sprintf("b%02d", n)
		sender, name := timelineOther, "core-1"
		if n%7 == 0 {
			sender, name = timelineViewer, "Ben"
		}
		f.entries = append(f.entries, f.input(batch, batch, sender, name, "question-"+batch))
		f.answer(batch, "the answer-"+batch+"\n\nwith one\n\nand two")
	}
	for _, session := range f.app.conversation.sessions {
		session.paneOutput, session.paneFresh = paneObservation{}, false
	}
	f.read()
	f.draw()
	return f
}

// pagedChat is a chat of 100 messages of the viewer, read from Core's pages of
// 50 entries as the reader goes up.
type pagedChat struct {
	*chatFilm
	all, answers []any
	from         int
}

func newPagedChat(t *testing.T, only bool) *pagedChat {
	c := &pagedChat{chatFilm: newChatFilm(t, [2]uint16{160, 44}, false, 0), from: 150}
	session := c.app.conversation.sessions[*c.app.conversation.active]
	session.sent, session.paneOutput, session.paneFresh = nil, paneObservation{}, false
	for n := range 100 {
		id := fmt.Sprintf("m%03d", n)
		frozenNowMS = oracleNow + uint64(n)*1000
		c.entries, c.responses = nil, nil
		c.entries = append(c.entries, c.input(id, id, timelineViewer, "Ben", "question-"+id))
		c.answer(id, "the answer-"+id)
		c.all, c.answers = append(c.all, c.entries...), append(c.answers, c.responses...)
		// Core also lists what the viewer sent, further back than one page.
		session.sent = append(session.sent, restoredSend{request: id, atMS: frozenNowMS - 500, text: "question-" + id,
			messageState: &deliveryFeedback{state: feedbackAnswered, text: "answered"}})
	}
	if only {
		c.app.toggleOnlyUs()
	}
	c.admit(*c.app.paneOutputPlan(), c.page())
	c.rows = nil
	c.draw()
	return c
}

func (c *pagedChat) page() *timelinePage {
	document := Obj("identityId", sceneMember, "entries", c.all[c.from:c.from+50], "responses", c.answers[c.from/2:c.from/2+25],
		"coverage", Obj("olderDropped", false), "capture", Obj("enabled", true))
	if c.from > 0 {
		document.Set("nextBefore", "ce_"+itoa(c.from))
	}
	return parseTimeline(sceneMember, document)
}

func (c *pagedChat) admit(read answerRead, page *timelinePage) {
	c.app.applyAnswerRead(read, paneObservation{kind: observationObserved, page: timelineObservation(page)})
}

func TestChatPassesNoMessageOnTheWayUp(t *testing.T) {
	for _, only := range []bool{false, true} {
		for _, step := range []scrollStep{{pages: -1}, {lines: -3}} {
			t.Run(fmt.Sprintf("filter %t %+v", only, step), func(t *testing.T) {
				c := newPagedChat(t, only)
				seen := map[string]bool{}
				for range 400 {
					for text := range c.rows {
						seen[text] = true
					}
					if seen["question-m000"] {
						break
					}
					c.app.scrollPane(PaneReplies, step)
					c.draw()
					if plan := c.app.paneOutputPlan(); plan != nil && plan.before != nil && c.from > 0 {
						for text := range c.rows {
							seen[text] = true
						}
						c.from -= 50
						c.admit(*plan, joinTimeline(c.page(), cloneTimeline(plan.held.timeline)))
						if moved := c.draw(); fmt.Sprint(moved) != "[0]" {
							t.Errorf("the page from %d moved the text %v rows:\n%s", c.from, moved, strings.Join(c.screen, "\n"))
						}
					}
				}
				for n := range 100 {
					if text := fmt.Sprintf("m%03d", n); !seen["question-"+text] || !seen["the answer-"+text] {
						t.Errorf("%s was never on the screen", text)
					}
				}
			})
		}
	}
}

// Home goes on into the older page, one page for each press.
func TestHomeGoesOnIntoTheOlderPage(t *testing.T) {
	for _, only := range []bool{false, true} {
		c := newPagedChat(t, only)
		for _, first := range []string{"m050", "m025", "m000"} {
			c.app.scrollPane(PaneReplies, scrollStep{top: true})
			c.draw()
			plan := c.app.paneOutputPlan()
			if plan == nil || plan.before == nil {
				t.Fatalf("filter %t: Home asked for no page before %s", only, first)
			}
			c.from -= 50
			c.admit(*plan, joinTimeline(c.page(), cloneTimeline(plan.held.timeline)))
			c.draw()
			if _, here := c.rows["question-"+first]; !here {
				t.Fatalf("filter %t: want %s:\n%s", only, first, strings.Join(c.screen, "\n"))
			}
		}
	}
}

// Core shows a message once the agent has it, at the place it took when it
// was on its way. By then the board can hold what came after it.
func TestChatTakesAMessageThatComesInBeforeOthers(t *testing.T) {
	f := busyChat(t, [2]uint16{160, 60})
	document := f.document()
	entries := func(document *Object) []string {
		page := parseTimeline(sceneMember, document)
		var ids []string
		for _, entry := range page.entries {
			ids = append(ids, entry.id)
		}
		return ids
	}
	read := func(held *recentPage, document *Object) *recentPage {
		got := answerRead{key: conversationKey{agent: sceneMember}, held: held}.read(func(operation string, _ *Object) any {
			if operation == "capabilities" {
				return Obj("operations", []any{"responses.timeline"})
			}
			return document
		})
		if got.kind != observationObserved {
			t.Fatal("the page was refused")
		}
		return got.page
	}
	whole := entries(document)
	for _, late := range [][]int{{46}, {45, 40}, {0}, {1, 46}, {44, 45, 46}} {
		var early []any
		for index, entry := range f.entries {
			if !slices.Contains(late, index) {
				early = append(early, entry)
			}
		}
		first := f.document()
		first.Set("entries", early)
		first.Set("nextBefore", "older")
		page := read(read(nil, first), document)
		var ids []string
		for _, entry := range page.timeline.entries {
			ids = append(ids, entry.id)
		}
		if fmt.Sprint(ids) != fmt.Sprint(whole) {
			t.Errorf("%v came late: the board holds %v", late, ids)
		}
	}
}
