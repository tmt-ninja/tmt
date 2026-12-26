package ops

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// watchCore is a Core that serves the film's stream, and its change cursor.
type watchCore struct {
	f        *chatFilm
	core     *Core
	dir      string
	now      time.Time
	document *Object
}

func watched(f *chatFilm) *watchCore {
	f.t.Helper()
	dir := f.t.TempDir()
	path := filepath.Join(dir, "tmt")
	writeRawExecutable(f.t, path, `request=$(cat)
case "$request" in
*'"changes.cursor"'*) echo cursor >>`+dir+`/log; cat `+dir+`/cursor ;;
*'"capabilities"'*) echo '{"operations":["responses.timeline"]}' ;;
*'"conversation"'*) echo closed >>`+dir+`/log; cat `+dir+`/closed ;;
*'"requests.show"'*) cat `+dir+`/question ;;
*'"board.inbox"'*) printf '%s' "$request" >`+dir+`/asked; echo inbox >>`+dir+`/log; cat `+dir+`/inbox ;;
*'"responses.timeline"'*) echo timeline >>`+dir+`/log; cat `+dir+`/page ;;
*) echo other >>`+dir+`/log; echo '{}' ;;
esac
`)
	f.app.selected.managed = true
	w := &watchCore{f: f, core: &Core{executable: path}, dir: dir, now: time.Unix(1000, 0)}
	w.changes(1)
	w.closes()
	question := Obj("requestId", "ask-WHICH-COLOUR", "kind", "request", "sender", Obj("identityId", sceneMember),
		"recipientId", timelineViewer, "prompt", Obj("status", "retained", "message", "WHICH-COLOUR do you want?"))
	if err := os.WriteFile(filepath.Join(dir, "question"), []byte(Encode(question)), 0o600); err != nil {
		f.t.Fatal(err)
	}
	return w
}

// changes writes what Core says from now on.
func (w *watchCore) changes(cursor int) {
	w.f.t.Helper()
	page := w.f.document()
	if w.document != nil {
		page = w.document
	}
	for name, content := range map[string]string{"cursor": fmt.Sprintf(`{"cursor":%d,"usage":0}`, cursor), "page": Encode(page)} {
		if err := os.WriteFile(filepath.Join(w.dir, name), []byte(content), 0o600); err != nil {
			w.f.t.Fatal(err)
		}
	}
}

func (w *watchCore) log() []string {
	text, _ := os.ReadFile(filepath.Join(w.dir, "log"))
	_ = os.Remove(filepath.Join(w.dir, "log"))
	return strings.Fields(string(text))
}

// look is the next second: its job, and whether the job asks for a frame.
func (w *watchCore) look() bool {
	w.f.t.Helper()
	w.now = w.now.Add(chatWatchEvery)
	job, ok := w.f.app.watchJob(w.now)
	if !ok {
		w.f.t.Fatal("the open chat is not looked at")
	}
	event := job.Run(w.core)
	w.f.app.Apply(event)
	return !event.unchanged
}

func (w *watchCore) asked(want ...string) {
	w.f.t.Helper()
	if got := w.log(); !slices.Equal(got, want) {
		w.f.t.Errorf("Core was asked %v, want %v", got, want)
	}
}

func TestOpenChatShowsNewsBeforeTheRefresh(t *testing.T) {
	chatFilms(t, func(t *testing.T, size [2]uint16, only bool) {
		f := newChatFilm(t, size, only, 0)
		f.tell()
		f.draw()
		w := watched(f)
		if w.look() {
			t.Error("a page that says the same asks for a frame")
		}
		w.asked("cursor", "timeline", "closed")
		for range 3 {
			if w.look() {
				t.Error("no change, and a frame")
			}
		}
		w.asked("cursor", "cursor", "cursor")

		message := f.sends("news", "question-news")
		w.changes(2)
		if !w.look() {
			t.Error("a new message asks for no frame")
		}
		f.draw()
		f.shows("question-news", true)
		f.replaceEntry(message, taken(message, "news", stateAnswered))
		f.answer("news", "the answer-news")
		w.changes(3)
		w.look()
		f.draw()
		f.shows("the answer-news", true)
		w.asked("cursor", "timeline", "closed", "cursor", "timeline", "closed")

		// Something else in the store changed.
		w.changes(4)
		if w.look() {
			t.Error("a change elsewhere asks for a frame")
		}
		if moved := f.draw(); fmt.Sprint(moved) != "[0]" {
			t.Errorf("the text moved %v rows", moved)
		}
		w.asked("cursor", "timeline", "closed")
		if session := f.app.conversation.sessions[*f.app.conversation.active]; !session.paneFresh || session.paneFailure != answerOK {
			t.Error("the chat waits for another read")
		}
	})
}

// A person who reads further up stays there.
func TestNewsLeavesThePlaceOfTheReader(t *testing.T) {
	f := newChatFilm(t, [2]uint16{160, 44}, false, 20)
	f.tell()
	f.draw()
	w := watched(f)
	w.look()
	f.sends("news", "question-news")
	w.changes(2)
	w.look()
	if moved := f.draw(); fmt.Sprint(moved) != "[0]" {
		t.Errorf("the text moved %v rows", moved)
	}
	f.shows("question-news", false)
}

func TestChatIsWatchedOnceASecondAndOnlyWhileOpen(t *testing.T) {
	f := newChatFilm(t, [2]uint16{160, 44}, false, 0)
	f.tell()
	f.draw()
	w := watched(f)
	job, ok := f.app.watchJob(w.now)
	if !ok {
		t.Fatal("the open chat is not looked at")
	}
	if _, two := f.app.watchJob(w.now.Add(time.Hour)); two {
		t.Error("two looks at once")
	}
	f.app.Apply(job.Run(w.core))
	if _, early := f.app.watchJob(w.now.Add(chatWatchEvery - time.Millisecond)); early {
		t.Error("a second look within the second")
	}
	// A tick that comes a moment early does not double the pause.
	at := w.now.Add(2*chatWatchEvery - time.Millisecond)
	if _, ok = f.app.watchJob(at); !ok {
		t.Fatal("no look after the pause")
	}
	f.app.watch.reading = false
	if _, ok = f.app.watchJob(at.Add(chatWatchEvery)); !ok {
		t.Error("an early tick is left out")
	}
	f.app.watch.reading = false

	for name, change := range map[string]func(a *boardApp) func(){
		"another tab": func(a *boardApp) func() { a.tab = TabActivity; return func() { a.tab = TabAgents } },
		"the live screen": func(a *boardApp) func() {
			a.conversation.screenMode = true
			return func() { a.conversation.screenMode = false }
		},
		"a read of its own due": func(a *boardApp) func() {
			s := a.conversation.sessions[*a.conversation.active]
			s.paneFresh = false
			return func() { s.paneFresh = true }
		},
		"a read on its way": func(a *boardApp) func() {
			a.selected.requested = &conversationPlan{pane: &answerRead{}}
			return func() { a.selected.requested = nil }
		},
	} {
		back := change(f.app)
		if _, ok := f.app.watchJob(at.Add(time.Hour)); ok {
			t.Errorf("%s: the chat is looked at", name)
		}
		back()
	}
	if _, ok := f.app.watchJob(at.Add(time.Hour)); !ok {
		t.Error("the open chat is no longer looked at")
	}
}

// A result that comes after the chat's own read, or after the person went to
// another tab, changes nothing; the news come with the next look.
func TestLateNewsAreAskedForAgain(t *testing.T) {
	f := newChatFilm(t, [2]uint16{160, 44}, false, 0)
	f.tell()
	f.draw()
	w := watched(f)
	w.look()
	f.sends("news", "question-news")
	w.changes(2)
	job, _ := f.app.watchJob(w.now.Add(chatWatchEvery))
	event := job.Run(w.core)
	f.app.tab = TabActivity
	f.app.Apply(event)
	f.app.tab = TabAgents
	f.draw()
	f.shows("question-news", false)
	w.now = w.now.Add(chatWatchEvery)
	w.look()
	f.draw()
	f.shows("question-news", true)

	// Core does not answer: the chat stays as it is.
	w.document = Obj("nonsense", true)
	w.changes(3)
	if w.look() {
		t.Error("a failed look asks for a frame")
	}
	f.draw()
	f.shows("question-news", true)
	w.document = nil
	f.sends("more", "question-more")
	w.changes(3)
	w.look()
	f.draw()
	f.shows("question-more", true)
}

// What waits above the newest page is not read for this, however often Core
// changes, and its own time (farReadMS) does not move.
func TestNewsReadTheNewestPageAlone(t *testing.T) {
	f := newChatFilm(t, [2]uint16{160, 44}, false, 0)
	f.entries, f.responses = nil, nil
	f.sends("old", "question-old")
	for n := range 80 {
		id := fmt.Sprintf("m%02d", n)
		f.replaceLast(taken(f.sends(id, "question-"+id), id, stateDelivered))
	}
	session := f.app.conversation.sessions[*f.app.conversation.active]
	all := f.entries
	page := func(entries []any, before any) *Object {
		document := f.document()
		document.Set("entries", slices.Clone(entries))
		if before != nil {
			document.Set("nextBefore", before)
		}
		return document
	}
	held := joinTimeline(parseTimeline(sceneMember, page(all[:31], nil)), parseTimeline(sceneMember, page(all[31:], "ce_31")))
	held.messages = true
	session.paneOutput = paneObservation{kind: observationObserved, page: timelineObservation(held)}
	f.draw()
	w := watched(f)
	session.far = farRead{}
	for n := range 3 {
		id := fmt.Sprintf("n%02d", n)
		all = append(slices.Clone(all), f.sends(id, "question-"+id))
		w.document = page(all[len(all)-50:], "ce_1")
		w.changes(2 + n)
		w.look()
		w.asked("cursor", "timeline", "closed")
		if held := session.paneOutput.page.timeline.entries; len(held) != 82+n || !held[0].waits() {
			t.Fatalf("%d entries", len(held))
		}
	}
	if session.far != (farRead{}) {
		t.Errorf("the look counts as a read that goes far back: %+v", session.far)
	}
}

// closes writes the person's conversation with the agent: these are closed.
func (w *watchCore) closes(finals ...*Object) {
	w.f.t.Helper()
	items := []any{}
	for _, final := range finals {
		items = append(items, Obj("requestId", "ask-WHICH-COLOUR", "kind", "request", "direction", "fromMember",
			"preparedAtMs", Num(oracleNow+500), "final", final))
	}
	document := Obj("viewerId", timelineViewer, "member", "active", "items", items, "nextBefore", nil)
	if err := os.WriteFile(filepath.Join(w.dir, "closed"), []byte(Encode(document)), 0o600); err != nil {
		w.f.t.Fatal(err)
	}
}

// asks writes what Core's inbox says the agent waits for.
func (w *watchCore) asks(more bool, texts ...string) {
	w.f.t.Helper()
	items := []any{}
	for _, text := range texts {
		items = append(items, Obj("requestId", "ask-"+text, "from", Obj("identityId", sceneMember, "name", "tmt-infra-lead"),
			"preparedAtMs", Num(oracleNow+500), "preview", text))
	}
	if err := os.WriteFile(filepath.Join(w.dir, "inbox"), []byte(Encode(Obj("items", items, "more", more))), 0o600); err != nil {
		w.f.t.Fatal(err)
	}
}

// refreshed is a refresh that began at the time and found these questions.
func (w *watchCore) refreshed(began time.Time, whole bool, texts ...string) {
	app := w.f.app
	view := *app.view
	home := *view.home
	view.home, view.began, home.inboxWhole = &home, began, whole
	home.workspace.Rows = maps.Clone(home.workspace.Rows)
	items := []any{}
	for _, text := range texts {
		items = append(items, Obj("requestId", "ask-"+text, "preview", text, "preparedAtMs", Num(oracleNow+500)))
	}
	target := *app.conversationTarget()
	home.workspace.Rows[target] = home.workspace.Rows[target].Clone().Set("waitingOnYou", items)
	app.view = &view
	app.keepNewerQuestions()
}

// drawn is how often the text stands in the chat now.
func (w *watchCore) drawn(text string, want int) {
	w.f.t.Helper()
	w.f.draw()
	// The chat holds a question back until its whole text is read.
	if job, ok := w.f.app.selectedJob(); ok {
		w.f.app.Apply(job.Run(w.core))
		w.f.draw()
	}
	_ = w.log()
	if got := strings.Count(strings.Join(w.f.screen, "\n"), text); got != want {
		w.f.t.Errorf("%q is there %d times, want %d:\n%s", text, got, want, strings.Join(w.f.screen, "\n"))
	}
}

// What the agent asks the person comes with the look too, not only with the
// refresh; whichever of the two began last counts (#9444).
func TestOpenChatShowsWhatItsAgentAsks(t *testing.T) {
	f := newChatFilm(t, [2]uint16{160, 44}, false, 0)
	f.tell()
	f.draw()
	w := watched(f)
	start := time.Now()
	w.refreshed(start, true)
	w.asks(false)
	w.look()
	w.asked("cursor", "inbox", "timeline", "closed")

	w.asks(false, "WHICH-COLOUR")
	w.drawn("WHICH-COLOUR", 0)
	w.changes(2)
	if !w.look() {
		t.Error("a question asks for no frame")
	}
	w.asked("cursor", "inbox", "timeline", "closed")
	w.drawn("WHICH-COLOUR", 1)
	asked, _ := os.ReadFile(filepath.Join(w.dir, "asked"))
	if !strings.Contains(string(asked), `"originatorId":"`+sceneMember+`"`) {
		t.Errorf("the whole inbox is read: %s", asked)
	}
	if w.look() {
		t.Error("no change, and a frame")
	}
	w.asked("cursor")

	// A refresh that began before the look does not know it yet; the next does.
	w.refreshed(start, true)
	w.drawn("WHICH-COLOUR", 1)
	w.refreshed(time.Now(), true, "WHICH-COLOUR")
	w.drawn("WHICH-COLOUR", 1)

	// Answered or withdrawn: an older refresh does not bring it back.
	before := time.Now()
	w.asks(false)
	w.changes(3)
	if !w.look() {
		t.Error("a question that is gone asks for no frame")
	}
	w.drawn("WHICH-COLOUR", 0)
	w.refreshed(before, true, "WHICH-COLOUR")
	w.drawn("WHICH-COLOUR", 0)
	w.refreshed(time.Now(), true, "WHICH-COLOUR")
	w.drawn("WHICH-COLOUR", 1)
}

// Where the look and the refresh cannot agree, the refresh alone counts.
func TestQuestionsThatTheRefreshCannotHoldStayOut(t *testing.T) {
	f := newChatFilm(t, [2]uint16{160, 44}, false, 0)
	f.tell()
	f.draw()
	w := watched(f)
	w.asks(false, "WHICH-COLOUR")
	w.refreshed(time.Now(), false)
	w.look()
	w.asked("cursor", "timeline", "closed")
	w.drawn("WHICH-COLOUR", 0)

	w.refreshed(time.Now(), true)
	w.asks(true, "WHICH-COLOUR")
	w.changes(2)
	w.look()
	w.asked("cursor", "inbox", "timeline", "closed")
	w.drawn("WHICH-COLOUR", 0)

	// A member outside every squad has no questions in the refresh.
	w.asks(false, "WHICH-COLOUR")
	f.app.targetRow(*f.app.conversationTarget()).Remove("waitingOnYou")
	w.changes(3)
	w.look()
	w.asked("cursor", "timeline", "closed")
	w.drawn("WHICH-COLOUR", 0)
}
