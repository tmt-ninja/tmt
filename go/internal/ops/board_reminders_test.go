package ops

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestReminderTab(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	a.snapshot().Preferences.LiveBoardOff = false
	a.key(plainKey(tui.CharKey('5')))
	b := tui.EmptyBuffer(tui.NewRect(0, 0, 84, 24))
	a.renderFrame(b)
	if !strings.Contains(strings.Join(frameText(b), "\n"), "Reminders") || len(a.jobs) != 1 {
		t.Fatalf("missing reminder view or lane read: %v", frameText(b))
	}
}

func drawReminders(a *boardApp, w, h uint16) string {
	b := tui.EmptyBuffer(tui.NewRect(0, 0, w, h))
	a.renderFrame(b)
	return strings.Join(frameText(b), "\n")
}

func reminderScene(t *testing.T) *boardApp {
	t.Helper()
	a := sceneBoard(t, boardLooks()[0].look)
	a.snapshot().Preferences.LiveBoardOff = false
	a.key(plainKey(tui.CharKey('2')))
	clickBoardLabel(t, a, strings.Split(drawReminders(a, 84, 24), "\n"), "Reminders")
	if a.reminders == nil || len(a.jobs) != 1 {
		t.Fatal("click did not open Reminders")
	}
	return a
}

func reminderRun(t *testing.T, a *boardApp, core *Core) {
	t.Helper()
	if len(a.jobs) != 1 {
		t.Fatalf("expected one job, got %d", len(a.jobs))
	}
	job := a.jobs[0]
	a.jobs = nil
	a.Apply(job.Run(core))
}

func TestReminderListReadOnly(t *testing.T) {
	a := reminderScene(t)
	core := fakeTMT(t, `body=$(cat)
 case "$body" in
 *'"operation":"digest.rules.list"'*) echo '{"items":[{"id":"other","trigger":{"kind":"hook"}},{"id":"daily","actor":"`+sceneMember+`","revision":7,"enabled":true,"mode":"enforce","trigger":{"kind":"discipline","mode":"active","zone":"UTC","cron":"0 9 * * 1-5"},"check":{"kind":"none"},"scope":{"seats":["*"]},"output":{"prompt":"Read notes"},"reason":"Keep context"}]}' ;;
 esac`)
	reminderRun(t, a, core)
	p := a.reminders
	if len(p.rules) != 1 || p.hidden != 1 || p.selected != "daily" {
		t.Fatal(p)
	}
	for _, size := range [][2]uint16{{1, 1}, {16, 6}, {45, 12}, {80, 24}, {120, 30}} {
		got := drawReminders(a, size[0], size[1])
		if size[0] >= 80 && !strings.Contains(got, "Read notes") {
			t.Fatal(got)
		}
	}
	for _, key := range "ne xd" {
		a.key(plainKey(tui.CharKey(key)))
	}
	pressKey(a, tui.KeyEnter, 0)
	if len(a.jobs) != 0 || a.modalOpen() || !p.rules[0].enabled || p.selected != "daily" {
		t.Fatal("read-only rule admitted an editor or mutation")
	}
}

func TestReminderReadAfterClose(t *testing.T) {
	a := reminderScene(t)
	first := a.jobs[0]
	a.jobs = nil
	pressKey(a, tui.KeyEsc, 0)
	a.openReminders()
	a.Apply(first.Run(fakeTMT(t, `echo '{"items":[]}'`)))
	if !a.reminders.reading {
		t.Fatal("stale result applied to new view")
	}
}

func TestReminderSimilarRows(t *testing.T) {
	a := reminderScene(t)
	p := a.reminders
	p.reading = false
	a.jobs = nil
	r := reminderRule{id: "handoff-a", name: "Handoff", target: sceneMember, revision: 3, compact: true, enabled: true, prompt: "Review"}
	other := r
	other.id = "handoff-b"
	p.replace([]reminderRule{other, r}, 0)
	draw := func() string { return drawReminders(a, 60, 23) }
	frame := draw()
	if !strings.Contains(frame, "1. Handoff") || !strings.Contains(frame, "2. Handoff") {
		t.Fatal(frame)
	}
	for _, hit := range p.hits {
		if hit.id == other.id {
			clickAt(a, hit.area)
			break
		}
	}
	if got := draw(); p.selected != other.id || !strings.Contains(got, "handoff-b") || !strings.Contains(got, "▌  2. Handoff") {
		t.Fatal(got)
	}
	p.team.members[0].Name = "review-worker-for-the-second-shift"
	r.name = "Review the release checklist on Mondays"
	other.name = "Review the release checklist on Tuesdays"
	p.replace([]reminderRule{r, other}, 0)
	frame = drawReminders(a, 32, 15)
	if !strings.Contains(frame, "1. Review") || !strings.Contains(frame, "2. Review") {
		t.Fatal(frame)
	}
	for _, want := range []string{"Tuesdays", "Send to", "second-shift", "handoff-b"} {
		if !strings.Contains(frame, want) {
			t.Errorf("missing %q in readable details\n%s", want, frame)
		}
	}
}

func TestReminderFind(t *testing.T) {
	a := reminderScene(t)
	p := a.reminders
	a.jobs = nil
	a.workspace.Query = "unrelated"
	find := func() { a.key(plainKey(tui.CharKey('/'))) }
	find()
	if a.menu != nil {
		t.Fatal("finder opened during load")
	}
	p.reading = false
	p.replace(nil, 1)
	find()
	if a.menu != nil || strings.Contains(drawReminders(a, 84, 24), "Find") {
		t.Fatal("finder offered for an empty team")
	}
	p.replace([]reminderRule{
		{id: "one", name: "Handoff is:off", target: "*", enabled: true, compact: true},
		{id: "second", name: "Review", target: sceneMember, enabled: true, compact: true},
		{id: "third", name: "Review", target: sceneMember, cron: "0 9 * * *", zone: "Asia/Taipei", prompt: "private", reason: "private"},
	}, 1)
	p.problem = "Refresh first"
	find()
	if a.menu != nil {
		t.Fatal("finder opened on an error")
	}
	p.problem = ""
	p.selectRule("second")
	if got := drawReminders(a, 36, 15); !strings.Contains(got, "/ find") {
		t.Fatal(got)
	}
	for _, q := range []string{"THIRD", "09:00", "is:off", "taipei"} {
		find()
		if a.menu == nil || a.menu.selected != 1 || len(a.menu.entries) != 3 ||
			!strings.HasPrefix(a.menu.entries[1].label, "2. Review") || !strings.HasPrefix(a.menu.entries[2].label, "3. Review") {
			t.Fatal("finder lost selection or duplicate identity")
		}
		a.paste(q)
		if len(a.menu.entries) != 1 || a.menu.entries[0].id != "third" {
			t.Fatalf("wrong results for %q", q)
		}
		pressKey(a, tui.KeyEsc, 0)
		if a.menu != nil || p.selected != "second" {
			t.Fatal("cancel changed selection")
		}
	}
	find()
	a.paste("private")
	pressKey(a, tui.KeyEnter, 0)
	if got := drawReminders(a, 36, 15); a.menu == nil || !strings.Contains(got, "No match") || !strings.Contains(got, "Esc back") || p.selected != "second" {
		t.Fatal(got)
	}
	pressKey(a, tui.KeyEsc, 0)
	find()
	for _, ch := range "worker" {
		a.key(plainKey(tui.CharKey(ch)))
	}
	if len(a.menu.entries) != 2 {
		t.Fatal("expected both recipient matches")
	}
	pressKey(a, tui.KeyDown, 0)
	pressKey(a, tui.KeyEnter, 0)
	if a.menu != nil || p.selected != "third" || len(a.jobs) != 0 || a.workspace.Query != "unrelated" {
		t.Fatal("jump should only select the result")
	}
	find()
	a.paste("IS:ON")
	if len(a.menu.entries) != 2 || a.menu.entries[0].id != "one" || a.menu.entries[1].id != "second" {
		t.Fatal("enabled results did not retain the original order")
	}
	p.replace(p.rules[1:], 0)
	pressKey(a, tui.KeyEnter, 0)
	if p.selected != "third" || !strings.Contains(drawReminders(a, 84, 24), "Reopen Find") {
		t.Fatal("jump to a removed rule changed the selection or failed silently")
	}
}

func TestReminderFindPointer(t *testing.T) {
	a := reminderScene(t)
	p := a.reminders
	a.jobs = nil
	p.reading = false
	p.replace([]reminderRule{
		{id: "one", name: "Briefing", target: "*", compact: true, revision: 1},
		{id: "two", name: strings.Repeat("Long ", 8) + "handover", target: sceneMember, compact: true, revision: 2},
	}, 0)
	frame := drawReminders(a, 84, 24)
	for _, hit := range p.hits {
		if hit.key == '/' {
			clickAt(a, hit.area)
			break
		}
	}
	if a.menu == nil || !strings.Contains(frame, "Find") {
		t.Fatal(frame)
	}
	drawReminders(a, 36, 15)
	list := a.menu.surface.state.frame.List
	a.mouse(tui.MouseEvent{Kind: tui.MouseScrollDown, Column: list.Viewport.X, Row: list.Viewport.Y})
	if a.menu.selected != 1 || p.selected != "one" {
		t.Fatal("wheel leaked through to the board")
	}
	a.paste("handover")
	if got := drawReminders(a, 36, 15); !strings.Contains(got, "Off worker") || !strings.Contains(got, "1/2") {
		t.Fatal(got)
	}
	clickAt(a, a.menu.surface.state.frame.List.Geometry[0].Visible)
	if a.menu != nil || p.selected != "two" {
		t.Fatal("jump did not select the second reminder")
	}
}

func TestReminderReading(t *testing.T) {
	a := reminderScene(t)
	p := a.reminders
	p.reading = false
	p.replace([]reminderRule{
		{id: "long", name: "Checklist", revision: 3, target: "*", compact: true, prompt: "Start here\nSecond line\n" + strings.Repeat("Review the notes.\n", 24) + "Final instruction", actor: sceneMember, reason: "Recheck"},
		{id: "other", name: "Review", revision: 1, target: "*", compact: true, prompt: "Short reminder"},
	}, 0)
	draw := func() string { return drawReminders(a, 60, 18) }
	first := draw()
	if !strings.Contains(first, "PgUp") || strings.Contains(first, "Start here Second line") || !strings.Contains(first, "Second line") {
		t.Fatal(first)
	}
	pressKey(a, tui.KeyPageDown, 0)
	if got := draw(); strings.Contains(got, "Start here") || p.selected != "long" {
		t.Fatal(got)
	}
	before := p.detail.Offset()
	a.mouse(tui.MouseEvent{Kind: tui.MouseScrollDown, Column: 14, Row: 12})
	if p.selected != "long" || p.detail.Offset() != before+tui.WheelLines {
		t.Fatal("wheel over detail should scroll only the message")
	}
	for range 8 {
		pressKey(a, tui.KeyPageDown, 0)
	}
	if got := draw(); !strings.Contains(got, "Final instruction") || !strings.Contains(got, "Rule ID") || !strings.Contains(got, "Recheck") {
		t.Fatal(got)
	}
	pressKey(a, tui.KeyPageUp, 0)
	if got := draw(); strings.Contains(got, "Rule ID") {
		t.Fatal(got)
	}
	a.mouse(tui.MouseEvent{Kind: tui.MouseScrollDown, Column: 14, Row: 5})
	if got := draw(); !strings.Contains(got, "Short reminder") || strings.Contains(got, "PgUp") {
		t.Fatal(got)
	}
	pressKey(a, tui.KeyUp, 0)
	if got := draw(); !strings.Contains(got, "Start here") {
		t.Fatal(got)
	}
}

func TestReminderNarrowDetail(t *testing.T) {
	// A wide grapheme on the boundary wraps as one display unit.
	lines := reminderLines("1234\U0001F469\u200D\U0001F4BB\n\nNext", 5)
	if len(lines) != 4 || strings.TrimSpace(lines[1]) != "\U0001F469\u200D\U0001F4BB" || lines[2] != "" || lines[3] != "Next" {
		t.Fatal(lines)
	}
	a := reminderScene(t)
	p := a.reminders
	p.reading = false
	p.replace([]reminderRule{{id: "one", name: strings.Repeat("Long name ", 10), target: "*", prompt: strings.Repeat("Check notes.\n", 20), compact: true, revision: 42}}, 0)
	if got := drawReminders(a, 60, 18); !strings.Contains(got, "tmt digest rules") || !strings.Contains(got, "PgUp/PgDn") {
		t.Fatal(got)
	}
	pressKey(a, tui.KeyPageDown, 0)
	if got := drawReminders(a, 120, 48); strings.Contains(got, "PgUp") || !strings.Contains(got, "Revision 42") || p.detail.Offset() != 0 {
		t.Fatal(got)
	}
}

func TestReminderReadStates(t *testing.T) {
	a := reminderScene(t)
	p := a.reminders
	draw := func() string { return drawReminders(a, 36, 15) }
	if got := draw(); !strings.Contains(got, "Loading reminders") || len(p.hits) != 0 || strings.Contains(got, "refresh") {
		t.Fatal(got)
	}
	reminderRun(t, a, fakeTMT(t, `echo '{"items":[{"id":"cli-only"}]}'`))
	if got := draw(); !strings.Contains(got, "No reminders") || !strings.Contains(got, "CLI") || !strings.Contains(got, "tmt digest rules") || strings.Contains(got, "Team ›") {
		t.Fatal(got)
	}
	press := func(k rune) { a.key(plainKey(tui.CharKey(k))) }
	press('r')
	reminderRun(t, a, fakeTMT(t, `echo '{"error":{"code":"UNAVAILABLE","message":"Could not read the reminder list. The team is unavailable."}}'; exit 1`))
	got := draw()
	if !strings.Contains(got, "unavailable.") || !strings.Contains(got, "Refresh") || strings.Contains(got, "+ New") || strings.Contains(got, "Saved") {
		t.Fatal(got)
	}
	press('n')
	if a.modalOpen() || len(a.jobs) != 0 {
		t.Fatal("edit admitted on read failure")
	}
	for _, hit := range p.hits {
		if hit.key == 'r' {
			a.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: hit.area.X, Row: hit.area.Y})
		}
	}
	reminderRun(t, a, fakeTMT(t, `echo '{"items":[]}'`))
	if got := draw(); !strings.Contains(got, "No reminders") || !strings.Contains(got, "tmt digest rules") || strings.Contains(got, "unavailable") || strings.Contains(got, "CLI") {
		t.Fatal(got)
	}
	a.snapshot().Roster.Squads = nil
	press('r')
	if got := draw(); !strings.Contains(got, "No available squad") || strings.Contains(got, "+ New") || strings.Contains(got, "Team ›") {
		t.Fatal(got)
	}
}

func TestReminderPointerBounds(t *testing.T) {
	a := reminderScene(t)
	p := a.reminders
	p.reading = false
	a.jobs = nil
	p.replace([]reminderRule{
		{id: "a", name: "Alpha", target: "*", compact: true, prompt: "Check"},
		{id: "b", name: "Beta", target: "*", compact: true, prompt: "Check"},
	}, 0)
	got := drawReminders(a, 36, 18)
	if strings.Contains(got, "STATE   T") || strings.Contains(got, "Off     A") {
		t.Errorf("partial trigger column\n%s", got)
	}
	for _, row := range []uint16{0, 1, 2, 16, 17} {
		a.mouse(tui.MouseEvent{Kind: tui.MouseScrollDown, Row: row, Column: 4})
		if p.selected != "a" {
			t.Fatalf("wheel at row %d moved selection", row)
		}
	}
	var target tui.Rect
	for _, h := range p.hits {
		if h.id == "b" {
			target = h.area
		}
	}
	if target.IsEmpty() {
		t.Fatal(got)
	}
	mouse := func(kind tui.MouseEventKind) {
		a.mouse(tui.MouseEvent{Kind: kind, Button: tui.MouseLeft, Column: target.X, Row: target.Y})
	}
	mouse(tui.MouseMoved)
	if a.pointerCue != target || p.selected != "a" {
		t.Fatal("hover should only highlight the row")
	}
	mouse(tui.MouseScrollDown)
	if p.selected != "b" {
		t.Fatal("wheel inside list did not move")
	}
	mouse(tui.MouseScrollUp)
	mouse(tui.MouseDown)
	if p.selected != "b" {
		t.Fatal("row click must only select")
	}
	a.reminderAction('r')
	mouse(tui.MouseScrollUp)
	if p.selected != "b" {
		t.Fatal("loading retained list geometry")
	}
}

func TestReminderShellAndHelp(t *testing.T) {
	a := reminderScene(t)
	reminderRun(t, a, fakeTMT(t, `echo '{"items":[]}'`))
	p := a.reminders
	draw := func() string { return drawReminders(a, 132, 32) }
	draw()
	a.key(plainKey(tui.CharKey('?')))
	if a.help == nil {
		t.Fatal("help did not open")
	}
	got := draw()
	for _, part := range []string{"Home", "End", "Esc", "PgUp", "tmt digest rules", "list|show|set|delete", "--team", "is:off"} {
		if !strings.Contains(got, part) {
			t.Errorf("help missing %s", part)
		}
	}
	for _, s := range a.helpModel().Sections {
		if s.ID == "bindings" {
			t.Error("underlying tab bindings advertised inside Reminders")
		}
	}
	a.key(plainKey(tui.CharKey('n')))
	if a.reminders != p || a.help == nil {
		t.Fatal("help leaked n")
	}
	pressKey(a, tui.KeyEsc, 0)
	core := fakeTMT(t, `test "$*" = 'remote open --open' || exit 1; echo "opened web"`)
	for _, mouse := range []bool{false, true} {
		draw()
		if mouse {
			if a.webArea == nil {
				t.Fatal("missing web hit")
			}
			a.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: a.webArea.X, Row: a.webArea.Y})
		} else {
			a.key(plainKey(tui.CharKey('g')))
		}
		reminderRun(t, a, core)
		if got := draw(); !strings.Contains(got, "opened web") || a.reminders != p {
			t.Fatal(got)
		}
	}
	a.key(plainKey(tui.CharKey('w')))
	if a.recovery == nil || !a.recovery.active || len(a.jobs) != 1 {
		t.Fatal("snapshot shortcut unavailable")
	}
}

func TestActivityCompactStrip(t *testing.T) {
	for _, width := range []uint16{26, 36, 54, 80} {
		a := liveScene(t, "live-activity", boardLooks()[0].look)
		draw := func() []string { return strings.Split(drawReminders(a, width, 15), "\n") }
		lines := draw()
		if !strings.Contains(lines[1], "Activity") || len(a.tabHits) != 3 || len(a.activityHits) != 2 {
			t.Fatal(lines[:3])
		}
		clickBoardLabel(t, a, lines, "Reminders")
		if a.reminders == nil || a.tab != TabActivity {
			t.Fatal("missing reminders")
		}
		draw()
		clickAt(a, a.activityHits[0].area)
		if a.activityViewOpen() || a.tab != TabActivity {
			t.Fatal("missing overview")
		}
		draw()
		clickAt(a, a.tabHits[2].area)
		if !a.flow.open || a.activityViewOpen() {
			t.Fatal("missing Flow")
		}
	}
}

func TestReminderCompactBoundKey(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	a.snapshot().Preferences.LiveBoardOff = false
	a.key(plainKey(tui.CharKey('2')))
	keys := WorkspaceKeys{Bindings: a.bindings(), Sources: map[string]string{"5": "section"}}
	keys.Bindings["5"] = mustParseAction("help")
	a.snapshot().Sections = map[OpsTarget]map[OpsKeyScope]WorkspaceKeys{*a.workspace.Selected: {a.scope(): keys}}
	strip := strings.Split(drawReminders(a, 48, 12), "\n")[2]
	if strings.Contains(strip, "5") || !strings.Contains(strip, "Reminders") {
		t.Fatal(strip)
	}
	a.key(plainKey(tui.CharKey('5')))
	if a.help == nil || a.reminders != nil {
		t.Fatal("custom key should still open help")
	}
	pressKey(a, tui.KeyEsc, 0)
	drawReminders(a, 26, 12)
	for _, hit := range a.activityHits {
		if hit.tab == 1 {
			clickAt(a, hit.area)
		}
	}
	if a.reminders == nil {
		t.Fatal("unbound tab needs a complete mouse target")
	}
}

func TestReminderCompactNavigation(t *testing.T) {
	a := reminderScene(t)
	p := a.reminders
	a.jobs = nil
	p.reading = false
	p.replace([]reminderRule{
		{id: "one", name: "Alpha", target: "*", enabled: true, compact: true},
		{id: "two", name: "Beta", target: "*", enabled: true, compact: true},
		{id: "three", name: "Gamma", target: "*", enabled: true, compact: true},
		{id: "four", name: "Fourth", target: sceneMember, enabled: true, compact: true},
		{id: "five", name: "Last", target: sceneMember, enabled: true, compact: true, prompt: strings.Repeat("Check\n", 12)},
	}, 0)
	if got := drawReminders(a, 36, 15); !strings.Contains(got, "1/5") {
		t.Error(got)
	}
	pressKey(a, tui.KeyEnd, 0)
	for _, size := range [][2]uint16{{36, 15}, {26, 12}, {54, 18}} {
		got := drawReminders(a, size[0], size[1])
		parts := strings.Split(got, "\n")
		if !strings.Contains(parts[2], "Reminders") || !strings.Contains(got, "PgUp") || !strings.Contains(got, "▌  Last") || !strings.Contains(got, "▾ worker") {
			t.Fatal(got)
		}
		if size[0] == 36 && strings.Contains(got, "Whole team") {
			t.Fatal("empty heading above worker group", got)
		}
	}
	if got := drawReminders(a, 26, 12); !strings.Contains(got, "5/5") {
		t.Error(got)
	}
	pressKey(a, tui.KeyPageDown, 0)
	offset := p.detail.Offset()
	a.key(tui.NewKeyEvent(tui.CharKey('p'), tui.KeyModControl))
	a.paste("help")
	drawReminders(a, 26, 12)
	pressKey(a, tui.KeyEnter, 0)
	if got := drawReminders(a, 26, 12); a.help == nil || !strings.Contains(got, "Select a rule") {
		t.Fatal(got)
	}
	pressKey(a, tui.KeyEsc, 0)
	if got := drawReminders(a, 36, 15); a.reminders != p || p.selected != "five" || offset == 0 || p.detail.Offset() != offset {
		t.Fatal(got)
	}
	for _, hit := range a.tabHits {
		if hit.tab == 1 {
			a.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: hit.area.X, Row: hit.area.Y})
		}
	}
	if a.reminders != nil || a.tab != TabActivity {
		t.Fatal("compact strip lost Activity target")
	}
}

func TestReminderLongError(t *testing.T) {
	a := reminderScene(t)
	reminderRun(t, a, fakeTMT(t, `echo '{"items":[]}'`))
	p := a.reminders
	p.problem = strings.Repeat("Read failed. ", 35) + "Try again."
	draw := func() string { return drawReminders(a, 32, 12) }
	if got := draw(); !strings.Contains(got, "PgUp/PgDn") || !strings.Contains(got, "Refresh") || strings.Contains(got, "+ New") {
		t.Fatal(got)
	}
	pressKey(a, tui.KeyPageDown, 0)
	if p.detail.Offset() == 0 {
		t.Fatal("error did not scroll")
	}
	for range 6 {
		a.mouse(tui.MouseEvent{Kind: tui.MouseScrollDown, Row: 4, Column: 2})
	}
	if got := draw(); !strings.Contains(got, "Try again.") {
		t.Fatal(got)
	}
	a.reminderAction('r')
	reminderRun(t, a, fakeTMT(t, `echo '{"items":[]}'`))
	if got := draw(); p.detail.Offset() != 0 || !strings.Contains(got, "No reminders") || strings.Contains(got, "Try again.") {
		t.Fatal(got)
	}
}

func TestReminderShellTargets(t *testing.T) {
	for _, target := range []string{"snapshots", "driver", "setup key", "go to", "rebound web"} {
		t.Run(target, func(t *testing.T) {
			a := reminderScene(t)
			reminderRun(t, a, fakeTMT(t, `echo '{"items":[]}'`))
			p := a.reminders
			a.driverKeys = &KeyObservation{Driver: KeyTmux}
			if target == "rebound web" {
				config, err := configAt(t, sceneConfig+"[bind]\nV = 'open-web'\n")
				if err != nil {
					t.Fatal(err)
				}
				if err := a.snapshot().configure(config); err != nil {
					t.Fatal(err)
				}
				a.snapshot().Preferences.LiveBoardOff = false
			}
			drawReminders(a, 160, 32)
			click := func(area tui.Rect) {
				t.Helper()
				if area.IsEmpty() {
					t.Fatal("control not painted")
				}
				a.mouse(tui.MouseEvent{Kind: tui.MouseMoved, Column: area.X, Row: area.Y})
				if a.pointerCue != area || len(a.jobs) != 0 {
					t.Fatal("hover missed control or started work")
				}
				clickAt(a, area)
			}
			switch target {
			case "snapshots":
				click(a.snapshotHit)
				if a.recovery == nil || !a.recovery.active {
					t.Fatal("missing snapshot picker")
				}
			case "driver", "setup key":
				if target == "driver" {
					if a.driverChipArea == nil {
						t.Fatal("missing driver")
					}
					click(*a.driverChipArea)
				} else {
					a.key(plainKey(tui.CharKey('i')))
				}
				if a.terminalKeys == nil {
					t.Fatal("driver setup did not open")
				}
			case "go to":
				click(a.goToHit)
				if a.menu == nil || !strings.Contains(a.menu.title, "Go to") {
					t.Fatal("missing Go to")
				}
			case "rebound web":
				a.key(plainKey(tui.CharKey('V')))
				reminderRun(t, a, fakeTMT(t, `test "$*" = 'remote open --open' || exit 1; echo "rebound web"`))
				if a.notice == nil || a.notice.text != "rebound web" {
					t.Fatal("custom shell binding ignored")
				}
			}
			if a.reminders != p {
				t.Fatal("shell action changed tab")
			}
		})
	}
}

func TestReminderRosterRecovery(t *testing.T) {
	a := reminderScene(t)
	reminderRun(t, a, fakeTMT(t, `echo '{"items":[]}'`))
	a.snapshot().Roster.Squads = nil
	a.reminderAction('r')
	board := &BoardSession{app: a}
	if !board.WantsReload() {
		t.Fatal("refresh only checked the old roster")
	}
	job, ok := board.Reload()
	if !ok {
		t.Fatal("roster reload not scheduled")
	}
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	a.Apply(job.Run(homeTMT(t)))
	if a.err != nil || a.reminders.team.room != sceneRoom || !a.reminders.reading {
		t.Fatalf("squad did not recover: %+v", a.reminders)
	}
	reminderRun(t, a, fakeTMT(t, `echo '{"items":[]}'`))
	if got := drawReminders(a, 40, 16); !strings.Contains(got, "No reminders") || !strings.Contains(got, "tmt digest rules") {
		t.Fatal(got)
	}
}
