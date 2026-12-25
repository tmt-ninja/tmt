package ops

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// One stream, one order (#9365): a message stays where it was sent, and its
// answer comes at the end of the chat.

// tell reads the stream as the board does from a Core that tells the messages
// that wait.
func (f *chatFilm) tell() { f.tellFrom(func(*Object) any { return f.document() }) }

func (f *chatFilm) tellFrom(core func(*Object) any) {
	f.t.Helper()
	f.app.rowDetails.sentStale = true
	session := f.app.conversation.sessions[*f.app.conversation.active]
	if session.paneOutput.kind == observationObserved && !session.paneOutput.page.timeline.messages {
		session.paneOutput, session.paneFresh = paneObservation{}, false // the chat is opened
	}
	plan := f.app.conversationRead()
	if plan == nil || plan.pane == nil {
		f.t.Fatal("a stale state asks for no read of the stream")
	}
	projection := testProjection(plan, "")
	page := plan.pane.read(func(operation string, input *Object) any {
		if operation == "capabilities" {
			return Obj("operations", []any{"responses.timeline"})
		}
		return core(input)
	})
	if page.kind != observationObserved {
		f.t.Fatal("the page is refused")
	}
	projection.pane, projection.sent = &page, page.page.timeline.sentBy(plan.key.sender)
	f.app.applyConversation(*plan, projection)
}

func reason(state, code, text string) *Object {
	return Obj("state", state, "canSendNow", state == "sent", "reason", Obj("code", code, "text", text))
}

var (
	stateWaits     = reason("sent", "waiting_for_delivery", "waiting for delivery")
	stateDelivered = reason("delivered", "reached_the_agent", "delivered")
	stateWithdrawn = reason("not_sent", "withdrawn", "withdrawn before it was sent")
	stateWorking   = reason("working", "agent_working", "the agent has started on it")
	stateAnswered  = reason("answered", "answered_by_turn", "answered, the agent's turn ended with this reply")
)

// sends is a message of the viewer that waits.
func (f *chatFilm) sends(request, text string) *Object {
	entry := incidentInput(request, timelineViewer, "Ben", text)
	entry.Remove("inputBatchId")
	entry.Set("delivery", "pending")
	entry.Set("sentAtMs", Num(frozenNowMS))
	entry.Set("messageState", stateWaits)
	f.entries = append(f.entries, entry)
	return entry
}

// taken is that message in a later page of Core, with its turn.
func taken(entry *Object, batch string, state *Object) *Object {
	next := entry.Clone()
	next.Set("inputBatchId", batch)
	next.Set("delivery", "delivered")
	next.Set("messageState", state)
	return next
}

// replaceEntry puts what Core says now in the place of the entry.
func (f *chatFilm) replaceEntry(was, now *Object) {
	f.entries = slices.Clone(f.entries)
	f.entries[slices.IndexFunc(f.entries, func(entry any) bool { return entry == any(was) })] = now
}

// A message waits, others are asked and answered after it, and then a turn
// takes it. Nothing on the screen moves: the words of its state row change.
func TestChatKeepsAMessageThatWaitedInItsPlace(t *testing.T) {
	for _, width := range []uint16{80, 120, 160} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			f := newChatFilm(t, [2]uint16{width, 60}, false, 0)
			old := f.sends("old", "question-old please check the release")
			for n := range 15 {
				frozenNowMS += 60_000
				id := fmt.Sprintf("m%02d", n)
				f.replaceLast(taken(f.sends(id, "question-"+id), id, stateAnswered))
				f.answer(id, "the answer-"+id)
			}
			f.tell()
			f.draw()
			for range 200 {
				f.app.scrollPane(PaneReplies, scrollStep{lines: -1})
				f.draw()
				if at, here := f.rows["question-old"]; here && at > 0 {
					break
				}
			}
			f.shows("waiting for delivery", true)
			f.shows("question-m00", true)
			before := slices.Clone(f.screen)
			f.phase(PhaseWorking)
			var now *Object
			for _, step := range []struct {
				state *Object
				words string
			}{{stateDelivered, "✓ delivered"}, {stateWorking, "› the agent has started on it"}, {stateAnswered, "↩ answered 02:55"}} {
				if now == nil {
					now = taken(old, "late", step.state)
					f.replaceEntry(old, now)
				} else {
					next := taken(old, "late", step.state)
					f.replaceEntry(now, next)
					now = next
				}
				if step.state == stateAnswered {
					f.answer("late", "the answer-old")
				}
				f.tell()
				if moved := f.draw(); fmt.Sprint(moved) != "[0]" {
					t.Errorf("%s: the text moved %v rows", step.words, moved)
				}
				f.shows(step.words, true)
				if step.state == stateWorking && !strings.Contains(strings.Join(f.screen, "\n"), "on your message of 02:40") {
					t.Errorf("the line at the end does not say which message:\n%s", strings.Join(f.screen, "\n"))
				}
			}
			var changed []string
			for y, line := range f.screen {
				chat := func(line string) string {
					if width == 80 {
						return line
					}
					return line[strings.LastIndex(line, "│")+1:]
				}
				if chat(line) != chat(before[y]) && chatText.MatchString(chat(line)) {
					changed = append(changed, line)
				}
			}
			if len(changed) > 0 {
				t.Errorf("rows of messages changed: %q", changed)
			}
			// Its state row goes to the answer, at the end of the chat.
			f.app.openAnswer("final-late")
			f.draw()
			f.shows("the answer-old", true)
			want := `answers yours of 02:40 "question-old please …" · `
			if width == 120 { // the chat is the narrowest here: the quote yields first
				want = "answers yours of 02:40 · "
			}
			f.shows(want, true)
		})
	}
}

// replaceLast changes the entry that was added last.
func (f *chatFilm) replaceLast(now *Object) {
	f.entries = slices.Clone(f.entries)
	f.entries[len(f.entries)-1] = now
}

// An answer right below its message has the title that it always had, and one
// for several messages says how many.
func TestAnswerNamesItsMessageOnlyWhenTheyStandApart(t *testing.T) {
	f := newChatFilm(t, [2]uint16{160, 44}, false, 0)
	f.shown(func() {
		f.sends("a", "question-a")
		f.replaceLast(taken(f.entries[len(f.entries)-1].(*Object), "one", stateAnswered))
		f.sends("b", "question-b")
		f.replaceLast(taken(f.entries[len(f.entries)-1].(*Object), "one", stateAnswered))
		f.answer("one", "the answer-ab")
	})
	f.shows("answers", false)
	f.shows("in turn", true)
	f.shown(func() {
		c := f.sends("c", "question-c")
		f.replaceLast(taken(f.sends("d", "question-d"), "two", stateAnswered))
		f.answer("two", "the answer-d")
		f.shown(func() {})
		f.shows("answers", false)
		f.replaceEntry(c, taken(c, "three", stateAnswered))
		f.sendsTaken("e", "three")
		f.answer("three", "the answer-ce")
	})
	f.shows("answers 2 of yours, first 02:40", true)
	frozenNowMS += 24 * 60 * 60 * 1000
	f.shown(func() {})
	f.shows("answers 2 of yours, first Sat\u00a010-10\u00a002:40", true)
}

// Messages that one turn takes together and answers one by one stand apart
// from their answers too.
func TestEachReplyOfOneTurnNamesItsMessage(t *testing.T) {
	f := newChatFilm(t, [2]uint16{160, 44}, false, 0)
	f.shown(func() {
		for _, request := range []string{"a", "b"} {
			f.sends(request, "please "+request)
			f.replaceLast(taken(f.entries[len(f.entries)-1].(*Object), "one", stateAnswered))
		}
		for _, request := range []string{"a", "b"} {
			f.entries = append(f.entries, Obj("entryId", "reply-"+request, "inputBatchId", "one", "kind", "reply", "requestId", request,
				"text", "the answer-"+request, "availability", "retained", "truncated", false, "originalBytes", Num(12),
				"acknowledgements", []any{}, "acknowledgementsTruncated", false))
		}
	})
	for _, request := range []string{"a", "b"} {
		f.shows(`answers yours of 02:40 "please `+request+`"`, true)
	}
}

func (f *chatFilm) shown(do func()) { f.t.Helper(); do(); f.tell(); f.draw() }

func (f *chatFilm) sendsTaken(request, batch string) {
	f.sends(request, "question-"+request)
	f.replaceLast(taken(f.entries[len(f.entries)-1].(*Object), batch, stateAnswered))
}

// Every state has one row at every width, so that no change moves the text.
// The one that tells the person what to do is never cut.
func TestMessageStateHasOneRow(t *testing.T) {
	long := []*Object{stateWaits, stateDelivered, stateWorking, stateAnswered,
		reason("batched", "held_to_save_usage", "batched to save usage, sends when the agent finishes this turn"),
		reason("unconfirmed", "no_turn_started", "no answer captured: no turn started with this text, the agent may have taken it into a running turn")}
	for _, width := range []uint16{60, 80, 160} {
		f := newChatFilm(t, [2]uint16{width, 44}, false, 0)
		entry := f.sends("a", "question-a")
		f.sends("b", "question-b")
		f.tell()
		f.draw()
		for _, state := range long {
			next := entry.Clone()
			next.Set("messageState", state)
			f.replaceEntry(entry, next)
			entry = next
			f.tell()
			if moved := f.draw(); fmt.Sprint(moved) != "[0]" {
				t.Errorf("%d columns, %v: moved %v rows:\n%s", width, state.Get("state"), moved, strings.Join(f.screen, "\n"))
			}
		}
		next := entry.Clone()
		next.Set("messageState", reason("unconfirmed", "no_sign_of_it", "typed, but the agent shows no sign of it: look at its terminal, and send it again if it is not there"))
		f.replaceEntry(entry, next)
		f.tell()
		f.draw()
		if flat := strings.Join(strings.Fields(strings.Join(f.screen, " ")), " "); !strings.Contains(flat, "is not there") {
			t.Errorf("%d columns: the next step is cut:\n%s", width, strings.Join(f.screen, "\n"))
		}
	}
}

// While one of the person's messages waits, the button is there, and it sends
// them in their order.
func TestSendNowTakesEveryWaitingMessageOldestFirst(t *testing.T) {
	f := newChatFilm(t, [2]uint16{160, 44}, false, 0)
	f.app.view.me = ptr("Ben")
	f.sends("gone", "question-gone").Set("messageState", stateWithdrawn)
	frozenNowMS += 1000
	f.sends("w1", "question-w1")
	frozenNowMS += 1000
	f.replaceLast(taken(f.sends("taken", "question-taken"), "x", stateDelivered))
	frozenNowMS += 1000
	f.sends("w2", "question-w2")
	f.tell()
	f.draw()
	f.shows("Send 2 waiting", true)
	f.shows("withdrawn before it was sent", true)
	if hit := f.app.conversation.sendNowHit; hit == nil || !slices.Equal(hit.requests, []string{"w1", "w2"}) {
		t.Fatalf("hit %+v", hit)
	}
	log := t.TempDir() + "/log"
	for _, c := range []struct{ fails, want, calls string }{
		{"none", "Sent 2 messages now to", "send-now w1\nsend-now w2\n"},
		{"w1", "Sent 0 of 2, the rest still waits.", "send-now w1\n"},
		{"w2", "Sent 1 of 2, the rest still waits.", "send-now w1\nsend-now w2\n"},
	} {
		f.draw()
		f.app.jobs = nil
		f.app.pressSendNow()
		if len(f.app.jobs) != 1 {
			t.Fatal("no job")
		}
		core := fakeTMT(t, `if [ "$1" = send-now ]; then echo "$1 $2" >>`+log+`; if [ "$2" = `+c.fails+` ]; then echo '{"error":{"code":"DELIVERY_PENDING","message":"The agent is busy."}}'; exit 1; fi; echo '{}'; else cat >/dev/null; echo '{"messageState":{"state":"delivered","canSendNow":false,"reason":{"text":"delivered"}}}'; fi`)
		f.app.jobs[0].work(core)(f.app)
		if f.app.notice == nil || !strings.HasPrefix(f.app.notice.text, c.want) {
			t.Errorf("%s fails: %+v, want %q", c.fails, f.app.notice, c.want)
		}
		calls, _ := os.ReadFile(log)
		_ = os.Remove(log)
		if string(calls) != c.calls {
			t.Errorf("%s fails: calls %q, want %q", c.fails, calls, c.calls)
		}
		f.tell()
	}
}

// What waits far up can go on while the board shows it. The page is read back
// to it, so that its state is never an old one.
func TestWaitingMessageBeforeTheNewestPageIsReadAgain(t *testing.T) {
	f := newChatFilm(t, [2]uint16{160, 44}, false, 0)
	f.entries, f.responses = nil, nil
	old := f.sends("old", "question-old")
	for n := range 80 {
		id := fmt.Sprintf("m%02d", n)
		f.replaceLast(taken(f.sends(id, "question-"+id), id, stateDelivered))
	}
	reads := 0
	core := func(input *Object) any {
		reads++
		if input.Get("includeWaiting") != true {
			t.Error("the board does not ask for the messages that wait")
		}
		end := len(f.entries)
		if before, ok := Str(input.Get("before")); ok {
			fmt.Sscanf(before, "ce_%d", &end)
		}
		from := max(0, end-50)
		page := Obj("identityId", sceneMember, "entries", slices.Clone(f.entries[from:end]), "responses", []any{}, "coverage", Obj("olderDropped", false), "capture", Obj("enabled", true))
		if from > 0 {
			page.Set("nextBefore", "ce_"+itoa(from))
		}
		return page
	}
	session := f.app.conversation.sessions[*f.app.conversation.active]
	session.paneOutput, session.paneFresh = paneObservation{}, false
	f.tellFrom(core)
	session.olderDemand = true
	plan := f.app.paneOutputPlan()
	f.app.applyAnswerRead(*plan, plan.read(func(operation string, input *Object) any {
		if operation == "capabilities" {
			return Obj("operations", []any{"responses.timeline"})
		}
		return core(input)
	}))
	if held := session.paneOutput.page.timeline; len(held.entries) != 81 || !held.entries[0].waits() {
		t.Fatalf("%d entries", len(held.entries))
	}
	// Each change reads the newest page alone, however long the message waits.
	for range 5 {
		frozenNowMS += 1000
		reads = 0
		if f.tellFrom(core); reads != 1 {
			t.Fatalf("%d reads for a change", reads)
		}
	}
	f.replaceEntry(old, taken(old, "late", stateDelivered))
	f.tellFrom(core)
	f.draw()
	if f.app.rowDetails.sentStale || !session.paneOutput.page.timeline.entries[0].waits() {
		t.Fatal("the far page is read again too soon")
	}
	// The read that is owed comes by itself, once.
	frozenNowMS += farReadMS
	f.draw()
	if !f.app.rowDetails.sentStale {
		t.Fatal("the far page is not read again")
	}
	reads = 0
	f.tellFrom(core)
	if held := session.paneOutput.page.timeline; len(held.entries) != 81 || held.entries[0].waits() || reads != 2 {
		t.Fatalf("%d entries, waits %t, %d reads", len(held.entries), held.entries[0].waits(), reads)
	}
	reads = 0
	f.tellFrom(core)
	if reads != 1 {
		t.Fatalf("%d reads when nothing waits", reads)
	}
	frozenNowMS += farReadMS
	f.app.rowDetails.sentStale = false
	if f.draw(); f.app.rowDetails.sentStale {
		t.Fatal("a read is asked for though nothing waits further up")
	}
	// A withdrawn message goes nowhere, so it costs no read either.
	gone := f.sends("gone", "question-gone")
	gone.Set("messageState", stateWithdrawn)
	f.entries = append([]any{gone}, f.entries[1:len(f.entries)-1]...)
	held := *session.paneOutput.page.timeline
	held.entries = slices.Clone(held.entries)
	held.entries[0].input.waits, held.entries[0].input.message = true, gone
	session.paneOutput.page.timeline = &held
	frozenNowMS += farReadMS
	session.far.owed, f.app.rowDetails.sentStale, reads = true, false, 0
	if f.draw(); f.app.rowDetails.sentStale {
		t.Fatal("a read is asked for a withdrawn message")
	}
	if f.tellFrom(core); reads != 1 {
		t.Fatalf("%d reads with a withdrawn message further up", reads)
	}
}

// An older Core refuses to tell the messages that wait. The board then reads
// the stream as before, and takes them from the list of requests.
func TestBoardReadsAnOlderCoreAsBefore(t *testing.T) {
	f := newChatFilm(t, [2]uint16{160, 44}, false, 0)
	session := f.app.conversation.sessions[*f.app.conversation.active]
	session.paneOutput, session.paneFresh = paneObservation{}, false
	refused := 0
	read := func() *timelinePage {
		page := f.app.paneOutputPlan().read(func(operation string, input *Object) any {
			if operation == "capabilities" {
				return Obj("operations", []any{"responses.timeline"})
			}
			if input.Has("includeWaiting") {
				refused++
				return nil
			}
			return f.document()
		})
		if page.kind != observationObserved {
			t.Fatal("no page")
		}
		return page.page.timeline
	}
	page := read()
	if page.messages || refused != 1 {
		t.Fatalf("messages %t after %d refusals", page.messages, refused)
	}
	f.app.applyAnswerRead(*f.app.paneOutputPlan(), paneObservation{kind: observationObserved, page: timelineObservation(page)})
	session.paneFresh = false
	if read(); refused != 1 {
		t.Fatal("the board asks an older Core again and again")
	}
}

// The row of an answered message is as quiet as any state. Only its time looks
// like a link; the whole row is one, and it lights up under the mouse.
func TestAnsweredRowIsAQuietLink(t *testing.T) {
	f := newChatFilm(t, [2]uint16{160, 44}, false, 0)
	f.shown(func() {
		f.sendsTaken("a", "one")
		f.sendsTaken("b", "one")
		f.answer("one", "the answer-ab")
	})
	var hits []linkHit
	for _, hit := range f.app.links.hits {
		if hit.target.kind == linkAnswer {
			hits = append(hits, hit)
		}
	}
	if len(hits) != 2 || hits[0].focuses(hits[1]) {
		t.Fatalf("each message has its own link: %+v", hits)
	}
	paint := func() []tui.BufferCell {
		buffer := tui.EmptyBuffer(tui.NewRect(0, 0, 160, 44))
		f.app.renderFrame(buffer)
		from := int(hits[0].area.Y)*160 + int(hits[0].area.X)
		return buffer.Content[from : from+int(hits[0].area.Width)]
	}
	muted := f.app.look.role(clistyle.RoleMuted).Fg
	cells, text := paint(), ""
	for index, cell := range cells {
		text += cell.Symbol
		if underlined := cell.Modifier&tui.ModifierUnderlined != 0; cell.Fg != muted || underlined != (index >= len(cells)-len("02:40")) {
			t.Errorf("cell %d: %+v", index, cell)
		}
	}
	if text != "↩ answered 02:40" {
		t.Errorf("the link is %q", text)
	}
	f.app.links.hovered = &hits[0]
	for index, cell := range paint() {
		if cell.Bg != f.app.look.selection().Bg {
			t.Errorf("cell %d under the mouse: %+v", index, cell)
		}
	}
	f.app.links.hovered = nil
	f.app.openMemberLink(hits[0])
	f.draw()
	f.shows("the answer-ab", true)
	f.shows("←→ answered messages", true)

	// The keys come to a link in the text first.
	mention := linkHit{area: tui.NewRect(0, 40, 4, 1), target: linkTarget{kind: linkURL, value: "https://example.com"}, reader: true}
	f.app.links.hits = append(f.app.links.hits, mention)
	for _, want := range []linkKind{linkURL, linkAnswer, linkAnswer, linkURL} {
		pressKey(f.app, tui.KeyRight, 0)
		if got := f.app.links.focused; got == nil || got.target.kind != want {
			t.Fatalf("Right goes to %+v, want kind %v", got, want)
		}
	}
}
