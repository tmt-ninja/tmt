package ops

import (
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func lastLine(screen string) string {
	lines := strings.Split(strings.TrimRight(screen, "\n"), "\n")
	return lines[len(lines)-1]
}

// The bottom line names what the keys do while a form has the keyboard.
func TestBottomLineFollowsTheOpenForm(t *testing.T) {
	a, draw := glanceScene(t)
	if got := lastLine(draw()); strings.Contains(got, "talk") || strings.Contains(got, "Esc") || !strings.Contains(got, "← list") {
		t.Errorf("a choice: %q", got)
	}
	pressKey(a, tui.KeyEsc, 0)
	if got := lastLine(draw()); !strings.Contains(got, "⏎ cancel it  Esc keep it") {
		t.Errorf("asking: %q", got)
	}
	pressKey(a, tui.KeyEsc, 0)
	pressKey(a, tui.KeyDown, 0)
	pressKey(a, tui.KeyDown, 0)
	if got := lastLine(draw()); !strings.Contains(got, "Esc stop typing") || strings.Contains(got, "talk") {
		t.Errorf("typing: %q", got)
	}
}

// Without the keyboard the form's button is for the mouse and names no key.
func TestFormButtonNamesEnterOnlyWhenEnterAnswers(t *testing.T) {
	a, draw := glanceScene(t)
	if !strings.Contains(draw(), "⏎ Answer") {
		t.Fatal("Enter answers here")
	}
	a.focus = 0
	screen := draw()
	if strings.Contains(screen, "⏎ Answer") || !strings.Contains(screen, " Answer ") || !strings.Contains(screen, "⏎ go to the form") {
		t.Errorf("from the list:\n%s", screen)
	}
	if got := lastLine(screen); !strings.Contains(got, "⏎ form") || strings.Contains(got, "⏎ talk") || strings.Contains(screen, "⏎ to message") || !strings.Contains(screen, "click to message") {
		t.Errorf("Enter goes to the form: %q", got)
	}
	for _, hit := range a.glance.hits {
		if hit.option == glanceAnswer {
			return
		}
	}
	t.Error("the button lost its click")
}

func TestCutFormCountsItsOptions(t *testing.T) {
	a, draw := glanceScene(t)
	if strings.Contains(draw(), "options shown") {
		t.Fatal("every option is there")
	}
	b := tui.EmptyBuffer(tui.NewRect(0, 0, 60, 5))
	a.paintFormCard(b, b.Area, a.openForm(a.snapshot(), sceneMember))
	if !bufferContains(b, "of 3 options shown") {
		lines, _ := encodeFrame(b)
		t.Fatal(strings.Join(lines, "\n"))
	}
}

// A history read that began before the handover arrives after it.
func TestDeliveredDoesNotGoBackToWaiting(t *testing.T) {
	state := func(s feedbackState, text string) *deliveryFeedback { return &deliveryFeedback{state: s, text: text} }
	entry := &outgoingEntry{outcome: &sendOutcome{accepted: &accepted{request: "r", passthrough: true, messageState: state(feedbackDelivered, "delivered")}}}
	s := &convSession{outgoing: []*outgoingEntry{entry}}
	for _, step := range []struct {
		read *deliveryFeedback
		want string
	}{
		{state(feedbackSent, "waiting for delivery"), "delivered"},
		{state(feedbackWorking, "the agent has started on it"), "the agent has started on it"},
		{state(feedbackBatched, "batched"), "the agent has started on it"},
		{state(feedbackUnconfirmed, "no reply yet"), "no reply yet"},
	} {
		sent := []restoredSend{{request: "r", messageState: step.read, canSendNow: step.read.waits()}}
		s.keepHandedOver(sent)
		s.sent = sent
		s.observeCaptures()
		if len(s.sendNowRequests()) != 0 {
			t.Errorf("after %q: Send now is offered", step.read.text)
		}
		if got := entry.status().text; got != step.want {
			t.Errorf("after %q: %q, want %q", step.read.text, got, step.want)
		}
	}
}

// The live clock runs on while the rules stay as they were read.
func TestActivityClockRuns(t *testing.T) {
	a := dispatchScene(t, boardLooks()[0].look)
	screenOf(a, 140, 40)
	snap := a.orch.snapshot()
	for _, minutes := range []uint64{1, 8} {
		a.nowMS = snap.document.atMS + minutes*60_000
		want := "LIVE  " + time.UnixMilli(int64(a.nowMS)).In(snap.zone).Format("Mon 15:04")
		if screen := screenOf(a, 140, 40); !strings.Contains(screen, want) {
			t.Errorf("after %d minutes: no %q", minutes, want)
		}
	}
	a.orch.followNow = false
	if want := "PREVIEW  " + snap.shortTime(snap.document.atMS); !strings.Contains(screenOf(a, 140, 40), want) {
		t.Errorf("a preview keeps its own time: no %q", want)
	}
}

func TestNoPairsSaysWhatIsLeftOut(t *testing.T) {
	a := dispatchScene(t, boardLooks()[0].look)
	screenOf(a, 140, 40)
	a.orch.snapshot().sending.talks = nil
	b := tui.EmptyBuffer(tui.NewRect(0, 0, 90, 6))
	a.paintHotPairs(b, b.Area, false)
	if !bufferContains(b, "No talks or holds between agents of studio in the last hour.") || !bufferContains(b, "Talks with people or other squads are left out.") {
		lines, _ := encodeFrame(b)
		t.Error(strings.Join(lines, "\n"))
	}
}

func TestFlowHasItsOwnHelp(t *testing.T) {
	a := liveScene(t, "live-flow", boardLooks()[0].look)
	screenOf(a, 140, 40)
	a.key(plainKey(tui.CharKey('?')))
	if screen := screenOf(a, 140, 40); a.help == nil || !strings.Contains(screen, "Switch Lines and Globe.") || strings.Contains(screen, "Palette") {
		t.Fatalf("no help for Flow:\n%s", screen)
	}
	pressKey(a, tui.KeyEsc, 0)
	if a.help != nil || !a.flow.open {
		t.Fatal("Esc goes back to Flow")
	}
}

func TestFlowCountsAndClock(t *testing.T) {
	a := liveScene(t, "live-flow", boardLooks()[0].look)
	a.localZone = time.FixedZone("JST", 9*3600)
	data, err := newExchangeTraffic(0, meteredNow, []trafficFlow{{ptr("core"), ptr("infra"), 1}})
	if err != nil {
		t.Fatal(err)
	}
	a.flow.apply(data, meteredNow)
	screen := screenOf(a, 170, 40)
	for _, want := range []string{"1 message ", "1 route ", "1 sender → 1 receiver ", time.UnixMilli(int64(meteredNow)).In(a.localZone).Format("15:04:05") + " JST"} {
		if !strings.Contains(screen, want) {
			t.Errorf("no %q", want)
		}
	}
	if t.Failed() {
		t.Log(screen)
	}
}

func TestSnapshotTimesAreLocal(t *testing.T) {
	c := newRecoveryController(time.FixedZone("JST", 9*3600))
	if got := c.captured(0); got != "1970-01-01 09:00:00 JST" {
		t.Fatal(got)
	}
}

func TestHelpNamesShiftTab(t *testing.T) {
	if got := shortKeys("tab, backtab, ctrl-r"); got != "tab, Shift+Tab, ^R" {
		t.Fatal(got)
	}
}

// Without a Digest clock the count stays readable and the bottom line says
// what is missing.
func TestHeldCellWithoutADigestClock(t *testing.T) {
	a, _ := heldFixture(t)
	draw := func() *tui.Buffer { b := tui.EmptyBuffer(tui.NewRect(0, 0, 160, 36)); a.renderFrame(b); return b }
	status, _, _ := a.labels.digest()
	m := status.members[sceneMember]
	m.delivery = digestDelivery{state: "unknown", reason: "no_tick"}
	status.members[sceneMember] = m
	if b := draw(); !bufferContains(b, "?   2") || bufferContains(b, "◷   2") {
		t.Error("unknown delivery must not look like a normal wait")
	}
	a.digest.hover = &a.digest.cells[0].target
	if !bufferContains(draw(), "delivery unknown: no Digest tick recorded") {
		t.Error("no reason")
	}
	a.labels.sources = nil
	a.digest.hover = nil
	if !bufferContains(draw(), "◷   —") {
		t.Error("an unknown count is —")
	}
}

// The introduction says once that nothing was said yet.
func TestNewAgentSaysOnceThatItIsEmpty(t *testing.T) {
	screen := screenOf(waitingTalk(t, nil, false), 160, 40)
	if !strings.Contains(screen, "No messages here yet") || strings.Contains(screen, "no response in loaded history") {
		t.Fatal(screen)
	}
}

// fourOptions is a question whose options fit only without blank rows.
func fourOptions(t *testing.T, width, height uint16) string {
	t.Helper()
	a, _ := glanceScene(t)
	a.setGlance(sceneMember, &memberGlance{phase: "menu", answerable: true, menu: &glanceMenu{id: "q", state: "q.0", title: "Which language?",
		options: []glanceOption{{label: "Go", cursor: true}, {label: "Python"}, {label: "Rust"}, {label: "Another one"}}}})
	return screenOf(a, width, height)
}

func TestSmallScreensShowEveryOption(t *testing.T) {
	for _, size := range [][2]uint16{{80, 24}, {100, 30}, {140, 40}} {
		screen := fourOptions(t, size[0], size[1])
		for _, option := range []string{"1  Go", "2  Python", "3  Rust", "4  Another one", "⏎ Answer"} {
			if !strings.Contains(screen, option) {
				t.Errorf("%v: no %q", size, option)
			}
		}
		if strings.Contains(screen, "options shown") {
			t.Errorf("%v: nothing is cut", size)
		}
		if t.Failed() {
			t.Log(screen)
		}
	}
}

// The agent's name comes before the hint beside it.
func TestOpenHintNeverCutsTheName(t *testing.T) {
	hint := tui.RawLine("z open")
	for _, c := range []struct {
		width uint16
		hint  bool
	}{{40, true}, {24, true}, {22, false}, {18, false}} {
		area := tui.NewRect(0, 0, c.width, 1)
		b := tui.EmptyBuffer(area)
		source := OpsTreeRow{Target: memberTarget(ptr(sceneRoom), sceneMember), Title: "qa-claude-2"}
		paintTreeRow(b, area, []fieldSlot{{FieldAgent, area}}, &treeRowPaint{source: &source, selected: true, openHint: &hint}, boardLooks()[0].look)
		if !bufferContains(b, "qa-claude-2") || bufferContains(b, "z open") != c.hint {
			lines, _ := encodeFrame(b)
			t.Errorf("%d: %q", c.width, lines[0])
		}
	}
}

// A cut form that comes back is a new question too: the agent's own option is
// selected and shows, and the title still counts.
func TestCutFormThatComesBackStartsOver(t *testing.T) {
	p := formPerson(t)
	form := func() *memberGlance {
		options := []glanceOption{{label: "Go", cursor: true}, {label: "Python"}, {label: "Rust"}, {label: "Type something", text: true}}
		for i := range options[:3] {
			options[i].description = "What it is good at"
		}
		return &memberGlance{phase: "menu", answerable: true, menu: &glanceMenu{id: "lang", state: "lang.0", title: "Which language?", options: options}}
	}
	show := func(view *memberGlance) string {
		p.a.setGlance(sceneMember, view)
		return screenOf(p.a, 80, 24)
	}
	first := show(form())
	if !strings.Contains(first, "▸ 1  Go") || !strings.Contains(first, " of 4 options shown") || strings.Contains(first, "4  Type something") {
		t.Fatalf("not a cut form:\n%s", first)
	}
	p.a.glance.armedMS = 0
	p.types("4keep the old")
	if last := screenOf(p.a, 80, 24); !strings.Contains(last, "keep the old") || !strings.Contains(last, " of 4 options shown") || strings.Contains(last, "1  Go") {
		t.Fatalf("the typed option is out of sight:\n%s", last)
	}
	if closed := show(&memberGlance{answerable: true}); strings.Contains(closed, "options shown") || p.a.glance.tight || p.draft() != "keep the old" {
		t.Fatalf("message field %q:\n%s", p.draft(), closed)
	}
	if again := show(form()); !strings.Contains(again, "▸ 1  Go") || !strings.Contains(again, " of 4 options shown") || p.a.glance.choice != 0 {
		t.Fatalf("option %d of the last answer is selected:\n%s", p.a.glance.choice+1, again)
	}
}
