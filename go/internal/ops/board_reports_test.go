package ops

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// What an agent tells the person after a turn that others started (#9364).

const timelineDocs = "44444444-4444-4444-8444-444444444499"

const longReport = "**Version 2.4 is installed** on the test machine.\n\n- The search keeps its last words.\n- The export says why it failed.\n\nthe answer-report ends here."

// job makes an input the message of a schedule.
func job(entry *Object, display, title string) *Object {
	entry.Set("sender", Obj())
	named := Obj("displayId", display)
	if title != "" {
		named.Set("title", title)
	}
	entry.Set("job", named)
	return entry
}

// reportFilm is a chat with one question of the person, and then the turn.
func reportFilm(t *testing.T, size [2]uint16, only bool, turn func(f *chatFilm)) *chatFilm {
	t.Helper()
	f := newChatFilm(t, size, only, 0)
	f.entries, f.responses = nil, nil
	f.entries = append(f.entries, f.input("mine", "mine", timelineViewer, "Ben", "question-mine"))
	f.answer("mine", "the answer-mine")
	turn(f)
	for _, session := range f.app.conversation.sessions {
		session.paneOutput, session.paneFresh = paneObservation{}, false
	}
	f.read()
	f.draw()
	return f
}

// chat is the screen without what stands left of the chat or above it.
func (f *chatFilm) chat() []string {
	lines := slices.Clone(f.screen)
	top := max(0, slices.IndexFunc(lines, func(line string) bool { return strings.Contains(line, "^O ") }))
	left, _, beside := strings.Cut(lines[top], "│")
	for y, line := range lines {
		switch {
		case y < top:
			lines[y] = ""
		case beside:
			// Text of one cell and of several bytes may stand left of it.
			_, after, _ := strings.Cut(line, "│")
			lines[y] = strings.Repeat(" ", clistyle.DisplayWidth(left)+1) + after
		}
	}
	return lines
}

func (f *chatFilm) lineWith(text string) string {
	f.t.Helper()
	lines := f.chat()
	at := slices.IndexFunc(lines, func(line string) bool { return strings.Contains(line, text) })
	if at < 0 {
		f.t.Fatalf("no %q:\n%s", text, strings.Join(f.screen, "\n"))
	}
	return lines[at]
}

func (f *chatFilm) wants(shown []string, never []string) {
	f.t.Helper()
	chat := strings.Join(f.chat(), "\n")
	for want, texts := range map[bool][]string{true: shown, false: never} {
		for _, text := range texts {
			if strings.Contains(chat, text) != want {
				f.t.Errorf("%q in the chat: want %v:\n%s", text, want, chat)
			}
		}
	}
}

func (f *chatFilm) click(text string) {
	f.t.Helper()
	for y, line := range f.chat() {
		if at := strings.Index(line, text); at >= 0 {
			x := uint16(clistyle.DisplayWidth(line[:at]))
			for _, kind := range []tui.MouseEventKind{tui.MouseDown, tui.MouseUp} {
				f.app.mouse(tui.MouseEvent{Kind: kind, Button: tui.MouseLeft, Column: x, Row: uint16(y)})
			}
			f.draw()
			return
		}
	}
	f.t.Fatalf("no %q to click:\n%s", text, strings.Join(f.screen, "\n"))
}

func TestReportAfterOthersIsOneRowWithTheFilter(t *testing.T) {
	for _, test := range []struct {
		name          string
		turn          func(f *chatFilm)
		folds         bool
		after, hidden string
	}{
		{"one agent", func(f *chatFilm) {
			f.entries = append(f.entries, f.input("a", "b", timelineOther, "qa-1", "question-a"))
		}, true, "after qa-1", "1 hidden"},
		{"several senders", func(f *chatFilm) {
			f.entries = append(f.entries, f.input("a", "b", timelineOther, "qa-1", "question-a"), f.input("c", "b", timelineDocs, "docs-lead", "question-c"))
		}, true, "after qa-1, docs-lead", "2 hidden"},
		{"a schedule", func(f *chatFilm) {
			f.entries = append(f.entries, job(f.input("a", "b", "", "", "question-a"), "j4", "Morning check"))
		}, true, "after Morning check", "1 hidden"},
		{"a schedule without a title", func(f *chatFilm) {
			f.entries = append(f.entries, job(f.input("a", "b", "", "", "question-a"), "j4", ""))
		}, true, "after job j4", "1 hidden"},
		{"the person too", func(f *chatFilm) {
			f.entries = append(f.entries, f.input("a", "b", timelineOther, "qa-1", "question-a"), f.input("c", "b", timelineViewer, "Ben", "question-c"))
		}, false, "", "1 hidden"},
		{"a sender that Core does not know", func(f *chatFilm) {
			entry := f.input("a", "b", "", "", "question-a")
			entry.Set("sender", Obj())
			f.entries = append(f.entries, entry)
		}, false, "", ""},
		{"no message in the page", func(*chatFilm) {}, false, "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			turn := func(f *chatFilm) { test.turn(f); f.answer("b", longReport) }
			for _, opened := range []bool{false, true} { // the filter goes on, and a board opens with it
				f := reportFilm(t, [2]uint16{200, 44}, opened, turn)
				if !opened {
					f.wants([]string{"Version 2.4 is installed", "the answer-report"}, []string{"▸", "▾"})
					title := f.lineWith("Version 2.4")
					if strings.Contains(title, "ago") {
						t.Errorf("without the filter it is whole: %q", title)
					}
					if test.after != "" {
						f.shows(test.after+" · 0s ago", true)
					}
					f.app.toggleOnlyUs()
					f.draw()
				}
				if test.hidden != "" {
					f.shows(test.hidden, true)
				}
				if !test.folds {
					f.wants([]string{"Version 2.4 is installed", "the answer-report"}, []string{"▸"})
					continue
				}
				f.wants(nil, []string{"the answer-report", "question-a", "question-c"})
				row := f.lineWith("▸")
				if !strings.Contains(row, "▸ Version 2.4 is installed on the test machine.") || !strings.Contains(row, test.after+" · 0s ago") {
					t.Errorf("the row is %q", row)
				}
				f.click("Version 2.4")
				f.wants([]string{"▾ tmt-infra-lead", "Version 2.4 is installed", "the answer-report", test.after + " · 0s ago"}, []string{"▸", "question-a"})
				f.click("▾")
				f.wants([]string{"▸"}, []string{"the answer-report", "▾"})
			}
		})
	}
}

// The person asked nothing, so what the agents say to each other stays out,
// with its answer; each is headed with whom it is for.
func TestAnswersAreHeadedWithWhomTheyAreFor(t *testing.T) {
	reply := func(request, batch, text string, to ...string) *Object {
		keys := []any{}
		for _, identity := range to {
			keys = append(keys, Obj("identityId", identity, "requestId", request, "revision", Num(1)))
		}
		return Obj("entryId", "reply-"+request, "inputBatchId", batch, "kind", "reply", "requestId", request, "availability", "retained",
			"text", text, "truncated", false, "originalBytes", Num(len(text)), "acknowledgements", keys, "acknowledgementsTruncated", false)
	}
	unknown := func(f *chatFilm) *Object {
		entry := f.input("a", "b", "", "", "question-a")
		entry.Set("sender", Obj())
		return entry
	}
	for _, test := range []struct {
		name    string
		entries func(f *chatFilm) []any
		final   string
		heading string
		hides   bool
		report  bool
	}{
		{"an agent", func(f *chatFilm) []any {
			return []any{f.input("a", "b", timelineOther, "qa-1", "question-a"), reply("a", "b", "the answer-a", timelineOther)}
		}, "told qa-1", "tmt-infra-lead → qa-1", true, true},
		{"an agent, and its text is the reply", func(f *chatFilm) []any {
			return []any{f.input("a", "b", timelineOther, "qa-1", "question-a"), reply("a", "b", "all done", timelineOther)}
		}, "all done", "tmt-infra-lead → qa-1", true, false},
		{"a schedule", func(f *chatFilm) []any {
			return []any{job(f.input("a", "b", "", "", "question-a"), "j4", "Morning check"), reply("a", "b", "the answer-a")}
		}, "told the check", "tmt-infra-lead → Morning check", true, true},
		{"nobody that is known", func(f *chatFilm) []any { return []any{unknown(f), reply("a", "b", "the answer-a")} }, "told them", "tmt-infra-lead → sender not known", false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := reportFilm(t, [2]uint16{160, 44}, false, func(f *chatFilm) {
				f.entries = append(f.entries, test.entries(f)...)
				f.answer("b", test.final)
			})
			f.wants([]string{test.heading, "question-a", test.final}, nil)
			f.app.toggleOnlyUs()
			f.draw()
			f.shows("question-a", !test.hides)
			f.shows(test.heading, !test.hides)
			if folded := strings.Contains(strings.Join(f.chat(), "\n"), "▸ "+test.final); folded != test.report {
				t.Errorf("folded: %v", folded)
			}
			f.shows(test.final, test.report || !test.hides)
		})
	}
}

// Who runs a job by hand did not write its message: it stays, and says so.
func TestJobRunByTheViewerSaysSo(t *testing.T) {
	f := reportFilm(t, [2]uint16{160, 44}, true, func(f *chatFilm) {
		entry := f.input("a", "b", timelineViewer, "Ben", "question-a")
		entry.Set("job", Obj("displayId", "j4"))
		f.entries = append(f.entries, entry)
		f.answer("b", longReport)
	})
	f.wants([]string{"question-a", "sent by job j4", "the answer-report"}, []string{"▸", "hidden"})
}

// Enter opens a report only right after [ or ] landed on it.
func TestEnterOpensTheReportThatWasChosen(t *testing.T) {
	f := reportFilm(t, [2]uint16{160, 44}, true, func(f *chatFilm) {
		f.entries = append(f.entries, f.input("a", "b", timelineOther, "qa-1", "question-a"))
		f.answer("b", longReport)
	})
	f.app.key(tui.KeyEvent{Code: tui.CharKey('[')})
	f.draw()
	f.shows("Enter opens it", true)
	pressKey(f.app, tui.KeyEnter, 0)
	f.draw()
	f.shows("the answer-report", true)
	pressKey(f.app, tui.KeyEnter, 0)
	f.draw()
	f.shows("the answer-report", false)
	f.app.key(tui.KeyEvent{Code: tui.CharKey('[')}) // the person's own question
	if got := f.app.chosenReport(); got != "" {
		t.Errorf("%q is no report", got)
	}
	f.app.key(tui.KeyEvent{Code: tui.CharKey(']')})
	if f.app.chosenReport() == "" {
		t.Fatal("the report is not chosen")
	}
	pressKey(f.app, tui.KeyRight, 0)
	if got := f.app.chosenReport(); got != "" {
		t.Errorf("another key went by, and Enter still opens %q", got)
	}

	// Who writes a message sends it with Enter.
	pressKey(f.app, tui.KeyEnter, 0)
	f.draw()
	if f.app.input == nil {
		t.Fatal("Enter does not open the message box")
	}
	for _, letter := range "hi" {
		f.app.key(tui.KeyEvent{Code: tui.CharKey(letter)})
	}
	f.app.key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyUp}, Modifiers: tui.KeyModAlt})
	if got := f.app.chosenReport(); got != "" {
		t.Errorf("Enter would open %q while a message is written", got)
	}
}

// openRow is the row of the open report on the screen.
func (f *chatFilm) openRow() int {
	return slices.IndexFunc(f.chat(), func(line string) bool { return strings.Contains(line, "▾ tmt-infra-lead") })
}

// An open report shows its text, stays open, and keeps its rows while more
// comes.
func TestOpenReportStaysWhileNewsArrive(t *testing.T) {
	for _, size := range [][2]uint16{{160, 44}, {80, 70}} {
		for _, length := range []int{3, 80} {
			t.Run(fmt.Sprint(size, length), func(t *testing.T) {
				var known []string
				for row := range length {
					known = append(known, fmt.Sprintf("known row %02d  ", row))
				}
				f := reportFilm(t, size, true, func(f *chatFilm) {
					for at := range 22 {
						name := fmt.Sprintf("r%02d", at)
						f.entries = append(f.entries, f.input(name, name, timelineOther, "qa-1", "question-"+name))
						f.answer(name, "note-"+name+" is first\n\n"+strings.Join(known, "\n"))
					}
				})
				// One in the middle has room below it; the last one has none.
				middle := f.rows["note-r12"]
				f.click("note-r12")
				if length < 10 && f.openRow() != middle {
					t.Errorf("the row moved from %d to %d", middle, f.openRow())
				}
				f.click("▾ tmt-infra-lead")
				f.app.scrollPane(PaneReplies, scrollStep{bottom: true})
				f.draw()
				f.click("note-r21")
				shown := f.openRow()
				if length < 10 {
					f.shows("known row 02", true)
				} else if f.shows("known row 05", true); shown > 0 && strings.Contains(f.chat()[shown-1], "note") {
					t.Errorf("the open report does not use the pane:\n%s", strings.Join(f.screen, "\n"))
				}
				f.app.scrollPane(PaneReplies, scrollStep{lines: -1})
				f.draw()
				before := f.openRow()
				f.step("news", 0, func() {
					f.entries = append(f.entries, f.input("new", "new", timelineOther, "qa-1", "question-new"))
					f.answer("new", "the answer-new")
					f.read()
				})
				if got := f.openRow(); got != before || got < 0 {
					t.Errorf("news moved the open report from %d to %d", before, got)
				}
				f.click("▾ tmt-infra-lead")
				// The end of the chat is in view again, so it follows what comes.
				if session := f.app.conversation.sessions[*f.app.conversation.active]; !session.follow {
					t.Error("the chat does not follow")
				}
				f.shows("the answer-new", true)
			})
		}
	}
}

// While others' turn runs, the filter shows nothing of it; its report comes
// once, folded.
func TestReportNeverAppearsWholeAndFoldsAway(t *testing.T) {
	for _, size := range [][2]uint16{{160, 44}, {80, 60}} {
		f := newChatFilm(t, size, true, 0)
		f.step("the turn", 0, func() {
			f.phase(PhaseWorking)
			f.entries = append(f.entries, f.input("one", "one", timelineOther, "core-1", "question-one"))
			f.read()
		})
		f.step("a note", 0, func() { f.works("one", "", nil, "note-one") })
		f.step("the text", 0, func() { f.works("one", "the answer-one\n\nwith more", nil) })
		f.step("the turn ends", 0, func() { f.phase(PhaseIdle) })
		f.step("the report", 2, func() { f.answer("one", "the answer-one\n\nwith more"); f.read() })
		f.wants([]string{"▸ the answer-one"}, []string{"with more", "note-one"})
		f.step("later", 0, func() { frozenNowMS += 20_000; f.works("one", "", nil) })
	}
}

func TestReportRowKeepsItsParts(t *testing.T) {
	for _, test := range []struct{ name, text, want string }{
		{"wide characters", "**2.4 版裝好了**（15:20，連同看板和提醒工具）。測試通過才裝，也先備份了。十二個成員都還在，你不用做什麼。", "▸ 2.4 版裝好了"},
		{"one line", "nothing to do", "▸ nothing to do"},
		{"a heading", "\n\n# Report of today\n\nmore", "▸ Report of today"},
		{"a table", "| name | state |\n| --- | --- |\n| a | b |", "▸ name · state"},
		{"a code block", "```sh\nls -l\n```\nmore", "▸ ls -l"},
		{"empty", " \n", "▸ (no text)"},
	} {
		for _, width := range []uint16{44, 60, 80, 200} {
			t.Run(fmt.Sprintf("%s %d", test.name, width), func(t *testing.T) {
				f := reportFilm(t, [2]uint16{width, 60}, true, func(f *chatFilm) {
					f.entries = append(f.entries, f.input("a", "b", timelineOther, "qa-with-a-rather-long-name", "question-a"), f.input("c", "b", timelineDocs, "docs-lead", "question-c"))
					f.answer("b", test.text)
				})
				row := f.lineWith("▸")
				// The screen has a blank behind each wide character.
				if !strings.Contains(strings.ReplaceAll(row, " ", ""), strings.ReplaceAll(test.want, " ", "")) || !strings.HasSuffix(strings.TrimRight(row, " "), "0s ago") {
					t.Errorf("the row is %q", row)
				}
				if f.shows("2 hidden", true); t.Failed() {
					t.Log(strings.Join(f.screen, "\n"))
				}
			})
		}
	}
}

// Whoever began the turn, its last text is for the viewer who wrote a part of
// it: in full, once, with and without the filter, in a chat that was open and
// in one that is opened later (#9497).
func TestLastTextIsForTheViewerWhoJoinedTheTurn(t *testing.T) {
	reply := func(request, batch, to string) *Object {
		return Obj("entryId", "reply-"+request, "inputBatchId", batch, "kind", "reply", "requestId", request, "availability", "retained",
			"text", longReport, "truncated", false, "originalBytes", Num(len(longReport)),
			"acknowledgements", []any{Obj("identityId", to, "requestId", request, "revision", Num(1))}, "acknowledgementsTruncated", false)
	}
	for _, test := range []struct {
		name  string
		turn  func(f *chatFilm)
		whole bool
	}{
		{"others first", func(f *chatFilm) {
			f.entries = append(f.entries, f.input("a", "b", timelineOther, "qa-1", "question-a"), f.input("c", "b", timelineViewer, "Ben", "question-c"))
			f.answer("b", longReport)
			f.entries = append(f.entries, reply("a", "b", timelineOther))
		}, true},
		{"others first, the answer names them", func(f *chatFilm) {
			f.entries = append(f.entries, f.input("a", "b", timelineOther, "qa-1", "question-a"), f.input("c", "b", timelineViewer, "Ben", "question-c"))
			f.answerOther("b", longReport)
		}, true},
		{"others first, own batches", func(f *chatFilm) {
			f.entries = append(f.entries, f.input("a", "a", timelineOther, "qa-1", "question-a"), f.input("c", "b", timelineViewer, "Ben", "question-c"))
			f.answer("b", longReport)
			f.entries = append(f.entries, reply("a", "b", timelineOther))
		}, true},
		{"the viewer first, own batches", func(f *chatFilm) {
			f.entries = append(f.entries, f.input("c", "a", timelineViewer, "Ben", "question-c"), f.input("a", "b", timelineOther, "qa-1", "question-a"))
			f.answer("b", longReport)
			f.entries = append(f.entries, reply("a", "b", timelineOther))
		}, true},
		{"the batch of the answer has no message", func(f *chatFilm) {
			f.entries = append(f.entries, f.input("a", "a", timelineOther, "qa-1", "question-a"), f.input("c", "a", timelineViewer, "Ben", "question-c"))
			f.answerOther("b", longReport)
		}, true},
		{"the viewer had the answer before they wrote", func(f *chatFilm) {
			f.entries = append(f.entries, f.input("c", "b", timelineViewer, "Ben", "question-c"))
			f.answer("b", "the answer-c")
			f.entries = append(f.entries, f.input("a", "b", timelineOther, "qa-1", "question-a"))
			f.answerOther("b", longReport)
			f.entries[len(f.entries)-1].(*Object).Set("entryId", "final-b2").Set("responseId", "rsp-b2")
			f.responses[len(f.responses)-1].(*Object).Set("responseId", "rsp-b2")
		}, false},
		{"two turns, the second is only theirs", func(f *chatFilm) {
			f.entries = append(f.entries, f.input("c", "a", timelineViewer, "Ben", "The question of Ben"), f.input("a", "b", timelineOther, "qa-1", "question-a"))
			f.answer("a", "the answer-c")
			f.answer("b", longReport)
		}, false},
	} {
		for _, later := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, opened later %t", test.name, later), func(t *testing.T) {
				f := reportFilm(t, [2]uint16{160, 44}, later, test.turn)
				for range 3 {
					chat := strings.Join(f.chat(), "\n")
					want := 1
					if f.app.onlyUs && !test.whole {
						want = 0
					}
					if got := strings.Count(chat, "the answer-report"); got != want {
						t.Errorf("filter %t: the text is there %d times, want %d:\n%s", f.app.onlyUs, got, want, chat)
					}
					if headed := strings.Contains(chat, "tmt-infra-lead → core-1") || strings.Contains(chat, "after qa-1"); headed && test.whole || !headed && !test.whole && !f.app.onlyUs {
						t.Errorf("filter %t: headed to the other agent: %t\n%s", f.app.onlyUs, headed, chat)
					}
					f.app.toggleOnlyUs()
					f.draw()
				}
			})
		}
	}
}

// Core records the last text of a Codex turn also as the reply to the agent
// that asked. With everyone's messages it stands once, with its time.
func TestAnswerToAnotherAgentStandsOnce(t *testing.T) {
	for _, later := range []bool{false, true} {
		t.Run(fmt.Sprintf("opened later %t", later), func(t *testing.T) {
			f := reportFilm(t, [2]uint16{160, 44}, later, func(f *chatFilm) {
				f.entries = append(f.entries, f.input("a", "b", timelineOther, "qa-1", "question-a"))
				f.answer("b", longReport)
				reply := func(request, text string) *Object {
					return Obj("entryId", "reply-"+text[:3], "inputBatchId", "b", "kind", "reply", "requestId", request, "availability", "retained",
						"text", text, "truncated", false, "originalBytes", Num(len(text)), "acknowledgements", []any{}, "acknowledgementsTruncated", false)
				}
				f.entries = append(f.entries, reply("a", "An answer before the last text"), reply("a", longReport))
			})
			for range 3 {
				chat, want := strings.Join(f.chat(), "\n"), 1
				if f.app.onlyUs {
					want = 0
				}
				for _, text := range []string{"the answer-report", "An answer before the last text"} {
					if got := strings.Count(chat, text); got != want {
						t.Errorf("filter %t: %q is there %d times, want %d:\n%s", f.app.onlyUs, text, got, want, chat)
					}
				}
				f.app.toggleOnlyUs()
				f.draw()
			}
		})
	}
}
