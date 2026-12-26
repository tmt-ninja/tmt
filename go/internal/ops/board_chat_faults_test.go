package ops

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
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

func (f *chatFilm) press(code tui.KeyCode, modifiers tui.KeyModifiers) {
	f.app.key(tui.KeyEvent{Code: code, Modifiers: modifiers, Kind: tui.KeyPress})
	f.draw()
}

func TestChatPagesWhateverHasTheKeys(t *testing.T) {
	for _, size := range [][2]uint16{{160, 44}, {160, 60}} {
		for _, keys := range []string{"list", "composer"} {
			t.Run(fmt.Sprintf("%dx%d %s", size[0], size[1], keys), func(t *testing.T) {
				f := busyChat(t, size)
				f.app.focus = 0
				if keys == "composer" {
					f.press(tui.KeyCode{Kind: tui.KeyEnter}, 0)
					if f.app.input == nil {
						t.Fatal("Enter opened no message")
					}
				}
				member, end := *f.app.workspace.Selected, fmt.Sprint(f.rows)
				f.press(tui.KeyCode{Kind: tui.KeyPageUp}, 0)
				f.shows("question-b23", false)
				if *f.app.workspace.Selected != member || (f.app.input != nil) != (keys == "composer") {
					t.Error("PgUp left the member or the message")
				}
				f.press(tui.KeyCode{Kind: tui.KeyPageDown}, 0)
				f.press(tui.KeyCode{Kind: tui.KeyPageDown}, 0)
				if fmt.Sprint(f.rows) != end || *f.app.workspace.Selected != member {
					t.Errorf("PgDn does not go back to the end:\n%s", strings.Join(f.screen, "\n"))
				}
			})
		}
	}
}

func TestChatKeepsThePlaceThroughTheFilter(t *testing.T) {
	for _, size := range [][2]uint16{{160, 44}, {110, 50}, {80, 60}} {
		for back := 20; back <= 140; back += 15 {
			f := busyChat(t, size)
			f.app.scrollPane(PaneReplies, scrollStep{lines: -back})
			f.draw()
			before := f.rows
			if len(before) == 0 {
				t.Fatalf("nothing in view:\n%s", strings.Join(f.screen, "\n"))
			}
			f.app.toggleOnlyUs()
			f.draw()
			f.draw()
			f.shows("from core-1", false)
			f.app.toggleOnlyUs()
			f.draw()
			f.draw()
			if fmt.Sprint(f.rows) != fmt.Sprint(before) {
				t.Errorf("%v, %d rows up: the filter on and off moved %v to %v", size, back, before, f.rows)
			}
			// Who moves meanwhile stays where that was.
			f.app.toggleOnlyUs()
			f.draw()
			f.app.scrollPane(PaneReplies, scrollStep{lines: -1})
			f.draw()
			if session := f.app.conversation.sessions[*f.app.conversation.active]; session.unfiltered != nil {
				t.Error("the place from before the filter outlives a move")
			}
		}
	}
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

// The next process has the newest page only and reads on to the place.
func TestChatKeepsThePlaceOverAReload(t *testing.T) {
	for _, only := range []bool{false, true} {
		t.Run(fmt.Sprintf("filter %t", only), func(t *testing.T) {
			f := busyChat(t, [2]uint16{160, 44})
			if only {
				f.app.toggleOnlyUs()
			}
			f.draw()
			f.app.scrollPane(PaneReplies, scrollStep{lines: -18})
			f.draw()
			before := f.rows
			directory := t.TempDir()
			if err := f.app.resume(nil, nil, "user").write(directory, 7, frozenNowMS); err != nil {
				t.Fatal(err)
			}
			resume := takeResume(directory, 7, frozenNowMS)
			if resume == nil || len(resume.chats) != 1 {
				t.Fatalf("resume = %+v", resume)
			}
			all, answers := f.entries, f.responses
			next := newChatFilm(t, [2]uint16{160, 44}, false, 0)
			next.app.conversation = convState{}
			next.app.pendingResume = resume
			next.app.restorePending()
			page := func(from int, cursor bool) {
				next.entries, next.responses = all[from:], answers[from/2:]
				document := next.document()
				if cursor {
					document.Set("nextBefore", "ce_"+itoa(from))
				}
				applyTimeline(t, next.app, document)
			}
			next.draw()
			page(46, true)
			next.draw()
			if plan := next.app.paneOutputPlan(); plan == nil || plan.before == nil {
				t.Fatal("nobody reads the older page that has the place")
			}
			page(0, false)
			next.draw()
			next.draw()
			if fmt.Sprint(next.rows) != fmt.Sprint(before) || next.app.onlyUs != only {
				t.Errorf("filter %t; the reload moved %v to %v:\n%s", next.app.onlyUs, before, next.rows, strings.Join(next.screen, "\n"))
			}
		})
	}
}

// A place that Core no longer has ends the search, at the end of the chat.
func TestChatEndsTheSearchForAPlaceThatIsGone(t *testing.T) {
	f := busyChat(t, [2]uint16{160, 44})
	key := *f.app.conversation.active
	f.app.conversation.restorePlaces([]savedPlace{{key.viewer, key.agent, chatPlace{"input gone", 1}}})
	f.draw()
	if session := f.app.conversation.sessions[key]; session.carried != nil || !session.follow {
		t.Errorf("still looks for the place: %+v, follow %t", session.carried, session.follow)
	}
	f.shows("the answer-b23", true)
}

func TestHeaderLeavesRoomForItsNames(t *testing.T) {
	look := boardLooks()[0].look
	for _, test := range []struct {
		width int
		want  string
	}{
		{70, " tui-claude-23 → tui-claude-25        in turn · from qa-one · 3m ago "},
		{60, " tui-claude-23 → tui-claude-25        from qa-one · 3m ago "},
		{44, " tui-claude-23 → tui-claude-25     3m ago "},
	} {
		line := exchangeHeader(exchangeSender{name: "tui-claude-23"}, "tui-claude-25", "in turn · from qa-one · 3m ago", false, test.width, look)
		if got := strings.Join(strings.Fields(lineText(line)), " "); got != strings.Join(strings.Fields(test.want), " ") {
			t.Errorf("%d: %q", test.width, got)
		}
		if line.Width() != test.width {
			t.Errorf("%d: %d cells", test.width, line.Width())
		}
	}
}

// A narrow chat leaves out a reason that only explains, never what to do next.
func TestStateLineKeepsTheNextStep(t *testing.T) {
	const ended = "no answer captured: the agent's turn ended without a final message"
	for _, test := range []struct {
		width            int
		code, text, want string
	}{
		{80, "turn_ended_without_answer", ended, "? " + ended},
		{42, "turn_ended_without_answer", ended, "? no answer captured"},
		{12, "turn_ended_without_answer", ended, "? no answer|captured:|the agent's|turn ended|without a|final|message"},
		{40, "handed_over", "handed to the agent, delivery unconfirmed, do not resend", "? handed to the agent, delivery|unconfirmed, do not resend"},
		{40, "a_new_reason", "typed, no sign of it: look at its terminal", "? typed, no sign of it: look at its|terminal"},
	} {
		feedback := messageState(Obj("messageState", Obj("state", "unconfirmed", "reason", Obj("code", test.code, "text", test.text))))
		var rows []string
		for _, line := range stateRows(feedbackContent(*feedback, boardLooks()[0].look, clistyle.GlyphsUnicode), feedback.explains, test.width) {
			rows = append(rows, strings.TrimSpace(lineText(line)))
		}
		if got := strings.Join(rows, "|"); got != test.want {
			t.Errorf("%d: %q, want %q", test.width, got, test.want)
		}
	}
}

func TestNoRowStartsWithAClosingMark(t *testing.T) {
	look := boardLooks()[0].look
	texts := []string{
		"先執行 `tmt upgrade`：會先備份，再安裝新版本。**重要**，不要關掉視窗（包含看板）。完成後會說「好了」，並列出 `ops`、`core`。",
		"沒有空格的一長串文字，每一段都很短，所以斷行的位置，常常剛好在標點前面。真的嗎？真的！（是的）「對」。",
		"Run `tmt ls`, then `tmt ops ui`. Read **this**: it says `done`; or (`not`).",
		"| 名稱 | 說明 |\n|---|---|\n| `core` | 先備份 `store`，再安裝「新版」。然後重新開始（看板也是）。 |",
	}
	for _, text := range texts {
		plain := ""
		for width := 12; width <= 100; width++ {
			if width < 20 && strings.HasPrefix(text, "|") {
				continue // a cell has no room for a character and its marks
			}
			body := renderConversation(text, width, look, nil, nil)
			all := ""
			for index, line := range body.lines {
				row := lineText(line)
				if clistyle.DisplayWidth(row) > width {
					t.Errorf("%d: row %d is wider: %q", width, index, row)
				}
				for _, cell := range strings.Split(row, "│") {
					if start := strings.TrimSpace(cell); start != "" && strings.ContainsAny(string([]rune(start)[0]), closingSigns+",.;:") {
						t.Errorf("%d: row %d starts with a mark: %q", width, index, row)
					}
				}
				all += strings.ReplaceAll(row, " ", "")
			}
			if strings.HasPrefix(text, "|") {
				continue
			}
			if plain == "" {
				plain = all
			}
			if all != plain {
				t.Errorf("%d: text was lost: %q", width, all)
			}
		}
	}
	long := strings.Repeat("。", 40)
	if body := renderConversation("好"+long, 12, look, nil, nil); len(body.lines) != 7 {
		t.Errorf("a run of marks takes %d rows", len(body.lines))
	}
}

func TestPastedLineBreaksAreDrawnAndCopied(t *testing.T) {
	for _, end := range []string{"\r", "\r\n", "\n"} {
		f := busyChat(t, [2]uint16{160, 44})
		f.entries = append(f.entries, f.input("paste", "paste", timelineViewer, "Ben", "question-one"+end+"question-two"+end+"question-three"))
		f.read()
		f.draw()
		if one, two, three := f.rows["question-one"], f.rows["question-two"], f.rows["question-three"]; one == 0 || two != one+1 || three != two+1 {
			t.Errorf("%q: rows %d, %d, %d", end, one, two, three)
		}
		rendered := f.app.conversation.sessions[*f.app.conversation.active].rendered
		if source := rendered.copy.messages[len(rendered.copy.messages)-1]; source != "question-one\nquestion-two\nquestion-three" {
			t.Errorf("%q: copied as %q", end, source)
		}
	}
}
