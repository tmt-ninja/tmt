package ops

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func dispatchScene(t *testing.T, look Look) *boardApp {
	t.Helper()
	a := orchFixtureCase(t, "orchestration-plans", look)
	a.orch.section = sectionAgents
	s := a.snapshot()
	s.Roster.Members = map[string]*OpsMember{}
	group := OpsSquad{RoomID: orchJobRoom, Name: "studio", Observation: ObservationComplete}
	for _, m := range a.orch.snapshot().document.members {
		id := m.identityID
		s.Roster.Members[id] = &OpsMember{ID: id, Name: m.name, State: ptr("idle"), Presence: ptr(true), Activity: ObservedActivity{Phase: PhaseIdle}}
		group.Members = append(group.Members, id)
		s.Rows[memberTarget(&group.RoomID, id)] = Obj("name", m.name, "id", id)
	}
	s.Roster.Squads = []OpsSquad{group}
	a.workspace.Selected = ptr(memberTarget(&group.RoomID, orchRosterID(6)))
	a.rosterGen++
	return a
}

func dispatchHit(t *testing.T, a *boardApp, cmd string) tui.Rect {
	t.Helper()
	for _, hit := range a.orch.hits {
		if hit.control.command == cmd {
			return hit.area
		}
	}
	t.Fatalf("missing %q on %d", cmd, a.orch.section)
	return tui.Rect{}
}

func TestDispatchRecipientRoutesAndSchedule(t *testing.T) {
	for _, w := range []uint16{60, 80, 110, 144, 188} {
		a := dispatchScene(t, boardLooks()[0].look)
		paint := func() string { return screenOf(a, w, 24) }
		people := paint()
		if !strings.Contains(people, "RECEIVES") || strings.Contains(people, "TOK saved") || !strings.Contains(people, "night-1") {
			t.Fatalf("people %d:\n%s", w, people)
		}
		clickAt(a, dispatchHit(t, a, "Routes"))
		_, to := a.matrixSelected()
		if a.orch.section != sectionMatrix || to == nil || to.identityID != orchRosterID(6) {
			t.Fatalf("lost route to recipient at %d", w)
		}
		paint()
		pressKey(a, tui.KeyEsc, 0)
		paint()
		pressKey(a, tui.KeyEnter, 0)
		if a.menu == nil || !strings.Contains(a.menu.title, "night-1") {
			t.Fatalf("Enter did not adjust recipient at %d", w)
		}
		pressKey(a, tui.KeyEsc, 0)
		paint()
		clickAt(a, dispatchHit(t, a, "Rules"))
		if screen := paint(); !strings.Contains(screen, "Schedule") || a.orch.section != sectionDeck {
			t.Fatalf("schedule %d:\n%s", w, screen)
		}
		clickAt(a, dispatchHit(t, a, "Savings"))
		paint()
		clickAt(a, dispatchHit(t, a, "Usage"))
		paint()
		clickAt(a, dispatchHit(t, a, "cost"))
		if !a.activityData.cost {
			t.Fatal("cost control")
		}
		paint()
		clickAt(a, dispatchHit(t, a, "People"))
		if a.orch.section != sectionAgents {
			t.Fatal("return")
		}
	}
}

func TestRuleFieldEditing(t *testing.T) {
	a := dispatchScene(t, boardLooks()[0].look)
	a.recipientRule("batch")
	f := a.orch.form
	f.state.Focus = tui.Focus{Kind: tui.FocusField, Index: 1}
	screenOf(a, 36, 15)
	width := int(f.valuesAt[1].Width)
	targets := "@" + strings.Repeat("x", 2*width-1)
	f.values[1] = tui.NewEditor(targets)
	if got := screenOf(a, 36, 15); !strings.Contains(got, strings.Repeat("x", width)) || a.inputCaret == nil {
		t.Errorf("exact fit hid the target:\n%s", got)
	}
	pressKey(a, tui.KeyTab, 0)
	drawSized(a, 36, 15)
	r := f.valuesAt[1]
	clickAt(a, tui.NewRect(r.X, r.Y, 1, 1))
	if f.values[1].Cursor() != 0 {
		t.Error("click at start of visible preview landed in the hidden tail")
	}
	pressKey(a, tui.KeyEnd, 0)
	pressKey(a, tui.KeyHome, 0)
	a.paste("glob:*, ")
	if got := f.values[1].String(); got != "glob:*, "+targets {
		t.Errorf("Home pasted in a wrapped fragment: %q", got)
	}
	pressKey(a, tui.KeyEnd, 0)
	a.key(tui.NewKeyEvent(tui.CharKey('u'), tui.KeyModControl))
	if got := f.values[1].String(); got != "" {
		t.Errorf("Ctrl+U left hidden targets: %q", got)
	}
	f.values[1] = tui.NewEditor("@night-1")
	a.paste(strings.Repeat("x", planMaxField))
	if got := screenOf(a, 36, 15); !strings.Contains(got, "1024 bytes") || f.values[1].String() != "@night-1" {
		t.Errorf("paste rejection:\n%s", got)
	}
	f.values[1] = tui.NewEditor(strings.Repeat("x", planMaxField-1))
	a.key(plainKey(tui.CharKey('界')))
	if !strings.Contains(f.issue, "1024 bytes") || len(f.values[1].String()) != planMaxField-1 {
		t.Error("typing must report the same byte limit without truncating the draft")
	}
	a.key(plainKey(tui.CharKey('y')))
	if f.issue != "" || !strings.HasSuffix(f.values[1].String(), "y") {
		t.Error("edit at the byte limit did not recover")
	}
}

func TestRulePreviewRevealsProblem(t *testing.T) {
	for _, tc := range []struct {
		field int
		bad   string
	}{{0, ""}, {1, "@missing"}, {2, "weekly"}, {3, "x"}, {6, "1441"}, {9, "lots"}} {
		a := dispatchScene(t, boardLooks()[0].look)
		a.recipientRule("batch")
		f := a.orch.form
		valid := f.values[tc.field].String()
		f.values[tc.field] = tui.NewEditor(tc.bad)
		f.state.Focus = tui.Focus{Kind: tui.FocusButtons, Index: 0}
		drawSized(a, 36, 15)
		pressKey(a, tui.KeyEnter, 0)
		got := screenOf(a, 36, 15)
		if f.issue == "" || f.state.Focus != (tui.Focus{Kind: tui.FocusField, Index: tc.field}) || f.valuesAt[tc.field].IsEmpty() || f.values[tc.field].String() != tc.bad || len(a.jobs) != 0 {
			t.Errorf("failed to reveal %s without submitting:\n%s", planLabels[tc.field], got)
			continue
		}
		if tc.field == 6 && (!strings.Contains(got, "1–1440") || !strings.Contains(got, "Batch (min)  1441") || a.notice != nil) {
			t.Error(got)
		}
		f.values[tc.field] = tui.NewEditor(valid)
		pressKey(a, tui.KeyEnter, 0)
		if !f.waiting || len(a.jobs) != 1 || f.issue != "" {
			t.Error("corrected rule must preview once without the previous error")
		}
	}
}

func TestDispatchDraftBeforeWrite(t *testing.T) {
	for _, test := range []struct{ preset, mode string }{{"quiet", "urgent"}, {"batch", "batch"}} {
		a := dispatchScene(t, boardLooks()[0].look)
		drawSized(a, 100, 32)
		a.recipientRule(test.preset)
		f := a.orch.form
		if f == nil {
			t.Fatal("no draft")
		}
		m, problem := f.mutation(false, a.orch.snapshot().document.members)
		if problem != "" {
			t.Fatal(problem)
		}
		if mode, _ := Str(Path(m, "candidate", "fields", "receiving", "mode")); mode != test.mode {
			t.Fatalf("mode %s", mode)
		}
		targets, _ := Arr(Path(m, "candidate", "targets"))
		if len(targets) != 1 || Path(targets[0], "id") != orchRosterID(6) || len(a.jobs) != 0 {
			t.Fatal("preset retargeted or wrote immediately")
		}
		if test.preset == "quiet" && Path(m, "candidate", "schedule", "end") != "08:00" {
			t.Fatal("schedule")
		}
		drawSized(a, 100, 32)
		pressKey(a, tui.KeyEsc, 0)
		if a.planFormShown() || len(a.jobs) > 0 {
			t.Fatal("cancel applied rule")
		}
	}
}
func TestDispatchRuleAdmission(t *testing.T) {
	a := dispatchScene(t, boardLooks()[0].look)
	drawSized(a, 120, 36)
	a.recipientRule("quiet")
	f := a.orch.form
	if f == nil || f.values[1].String() != "@night-1" {
		t.Fatal("expected readable, bound target")
	}
	members := a.orch.snapshot().document.members
	duplicate := append(slices.Clone(members), orchMember{name: "night-1", identityID: orchRosterID(60)})
	if _, problem := f.mutation(false, duplicate); problem == "" {
		t.Fatal("ambiguous name accepted")
	}
	swapped := slices.Clone(members)
	for i := range swapped {
		if swapped[i].identityID == orchRosterID(6) {
			swapped[i].identityID = orchRosterID(60)
		}
	}
	if _, problem := f.mutation(false, swapped); problem == "" {
		t.Fatal("reassigned name accepted")
	}
	m, problem := f.mutation(false, members)
	if problem != "" {
		t.Fatal(problem)
	}
	drawSized(a, 120, 36)
	pressKey(a, tui.KeyEnter, 0)
	pressKey(a, tui.KeyEnter, 0)
	if !f.waiting || len(a.TakeJobs()) != 1 {
		t.Fatal("expected one preview")
	}
	a.orchPreviewed("Review rule changes", m, Obj("mutation", m, "changes", []any{}), nil)
	screen := screenOf(a, 120, 36)
	for _, word := range []string{"night-1", "22:00", "urgent", "No member's effective policy changes"} {
		if !strings.Contains(screen, word) {
			t.Fatalf("missing %q in preview\n%s", word, screen)
		}
	}
	pressKey(a, tui.KeyEnter, 0)
	pressKey(a, tui.KeyEnter, 0)
	if !f.waiting || len(a.jobs) != 1 {
		t.Fatal("expected one write")
	}
}

func TestDispatchMultiRoomTimer(t *testing.T) {
	for _, stale := range []bool{false, true} {
		a := activityJobsCase(t)
		id := *a.orch.selected
		a.snapshot().Roster.Squads = []OpsSquad{
			{Name: "first", RoomID: sceneRoom, Members: []string{id}},
			{Name: "second", RoomID: orchRosterID(87), Members: []string{id}},
		}
		a.orchBound("JobNew", false)
		if a.menu == nil || len(a.menu.entries) != 2 || a.cron.draft != nil {
			t.Fatal("expected an explicit squad choice")
		}
		entry := a.menu.entries[1]
		a.menu = nil
		if stale {
			a.snapshot().Roster.Squads[1].Members = nil
		}
		a.menuChoose(entry)
		if stale {
			if a.cron.draft != nil {
				t.Fatal("stale link opened a timer")
			}
		} else if d := a.cron.draft; d == nil || d.req.change.RoomID != orchRosterID(87) || d.scopeOwner != id {
			t.Fatal("lost timer scope")
		}
	}
}

func TestDispatchTimePreviewIsReadOnly(t *testing.T) {
	a := dispatchScene(t, boardLooks()[0].look)
	a.orch.followNow = false
	a.dispatchCommand("Rules")
	for _, key := range []string{"PlanToggle", "JobNew", "FocusHour", "EndFocus", "OrchestrationEdit"} {
		a.orchBound(key, false)
	}
	if a.orch.form != nil || a.confirm != nil || len(a.jobs) > 0 {
		t.Fatal("time preview changed a rule")
	}
	a = activityJobsCase(t)
	a.orch.followNow = false
	for _, key := range []string{"PlanToggle", "JobNew", "JobRun", "OrchestrationEdit"} {
		a.orchBound(key, false)
	}
	if a.cron.draft != nil || a.confirm != nil || len(a.jobs) > 0 {
		t.Fatal("time preview changed a job")
	}
}

func TestDispatchSelectionAndSnapshot(t *testing.T) {
	a := dispatchScene(t, boardLooks()[0].look)
	drawSized(a, 144, 36)
	old := dispatchHit(t, a, "new")
	a.workspaceSelect(1)
	clickAt(a, old)
	if a.orch.form != nil {
		t.Fatal("click followed changed selection")
	}
	drawSized(a, 144, 36)
	a.recipientMenu()
	entries := a.menu.entries
	a.menu = nil
	a.workspaceSelect(2)
	for _, entry := range entries {
		a.menuChoose(entry)
	}
	if a.orch.form != nil || len(a.jobs) > 0 || a.orch.section != sectionAgents {
		t.Fatal("menu followed changed selection")
	}
	a.orch.followNow = false
	a.recipientRule("quiet")
	if a.orch.form != nil {
		t.Fatal("draft from time preview")
	}
}

func linkedScene(t *testing.T, look Look) *boardApp {
	a := crudCase(t, "crud-member", look)
	s := a.snapshot()
	for i, name := range []string{"research", "design"} {
		room := orchRosterID(i + 3)
		squad := OpsSquad{RoomID: room, Name: name, Observation: ObservationComplete}
		if i == 0 {
			squad.Members = []string{sceneMember}
		}
		s.Roster.Squads = append(s.Roster.Squads, squad)
		s.Rows[squadTarget(room)] = Obj("name", name, "revision", Num(1))
		a.workspace.Expanded[room] = true
	}
	a.workspace.Expanded[sceneRoom] = true
	a.workspace.Selected = ptr(memberTarget(ptr(sceneRoom), sceneMember))
	a.rosterGen++
	return a
}

func TestLinkedAgentReviewAndStableLift(t *testing.T) {
	for _, size := range [][2]uint16{{80, 24}, {144, 38}, {188, 53}} {
		a := linkedScene(t, boardLooks()[0].look)
		paint := func() string { return screenOf(a, size[0], size[1]) }
		row := func() tui.Rect {
			for _, h := range a.hits {
				if h.kind == hitRow && h.target == *a.workspace.Selected {
					return h.area
				}
			}
			t.Fatal("no selected row")
			return tui.Rect{}
		}
		paint()
		before := row()
		if !strings.Contains(strings.Join(strings.Fields(paint()), " "), "Working 1") {
			t.Fatalf("duplicate working identity %v", size)
		}
		a.key(tui.KeyEvent{Code: tui.CharKey('m'), Kind: tui.KeyPress})
		lifted := strings.Split(paint(), "\n")
		if a.moving == nil || !strings.Contains(lifted[before.Y], "⇅") {
			t.Fatalf("m changed placement %v expected Y=%d\n%s", size, before.Y, strings.Join(lifted, "\n"))
		}
		pressKey(a, tui.KeyEsc, 0)
		paint()
		if row() != before {
			t.Fatal("cancel shifted the selected member")
		}
		a.key(tui.KeyEvent{Code: tui.CharKey('x'), Kind: tui.KeyPress})
		text := paint()
		if a.form == nil || !a.form.offerDelete || !slices.Contains(a.form.linked, "research") || !strings.Contains(text, "research") {
			t.Fatalf("x review\n%s", text)
		}
		pressKey(a, tui.KeyEsc, 0)
		paint()
		if len(a.jobs) > 0 {
			t.Fatal("cancel must not submit")
		}
	}
}

func TestLinkedAgentMoveOrJoin(t *testing.T) {
	for _, which := range []string{"join", "move", "stale", "existing", "pool", "cancel"} {
		t.Run(which, func(t *testing.T) {
			a := linkedScene(t, boardLooks()[0].look)
			drawSized(a, 144, 36)
			a.beginMembershipMove()
			if a.moving == nil {
				t.Fatal("lift")
			}
			target := orchRosterID(4)
			a.moving.target = &target
			if which == "existing" {
				a.moving.target = ptr(orchRosterID(3))
			}
			if which == "pool" {
				a.moving.target = nil
			}
			a.applyMove()
			screen := screenOf(a, 144, 36)
			if a.confirm == nil || len(a.jobs) > 0 || !strings.Contains(screen, "research") {
				t.Fatalf("review missing\n%s", screen)
			}
			if which == "existing" {
				if a.confirm.chooseAlternative != nil || !strings.Contains(screen, "Leave product") {
					t.Fatal("expected source-only leave for an existing destination")
				}
				pressKey(a, tui.KeyEnter, 0)
				if len(a.jobs) != 1 || a.moving.stays == nil || *a.moving.stays != "research" {
					t.Fatal("the existing research link must survive")
				}
				return
			}
			if which == "pool" {
				if a.confirm.chooseAlternative != nil || !strings.Contains(screen, "Leave squad") {
					t.Fatal("expected source-only leave")
				}
				pressKey(a, tui.KeyEnter, 0)
				if len(a.jobs) != 0 {
					t.Fatal("default should cancel leave")
				}
				return
			}
			if which == "stale" {
				a.snapshot().Rows[squadTarget(target)].Set("revision", Num(2))
			}
			if which == "cancel" {
				pressKey(a, tui.KeyEsc, 0)
			} else if which == "move" {
				clickAt(a, *a.confirm.hits.Buttons[1])
			} else {
				pressKey(a, tui.KeyEnter, 0)
			}
			if which == "cancel" || which == "stale" {
				if len(a.jobs) > 0 {
					t.Fatal("unexpected write")
				}
				return
			}
			if a.moving == nil || !a.moving.applying || len(a.jobs) != 1 || a.moving.alsoJoin != (which == "join") {
				t.Fatalf("wrong move %+v jobs %d", a.moving, len(a.jobs))
			}
		})
	}
}

func TestChecklistRestoresBoardAfterDismiss(t *testing.T) {
	for _, size := range [][2]uint16{{80, 24}, {188, 53}} {
		a := linkedScene(t, boardLooks()[0].look)
		a.workspace.Selected = ptr(squadTarget(sceneRoom))
		// Compare a still frame. Otherwise the squad's working dot changes
		// its bold modifier every 600 ms between the reference and dismiss.
		a.snapshot().Preferences.MotionOff = true
		session := &BoardSession{app: a}
		paint := func() *tui.Buffer { return session.Draw(size[0], size[1]) }
		paint()
		want := slices.Clone(paint().Content)
		for _, throughMouse := range []bool{false, true} {
			a.openChecklist()
			over := paint()
			if !a.roomChecklistShown() || slices.Equal(want, over.Content) {
				t.Fatal("no overlay")
			}
			session.DrawHover(110, 30)
			over = paint()
			screen := slices.Clone(over.Content)
			if throughMouse {
				clickAt(a, tui.NewRect(0, 0, 1, 1))
			} else {
				pressKey(a, tui.KeyEsc, 0)
			}
			after := paint()
			if a.roomChecklistShown() {
				t.Fatal("still open")
			}
			for _, u := range tui.Diff(over, after) {
				screen[int(u.Y)*int(size[0])+int(u.X)] = u.Cell
			}
			for i, c := range want {
				if screen[i] != c && !c.Skip {
					t.Fatalf("after dismiss %v %v at %d,%d: got %+v want %+v", size, throughMouse, i%int(size[0]), i/int(size[0]), screen[i], c)
				}
			}
		}
	}
}

func TestLinkedAgentDirectPlacement(t *testing.T) {
	for _, via := range []string{"menu", "click", "existing", "move", "cancel"} {
		t.Run(via, func(t *testing.T) {
			a := linkedScene(t, boardLooks()[0].look)
			paint := func() string { return screenOf(a, 144, 38) }
			paint()
			a.key(plainKey(tui.CharKey('m')))
			paint()
			a.key(plainKey(tui.CharKey('x')))
			if a.form != nil || a.moving == nil {
				t.Fatal("lift leaked x to delete")
			}
			room := orchRosterID(4)
			if via == "existing" {
				room = orchRosterID(3)
			}
			switch via {
			case "menu", "cancel":
				pressKey(a, tui.KeyTab, 0)
				frame := paint()
				if a.menu == nil || !strings.Contains(frame, "already linked") {
					t.Fatalf("missing squad menu: %s", frame)
				}
				if via == "cancel" {
					pressKey(a, tui.KeyEsc, 0)
					if a.moving == nil || a.menu != nil {
						t.Fatal("Esc must return to placement")
					}
					pressKey(a, tui.KeyEsc, 0)
					if a.moving != nil || len(a.jobs) > 0 {
						t.Fatal("aborted lift applied")
					}
					return
				}
				pressKey(a, tui.KeyEnter, 0)
			default:
				for _, hit := range a.hits {
					if hit.kind == hitRow && hit.target == squadTarget(room) {
						clickAt(a, hit.area)
						break
					}
				}
			}
			paint()
			if a.confirm == nil || len(a.jobs) > 0 || a.moving.target == nil || *a.moving.target != room {
				t.Fatal("expected target review before dispatch")
			}
			if via == "move" {
				pressKey(a, tui.KeyRight, 0)
			}
			pressKey(a, tui.KeyEnter, 0)
			if len(a.TakeJobs()) != 1 || !a.moving.applying {
				t.Fatal("expected one membership request")
			}
			a.finishedMembershipMove(Outcome{Document: Obj(), Complete: true}, nil)
			if via != "existing" {
				if a.moving == nil || !a.moving.awaitingRoster {
					t.Fatal("lost pending landing")
				}
				a.saveLanding()
				if a.moving == nil || len(a.jobs) != 0 {
					t.Fatal("old roster accepted")
				}
				a.rosterSquad(room).Members = []string{sceneMember}
				if via == "move" {
					a.rosterSquad(sceneRoom).Members = nil
				}
				a.rosterGen++
				a.saveLanding()
				if a.moving != nil || !a.savingPlacement || len(a.jobs) != 1 {
					t.Fatal("wrong set of expected memberships")
				}
			}
			if a.workspace.Selected == nil || *a.workspace.Selected != memberTarget(&room, sceneMember) {
				t.Fatal("lost selected link")
			}
		})
	}
}

func TestDispatchPageRingAndShortcuts(t *testing.T) {
	for _, width := range []uint16{60, 80, 112, 160, 210} {
		a := dispatchScene(t, boardLooks()[0].look)
		a.orch.snapshot().jobs.unavailable = false
		paint := func() { screenOf(a, width, 36) }
		paint()
		y := dispatchHit(t, a, "People").Y
		verify := func(key int) {
			t.Helper()
			paint()
			pages := a.activityFocusable()
			if len(pages) != 6 || !pages[key-1].current(&a.orch) || dispatchHit(t, a, pages[key-1].title).Y != y {
				t.Fatalf("%d expected page %d, got %v/%v  pages=%v", width, key, a.orch.section, a.orch.deck, pages)
			}
		}
		for _, num := range []int{2, 3, 4, 5, 6, 1} {
			pressKey(a, tui.KeyTab, 0)
			verify(num)
		}
		for _, num := range []int{6, 5, 4, 3, 2, 1} {
			pressKey(a, tui.KeyBackTab, 0)
			verify(num)
		}
		for _, num := range []int{2, 3, 4, 5, 6, 1} {
			a.key(plainKey(tui.CharKey(']')))
			verify(num)
		}
		for _, num := range []int{6, 5, 4, 3, 2, 1} {
			a.key(plainKey(tui.CharKey('[')))
			verify(num)
		}
		for _, num := range []int{5, 3, 1, 6, 2, 4} {
			key := tui.CharKey(rune("PMRJOS"[num-1]))
			a.key(plainKey(key))
			verify(num)
			a.key(tui.NewKeyEvent(key, tui.KeyModShift))
			verify(num)
		}
		pressKey(a, tui.KeyTab, tui.KeyModShift)
		verify(3)
		a.orch.snapshot().jobs.unavailable = true
		pressKey(a, tui.KeyTab, 0)
		if !a.orch.onPage(deckOwner) {
			t.Fatal("Tab should skip hidden Jobs")
		}
		a.key(plainKey(tui.CharKey('[')))
		if !a.orch.onPage(deckRules) {
			t.Fatal("[ should skip unavailable Jobs")
		}
		a.key(plainKey(tui.CharKey('J')))
		if !a.orch.onPage(deckRules) {
			t.Fatal("J opened unavailable Jobs")
		}
		a.key(plainKey(tui.CharKey(']')))
		if !a.orch.onPage(deckOwner) {
			t.Fatal("] should skip unavailable Jobs")
		}
	}
}
func TestDispatchRulePickers(t *testing.T) {
	a := dispatchScene(t, boardLooks()[0].look)
	screenOf(a, 160, 36)
	a.recipientRule("quiet")
	f := a.orch.form
	screenOf(a, 160, 36)
	clickAt(a, f.picks[0])
	screenOf(a, 160, 36)
	if a.menu == nil || a.inputCaret != nil {
		t.Fatal("target menu")
	}
	if a.menu.selected < 1 {
		t.Fatal("target picker must start on the current recipient")
	}
	pressKey(a, tui.KeyHome, 0)
	pressKey(a, tui.KeyDown, 0)
	pressKey(a, tui.KeyEnter, 0)
	if a.menu == nil || a.menu.selected != 1 || !strings.Contains(f.values[1].String(), ", ") {
		t.Fatalf("toggle: %s", f.values[1].String())
	}
	pressKey(a, tui.KeyEsc, 0)
	a.key(tui.NewKeyEvent(tui.CharKey('t'), tui.KeyModControl))
	if a.menu == nil {
		t.Fatal("hours menu")
	}
	pressKey(a, tui.KeyEnter, 0)
	if a.menu != nil || !strings.Contains(f.values[2].String(), " 1,2,3,4,5 ") || len(a.jobs) > 0 {
		t.Fatal("schedule picker")
	}
	if _, issue := f.mutation(false, a.orch.snapshot().document.members); issue != "" {
		t.Fatal(issue)
	}
}

func TestDispatchHeatDirectionsAndExpiry(t *testing.T) {
	for _, w := range []uint16{60, 80, 110, 170, 210} {
		a := dispatchScene(t, boardLooks()[0].look)
		paint := func() string { return screenOf(a, w, 36) }
		paint()
		a.key(plainKey(tui.CharKey('v')))
		check := func(index int, reverse bool) {
			t.Helper()
			from, to := a.matrixSelected()
			group, pairs, i := a.hotPairs()
			if !a.orch.matrix.heat || len(pairs) < 2 || i != index || from == nil {
				t.Fatalf("heat %d: %d / %d", w, i, len(pairs))
			}
			left, right := pairs[i].left, pairs[i].right
			if reverse {
				left, right = right, left
			}
			if from != group[left] || to != group[right] {
				t.Fatalf("direction %d: %s to %s", w, from.name, to.name)
			}
		}
		check(0, false)
		if text := paint(); !strings.Contains(text, "HELD") || !strings.Contains(text, "both ways") {
			t.Fatalf("missing hold %d:\n%s", w, text)
		}
		pressKey(a, tui.KeyDown, 0)
		check(1, false)
		pressKey(a, tui.KeyLeft, 0)
		check(1, true)
		paint()
		x, y := a.matrixSelected()
		pressKey(a, tui.KeyEnter, 0)
		if u, v := a.matrixSelected(); a.orch.matrix.heat || u != x || v != y || a.confirm != nil || a.orch.form != nil {
			t.Fatal("inspection changed route")
		}
		paint()
		a.key(plainKey(tui.CharKey('v')))
		check(1, true)
		paint()
		clickAt(a, dispatchHit(t, a, x.identityID+"/"+y.identityID))
		if u, v := a.matrixSelected(); a.orch.matrix.heat || u != x || v != y {
			t.Fatal("click changed direction")
		}
		a.togglePairs()
		a.orch.snapshot().sending.talks = nil
		if p, _ := a.matrixSelected(); p != nil {
			t.Fatal("stale route after refresh")
		}
		paint()
		for _, name := range []string{"ReleaseHeld", "AllowOnce", "OrchestrationEdit"} {
			a.orchBound(name, false)
		}
		if a.confirm != nil || a.orch.form != nil || len(a.jobs) > 0 {
			t.Fatal("empty view offered changes")
		}
	}
}
func TestDispatchSavingsPeriod(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	a.tab = TabActivity
	a.snapshot().Preferences.LiveWindow, _ = parseLiveWindow("1h")
	a.syncChartRange()
	a.labels = labelsFromDocument("digest", digestRowsDocument(t, a, true), false)
	a.dispatchCommand("Savings")
	text := screenOf(a, 170, 44)
	ids := a.activityData.projection.ids
	totals := a.activitySavings(ids)
	if len(ids) == 0 || totals.tokens == nil || totals.included != totals.total || a.digestWindow != DigestDay || !strings.Contains(text, "1d") {
		t.Fatalf("missing independent savings period: %d/%d\n%s", totals.included, totals.total, text)
	}
	if duplicate := a.activitySavings(append(slices.Clone(ids), ids[0])); duplicate.total != totals.total || *duplicate.tokens != *totals.tokens {
		t.Fatal("linked identity counted twice")
	}
	a.digestWindow = DigestWeek
	if a.activitySavings(ids).tokens != nil {
		t.Fatal("daily estimate displayed as a weekly amount")
	}
}

func TestDispatchRouteActions(t *testing.T) {
	for _, test := range []struct {
		prefix string
		index  int
		mode   string
	}{{"New receiving", 5, "batch"}, {"New sending", 7, "leads"}} {
		a := dispatchScene(t, boardLooks()[0].look)
		a.togglePairs()
		screenOf(a, 80, 24)
		pressKey(a, tui.KeyEnter, 0)
		screenOf(a, 80, 24)
		pressKey(a, tui.KeyEnter, 0)
		x, y := a.matrixSelected()
		if a.menu == nil || !strings.Contains(a.menu.title, x.name+" → "+y.name) {
			t.Fatal("Enter must show the ordered route")
		}
		at := slices.IndexFunc(a.menu.entries, func(e boardMenuEntry) bool { return strings.HasPrefix(e.label, test.prefix) })
		if at < 0 {
			t.Fatalf("missing %q", test.prefix)
		}
		for range at {
			pressKey(a, tui.KeyDown, 0)
		}
		pressKey(a, tui.KeyEnter, 0)
		f := a.orch.form
		if f == nil || f.state.Focus.Index != test.index || len(a.jobs) != 0 {
			t.Fatal("bad field or submitted prematurely")
		}
		f.values[test.index] = tui.NewEditor(test.mode)
		m, e := f.mutation(false, a.orch.snapshot().document.members)
		if e != "" {
			t.Fatal(e)
		}
		target := x
		if test.index == 5 {
			target = y
		}
		recipients, _ := Arr(Path(m, "candidate", "targets"))
		if len(recipients) != 1 || Path(recipients[0], "id") != target.identityID {
			t.Fatal("direction or scope changed")
		}
	}
	a := dispatchScene(t, boardLooks()[0].look)
	a.dispatchCommand("Routes")
	screenOf(a, 170, 44)
	clickAt(a, dispatchHit(t, a, "route-options"))
	if a.menu == nil {
		t.Fatal("missing menu")
	}
	choice := a.menu.entries[len(a.menu.entries)-1]
	a.menu = nil
	a.matrixSelect(3, 2, matrixHeaderNone)
	a.menuChoose(choice)
	if a.orch.form != nil || len(a.jobs) != 0 {
		t.Fatal("stale menu followed new target")
	}
}
func TestDispatchTrafficScopeAndClock(t *testing.T) {
	for _, size := range [][2]uint16{{60, 22}, {80, 24}, {110, 36}, {188, 53}} {
		a := dispatchScene(t, boardLooks()[0].look)
		snap := a.orch.snapshot()
		_, pairs, _ := a.hotPairs()
		if len(pairs) < 2 {
			t.Fatal("need live traffic")
		}
		selected := pairs[0].talk.ids
		a.snapshot().Roster.Squads[0].Members = []string{selected.from, selected.to}
		a.workspace.Visibility.Scope = []string{orchJobRoom}
		a.workspace.Selected = ptr(OpsTarget{Kind: TargetDigestAll})
		a.rosterGen++
		group, visible, _ := a.hotPairs()
		if len(group) != 2 || len(visible) != 1 {
			t.Fatal("cross-scope pairs")
		}
		w, h := size[0], size[1]
		screenOf(a, w, h)
		clickAt(a, dispatchHit(t, a, "pairs"))
		if !a.orch.matrix.heat {
			t.Fatal("heat tile")
		}
		pressKey(a, tui.KeyRight, tui.KeyModAlt)
		if a.orch.followNow || a.orch.matrix.heat || a.orch.query.atMS != snap.document.atMS+orchHour {
			t.Fatal("time preview includes live data")
		}
		a.key(plainKey(tui.CharKey('0')))
		if !a.orch.followNow {
			t.Fatal("return to now")
		}
	}
}

func TestDispatchSettlementReport(t *testing.T) {
	a := dispatchScene(t, boardLooks()[0].look)
	id := orchRosterID(6)
	other := orchRosterID(2)
	row := func(id string, n any, idle int) any {
		return Obj("id", id, "messages", Num(7), "actual", Obj("deliveries", Num(3), "delayMs", Obj("median", Num(15000), "p90", Num(22000), "max", Num(25000)), "byRule", Obj("flush_count", Num(2), "unrecorded", Num(1))),
			"coverage", Obj("complete", true), "excluded", Obj("clock", Num(0), "incomplete", Num(0)),
			"measuredSaved", n, "measuredSavedBasis", Obj("deliveries", Num(3), "idleArrivals", Num(idle)))
	}
	doc := Obj("version", Num(1), "since", "24h", "fromMs", Num(0), "throughMs", Num(1000), "members", []any{row(id, Num(-1), 2), row(other, Num(3), 6)})
	report := settledReportFromDocument(DigestDay, doc)
	if report == nil || settledReportFromDocument(DigestWeek, doc) != nil {
		t.Fatal("window")
	}
	got, ok := report.counts([]string{id, id, other})
	if !ok || got.messages != 14 || got.batches != 6 || got.idle != 8 || got.measured != 6 || got.medianMS != nil || !got.complete {
		t.Fatalf("settled counts %+v", got)
	}
	reasons, n := report.deliveryReasons([]string{id, id, other})
	if n != 6 || len(reasons) != 2 || reasons[0].n != 4 || reasons[0].name != "Batch full" || got.p90MS != nil {
		t.Fatal(reasons, n)
	}
	if label, _ := got.wakeLabel(); label != "2 fewer wakes" {
		t.Fatal(label)
	}
	c, ok := report.counts([]string{id})
	if label, _ := c.wakeLabel(); !ok || label != "1 extra wake" || c.medianMS == nil || *c.medianMS != 15000 {
		t.Fatal(label)
	}
	doc.Set("members", []any{row(id, nil, 0), row(other, Num(2), 2)})
	incomplete, _ := settledReportFromDocument(DigestDay, doc).counts([]string{id, other})
	if incomplete.measured != 0 {
		t.Fatal("guessed wakes from unknown or inconsistent observations")
	}
	doc.Set("members", []any{row(id, Num(0), 3), row(id, Num(0), 3)})
	if settledReportFromDocument(DigestDay, doc) != nil {
		t.Fatal("duplicate")
	}
	a.labels.replaceSettled(DigestDay, report)
	a.dispatchCommand("Savings")
	text := screenOf(a, 188, 53)
	if !strings.Contains(text, "1 extra wake") || !strings.Contains(text, "15.0s") {
		t.Fatalf("missing cost of delay: %s", text)
	}
	clickAt(a, dispatchHit(t, a, "estimate-basis"))
	if a.orch.jobText == nil || !strings.Contains(a.orch.jobText.text, "2 idle arrivals minus 3 deliveries") {
		t.Fatal("basis")
	}
	a.labels.replaceSettled(DigestDay, nil)
	if _, ok := a.labels.settledReport(DigestDay).counts([]string{id}); ok {
		t.Fatal("stale report in live totals")
	}
}

func TestDispatchSettlementReader(t *testing.T) {
	a := dispatchScene(t, boardLooks()[0].look)
	now := time.Now()
	a.snapshot().labelSources = nil
	if _, ok := a.settlementJob(now); ok {
		t.Fatal("read disabled extension")
	}
	a.snapshot().labelSources = []string{"digest"}
	a.digestWindow = DigestWeek
	job, ok := a.settlementJob(now)
	if !ok {
		t.Fatal("no report read")
	}
	if _, ok := a.settlementJob(now); ok {
		t.Fatal("overlapping report reads")
	}
	core := fakeTMT(t, `[ "$*" = 'digest decisions --report --since 7d --json' ] || exit 1
echo '{"version":1,"since":"7d","fromMs":0,"throughMs":1,"members":[]}'`)
	job.work(core)(a)
	if a.labels.settledReport(DigestWeek) == nil || a.labels.settledReport(DigestDay) != nil {
		t.Fatal("wrong report period")
	}
	if _, ok := a.settlementJob(now); ok {
		t.Fatal("no read cache")
	}
	job, ok = a.settlementJob(now.Add(time.Minute * 2))
	if !ok {
		t.Fatal("did not resume")
	}
	a.snapshot().ConfigPath += "/different"
	a.labels = suppliedLabels{}
	job.work(core)(a)
	if a.labels.settledReport(DigestWeek) != nil {
		t.Fatal("old workspace report")
	}
}

func TestDispatchComparePeriods(t *testing.T) {
	for _, width := range []uint16{60, 80, 100, 120, 160, 188} {
		a := dispatchScene(t, boardLooks()[0].look)
		a.digestWindow = DigestDay
		draw := func() string { return screenOf(a, width, 24) }
		draw()
		a.key(plainKey(tui.CharKey('S')))
		if screen := draw(); !a.showImpact() || !strings.Contains(screen, "WAKES") {
			t.Fatalf("expected savings at %d: %s", width, screen)
		}
		pressKey(a, tui.KeyRight, 0)
		if a.reportWindow() != DigestWeek || a.digestWindow != DigestDay {
			t.Fatal("period leaked")
		}
		draw()
		clickAt(a, dispatchHit(t, a, "30d"))
		if a.reportWindow() != DigestMonth {
			t.Fatal("period click")
		}
		draw()
		pressKey(a, tui.KeyDown, 0)
		draw()
		member := a.selectedMember()
		if member == nil {
			t.Fatal("lost selection")
		}
		a.key(plainKey(tui.CharKey(' ')))
		if screen := draw(); a.showImpact() || !a.orch.showUsage || a.reportWindow() != DigestDay {
			t.Fatalf("usage: %s", screen)
		}
		pressKey(a, tui.KeyEsc, 0)
		draw()
		if !a.showImpact() || a.reportWindow() != DigestMonth || a.selectedMember() == nil || *a.selectedMember() != *member {
			t.Fatal("return to savings")
		}
		pressKey(a, tui.KeyLeft, 0)
		a.key(plainKey(tui.CharKey('P')))
		draw()
		if a.orch.section != sectionAgents || a.reportWindow() != DigestDay {
			t.Fatal("time range escaped savings")
		}
	}
}

func TestDispatchWhatIf(t *testing.T) {
	id := orchRosterID(6)
	row := Obj("id", id, "messages", Num(9), "actual", Obj("deliveries", Num(6), "delayMs", Obj("median", Num(1000))), "recomputed", Obj("deliveries", Num(4), "delayMs", Obj("median", Num(30000))))
	doc := Obj("version", Num(1), "since", "24h", "fromMs", Num(0), "throughMs", Num(1000), "members", []any{row}, "recompute", Obj("method", "arrival-batching-v1", "estimate", true, "intervalMs", Num(900000), "flushCount", Num(12)))
	if parseTrial(trialKey{DigestDay, 30}, doc) != nil || parseTrial(trialKey{DigestWeek, 15}, doc) != nil {
		t.Fatal("accepted mismatched trial")
	}
	core := fakeTMT(t, "[ \"$*\" = 'digest decisions --report --since 24h --recompute 15m --json' ] || exit 1\necho '"+Encode(doc)+"'")
	for _, width := range []uint16{60, 80, 160, 188} {
		a := dispatchScene(t, boardLooks()[0].look)
		a.snapshot().labelSources = []string{"digest"}
		a.dispatchCommand("Savings")
		draw := func() string { return screenOf(a, width, 27) }
		draw()
		a.key(plainKey(tui.CharKey('t')))
		now := time.Now()
		job, ok := a.settlementJob(now)
		if !ok {
			t.Fatal("no comparison")
		}
		job.work(core)(a)
		if s := draw(); !strings.Contains(s, "2 fewer") || !strings.Contains(s, "30.0s") {
			t.Fatal(s)
		}
		if _, ok := a.settlementJob(now); ok {
			t.Fatal("duplicate read")
		}
		pressKey(a, tui.KeyRight, 0)
		if s := draw(); strings.Contains(s, "2 fewer") || a.orch.trialMinutes != 30 {
			t.Fatal("wrong interval")
		}
		pressKey(a, tui.KeyEnter, 0)
		if a.orch.form != nil {
			t.Fatal("stale trial drafted")
		}
		draw()
		clickAt(a, dispatchHit(t, a, "15m"))
		draw()
		pressKey(a, tui.KeyEnter, 0)
		f := a.orch.form
		if f == nil || f.values[6].String() != "15" || len(a.jobs) > 0 {
			t.Fatal("missing draft or submitted immediately")
		}
		m, issue := f.mutation(false, a.orch.snapshot().document.members)
		targets, _ := Arr(Path(m, "candidate", "targets"))
		if issue != "" || len(targets) != 1 || Path(targets[0], "id") != id {
			t.Fatal("mistargeted comparison")
		}
	}
}

func TestDispatchFindRoute(t *testing.T) {
	for _, w := range []uint16{60, 80, 110, 166} {
		a := dispatchScene(t, boardLooks()[0].look)
		draw := func() string { return screenOf(a, w, 24) }
		a.dispatchCommand("Routes")
		draw()
		a.key(plainKey(tui.CharKey(' ')))
		if a.menu == nil || a.menu.find == nil {
			t.Fatalf("no finder: %s", draw())
		}
		a.paste("core-1")
		draw()
		pressKey(a, tui.KeyEnter, 0)
		if a.menu == nil || !strings.Contains(a.menu.title, "core-1") {
			t.Fatal("lost sender")
		}
		a.paste("NO_MATCH")
		pressKey(a, tui.KeyEnter, 0)
		if a.menu == nil {
			t.Fatal("empty match committed")
		}
		pressKey(a, tui.KeyEsc, 0)
		if a.menu == nil || a.menu.find.editor.String() != "core-1" {
			t.Fatal("back lost previous filter")
		}
		pressKey(a, tui.KeyEnter, 0)
		for _, r := range "night-1" {
			a.key(plainKey(tui.CharKey(r)))
		}
		draw()
		pressKey(a, tui.KeyEnter, 0)
		from, to := a.matrixSelected()
		if a.menu != nil || from == nil || to == nil || from.name != "core-1" || to.name != "night-1" || len(a.jobs) != 0 || a.workspace.Query != "" {
			t.Fatalf("wrong route: %s", draw())
		}
		draw()
		clickAt(a, dispatchHit(t, a, "find-route"))
		a.paste("colab")
		pressKey(a, tui.KeyEnter, 0)
		a.paste("remote-3")
		draw()
		snap := a.orch.snapshot()
		renamed := false
		for i, m := range snap.document.members {
			if m.name == "remote-3" {
				snap.document.members[i].name = "replacement"
				renamed = true
			}
		}
		pressKey(a, tui.KeyEnter, 0)
		f, d := a.matrixSelected()
		if !renamed || f != from || d != to {
			t.Fatal("stale choice redirected a lookup")
		}
	}
}

func TestDispatchFilterTargetsRetainsUnknownAndSelected(t *testing.T) {
	a := dispatchScene(t, boardLooks()[0].look)
	a.recipientRule("quiet")
	f := a.orch.form
	a.planPicker(1, 0)
	if a.menu == nil || a.menu.find == nil || a.menu.selected == 0 {
		t.Fatal("defaulted to everyone")
	}
	a.paste("core-1")
	draw := func() string { return screenOf(a, 80, 26) }
	if s := draw(); !strings.Contains(s, "Find") || !strings.Contains(s, "core-1") || !strings.Contains(s, "1/13") {
		t.Fatal(s)
	}
	pressKey(a, tui.KeyEnter, 0)
	if a.menu == nil || a.menu.find.editor.String() != "core-1" || !strings.Contains(draw(), "[x]") {
		t.Fatal("filter did not persist")
	}
	pressKey(a, tui.KeyEsc, 0)
	m, err := f.mutation(false, a.orch.snapshot().document.members)
	targets, _ := Arr(Path(m, "candidate", "targets"))
	if err != "" || len(targets) != 2 || Path(targets[0], "id") != orchRosterID(6) || Path(targets[1], "id") != orchRosterID(2) || len(a.jobs) != 0 {
		t.Fatal("target selection", err, Encode(m))
	}
}

func TestDispatchRestrictedRows(t *testing.T) {
	for _, width := range []uint16{60, 80, 160, 210} {
		a := dispatchScene(t, boardLooks()[0].look)
		draw := func() string { return screenOf(a, width, 36) }
		draw()
		clickAt(a, dispatchHit(t, a, "restrictions"))
		if a.menu == nil || len(a.menu.entries) != 20 {
			t.Fatal("expected 19 blocked directions and one requiring approval")
		}
		a.paste("core-ops-2 core-1")
		if contents := draw(); len(a.menu.entries) != 1 || !strings.Contains(contents, "? ask") {
			t.Fatalf("missing approval route: %s", contents)
		}
		pressKey(a, tui.KeyEnter, 0)
		src, dst := a.matrixSelected()
		if src == nil || src.name != "core-ops-2" || dst.name != "core-1" || a.orch.section != sectionMatrix || a.menu != nil {
			t.Fatal("inspection must follow the arrow")
		}
		draw()
		a.key(plainKey(tui.CharKey('X')))
		if a.menu == nil || a.menu.selected != 19 {
			t.Fatal("should retain current directed route")
		}
		pressKey(a, tui.KeyHome, 0)
		x := a.menu.entries[0]
		before := a.dispatchSelection()
		pair := strings.Split(x.id, "/")
		delete(a.orch.snapshot().sending.routes, orchPair{from: pair[0], to: pair[1]})
		pressKey(a, tui.KeyEnter, 0)
		if a.dispatchSelection() != before || a.menu != nil || a.confirm != nil || a.orch.form != nil || len(a.jobs) > 0 {
			t.Fatal("stale restriction followed or wrote a different route")
		}
	}
}

func TestDispatchPagePrimaryAndSecondary(t *testing.T) {
	for _, look := range boardLooks() {
		a := dispatchScene(t, look.look)
		for _, w := range []uint16{60, 80, 100, 110, 160, 210} {
			for _, page := range []string{"Rules", "Jobs", "Owner"} {
				a.dispatchCommand(page)
				got := screenOf(a, w, 36)
				l := a.activityLayout(a.workspaceBody(a.screen))
				if a.orch.section != sectionDeck || a.orch.deck.title() != page || !l.agents.IsEmpty() || l.deck.IsEmpty() || l.context.IsEmpty() || strings.Contains(got, "Recipients  ") {
					t.Fatalf("wrong primary %s width %d:\n%s", page, w, got)
				}
				if w >= activityTwoColumns && (l.deck.X >= l.context.X || l.deck.Y != l.context.Y) || w < activityTwoColumns && l.deck.Bottom() > l.context.Y {
					t.Fatalf("list does not lead %s on %d: %+v", page, w, l)
				}
			}
		}
		a.dispatchCommand("Rules")
		got := screenOf(a, 160, 42)
		if !strings.Contains(got, "SET BY THIS RULE") {
			t.Fatal(got)
		}
		var person *orchHit
		for _, hit := range a.orch.hits {
			if hit.control.kind == controlRecipient {
				person = &hit
				break
			}
		}
		if person == nil {
			t.Fatal("no recipient link")
		}
		clickAt(a, person.area)
		if a.orch.section != sectionAgents || a.selectedMember() == nil || a.selectedMember().Identity != person.control.command {
			t.Fatal("rule drill-down did not open the selected person")
		}
		a.dispatchCommand("Jobs")
		screenOf(a, 160, 42)
		var event *orchHit
		for _, hit := range a.orch.hits {
			if hit.control.kind == controlJob && hit.control.index == 2 && a.activityLayout(a.workspaceBody(a.screen)).related.Contains(tui.Position{X: hit.area.X, Y: hit.area.Y}) {
				event = &hit
				break
			}
		}
		if event == nil {
			t.Fatal("missing event")
		}
		clickAt(a, event.area)
		if job := a.orch.selectedJob(); job == nil || job.jobID != a.orch.snapshot().jobs.listed.rows[2].jobID || len(a.jobs) > 0 {
			t.Fatal("agenda did not select job without running it")
		}
	}
}

func TestDispatchSuggestionButtons(t *testing.T) {
	for _, w := range []uint16{80, 160} {
		for _, kind := range []orchControlKind{controlOwnerApply, controlOwnerDismiss} {
			a := orchOwnerCase(t, "owner-card", boardLooks()[0].look)
			got := screenOf(a, w, 42)
			var button tui.Rect
			for _, hit := range a.orch.hits {
				if hit.control.kind == kind {
					button = hit.area
					break
				}
			}
			if button.IsEmpty() {
				t.Fatal(got)
			}
			clickAt(a, button)
			if kind == controlOwnerDismiss {
				if a.confirm == nil || a.confirm.action != "Dismiss" || len(a.jobs) > 0 {
					t.Fatal("no review before dismissal")
				}
				pressKey(a, tui.KeyEnter, 0)
				if a.confirm != nil || len(a.jobs) > 0 {
					t.Fatal("default must cancel dismissal")
				}
			} else if a.orch.ownerPending == nil || len(a.jobs) != 1 {
				t.Fatalf("button did not open preview: %s", got)
			}
		}
	}
}

func TestRuleFieldWindow(t *testing.T) {
	a := dispatchScene(t, boardLooks()[0].look)
	a.recipientRule("batch")
	f := a.orch.form
	f.state.Focus.Index = 0
	if got := screenOf(a, 36, 15); !strings.Contains(got, "Fields 1–7 of 10") {
		t.Fatal(got)
	}
	r := f.hits.Content
	a.mouse(tui.MouseEvent{Kind: tui.MouseScrollDown, Column: r.X, Row: r.Y})
	if got := screenOf(a, 36, 15); !strings.Contains(got, "Talk limit") || f.state.Focus.Index != f.scroll.Offset() {
		t.Fatal(got)
	}
	clickAt(a, f.valuesAt[9])
	pressKey(a, tui.KeyTab, 0)
	if got := screenOf(a, 36, 15); f.state.Focus.Kind != tui.FocusButtons || !strings.Contains(got, "Talk limit") {
		t.Fatal(got)
	}
	pressKey(a, tui.KeyUp, 0)
	if got := screenOf(a, 60, 18); !strings.Contains(got, "Name") || !strings.Contains(got, "Talk limit") || strings.Contains(got, "Fields ") {
		t.Fatal(got)
	}
	if got := screenOf(a, 18, 8); !strings.Contains(got, "Resize") {
		t.Fatal(got)
	}
	a.paste("9")
	pressKey(a, tui.KeyEnter, 0)
	pressKey(a, tui.KeyEsc, 0)
	if f.shown || f.values[9].String() != "inherit" || len(a.jobs) > 0 {
		t.Fatal("tiny board edited or submitted an invisible field")
	}
}

func TestRuleCompactHours(t *testing.T) {
	a := dispatchScene(t, boardLooks()[0].look)
	a.recipientRule("quiet")
	f := a.orch.form
	original := f.values[2].String()
	drawSized(a, 36, 15)
	a.key(tui.NewKeyEvent(tui.CharKey('t'), tui.KeyModControl))
	drawSized(a, 36, 15)
	a.paste("hidden")
	a.key(plainKey(tui.CharKey('e')))
	if f.hours == nil || f.values[2].String() != original {
		t.Fatal("Hours menu let paste reach the schedule")
	}
	if got := screenOf(a, 36, 15); !strings.Contains(got, "next day") {
		t.Fatal(got)
	}
	for _, key := range "1234567" {
		a.key(plainKey(tui.CharKey(key)))
	}
	pressKey(a, tui.KeyEnter, 0)
	if got := screenOf(a, 36, 15); !strings.Contains(got, "Pick at least one start day") || f.values[2].String() != original {
		t.Fatal(got)
	}
	a.key(plainKey(tui.CharKey('1')))
	f.hours.minutes[1] = f.hours.minutes[0]
	pressKey(a, tui.KeyEnter, 0)
	if got := screenOf(a, 36, 15); !strings.Contains(got, "different times") || len(a.jobs) != 0 {
		t.Fatal(got)
	}
	pressKey(a, tui.KeyEsc, 0)
	if f.hours != nil || f.values[2].String() != original {
		t.Fatal("custom edits escaped into the draft")
	}
}

func TestDispatchCustomHours(t *testing.T) {
	for _, width := range []uint16{60, 80, 160} {
		a := dispatchScene(t, boardLooks()[0].look)
		paint := func() string { return screenOf(a, width, 24) }
		paint()
		a.recipientRule("quiet")
		f := a.orch.form
		original := f.values[2].String()
		open := func() {
			paint()
			a.key(tui.NewKeyEvent(tui.CharKey('t'), tui.KeyModControl))
			if got := paint(); !strings.Contains(got, "Days & hours") {
				t.Fatal(got)
			}
			a.key(plainKey(tui.CharKey('e')))
			if f.hours == nil || a.menu != nil {
				t.Fatal("custom hours not opened")
			}
		}
		open()
		paint()
		a.key(plainKey(tui.CharKey('2')))
		pressKey(a, tui.KeyEsc, 0)
		if f.hours != nil || !a.planFormShown() || f.values[2].String() != original {
			t.Fatal("Esc changed draft")
		}
		open()
		for _, key := range "2467" {
			a.key(plainKey(tui.CharKey(key)))
		}
		for range 4 {
			pressKey(a, tui.KeyDown, 0)
		}
		pressKey(a, tui.KeyLeft, tui.KeyModShift)
		got := paint()
		if !strings.Contains(got, "next day") {
			t.Fatal(got)
		}
		for _, c := range f.hours.targets {
			if c.field == hoursEnd && c.value == -60 {
				clickAt(a, c.area)
				break
			}
		}
		pressKey(a, tui.KeyEnter, 0)
		if f.hours != nil || !strings.HasSuffix(f.values[2].String(), " 1 1,3,5 22:00 06:00") || len(a.jobs) != 0 {
			t.Fatalf("draft %q", f.values[2].String())
		}
		paint()
		for _, c := range f.options {
			if c.field == 7 && c.value == "leads" {
				clickAt(a, c.area)
				break
			}
		}
		if f.values[7].String() != "leads" {
			t.Fatal("choice did not update")
		}
		if _, problem := f.mutation(false, a.orch.snapshot().document.members); problem != "" {
			t.Fatal(problem)
		}
	}
	for _, v := range []string{"weekly 2026-12-14 2 1,3,6 22:37 06:01", "daily all-day", "always", "weekly 2025-06-09 1 2,4 all-day"} {
		h, err := editPlanHours(v, "2026-12-14", "UTC")
		if err != "" {
			t.Fatal(err)
		}
		if got, problem := h.schedule(); got != v || problem != "" {
			t.Fatalf("%s -> %s / %s", v, got, problem)
		}
	}
}

func TestDispatchExplicitScope(t *testing.T) {
	a := dispatchScene(t, boardLooks()[0].look)
	a.workspace.Selected = ptr(OpsTarget{Kind: TargetDigestAll})
	a.dispatchCommand("Rules")
	paint := func() string { return screenOf(a, 160, 36) }
	paint()
	a.orchBound("JobNew", false)
	if f := a.orch.form; f == nil || f.values[1].String() != "" {
		t.Fatal("a rule should not target everyone automatically")
	}
	a.orch.form = nil
	paint()
	a.key(plainKey(tui.CharKey('I')))
	if a.menu == nil || len(a.menu.entries) != 2 {
		t.Fatalf("inspect did not open: %s", paint())
	}
	a.paste("night-2")
	pressKey(a, tui.KeyEnter, 0)
	if m := a.selectedMember(); m == nil || m.Identity != orchRosterID(7) || a.orch.section != sectionAgents {
		t.Fatal("selected the wrong active member")
	}
	a.dispatchCommand("Jobs")
	paint()
	a.key(plainKey(tui.CharKey('N')))
	if a.menu == nil || a.menu.find == nil {
		t.Fatalf("no owner picker: %s", paint())
	}
	a.paste("night-1")
	pressKey(a, tui.KeyEnter, 0)
	if m := a.selectedMember(); m == nil || m.Identity != orchRosterID(6) {
		t.Fatal("wrong job recipient")
	}
}

func TestDispatchOwnerReview(t *testing.T) {
	a := dispatchScene(t, boardLooks()[0].look)
	s := a.orch.snapshot()
	s.ownerRead = true
	s.owner = &DigestOwnerDocument{Revision: 3}
	a.dispatchCommand("Owner")
	screenOf(a, 100, 32)
	pressKey(a, tui.KeyEnter, 0)
	if a.menu == nil || a.menu.find == nil {
		t.Fatal("choose")
	}
	a.paste("night-1")
	pressKey(a, tui.KeyEnter, 0)
	if a.confirm == nil || a.confirm.action != "Assign" || len(a.jobs) != 0 {
		t.Fatal("missing assignment preview")
	}
	s.owner.Revision++
	a.confirm.choose(a)
	if len(a.jobs) != 0 {
		t.Fatal("stale change accepted")
	}
	a.confirm = nil
	s.owner.Owner = &DigestOwner{ID: orchRosterID(6), Name: "night-1"}
	a.ownerTalkTo(s.owner.Owner, ownerGuide)
	if a.input == nil || a.input.text.String() != ownerGuide || a.tab != TabAgents || !a.returnToActivity {
		t.Fatalf("no owner handoff: %v", a.notice)
	}
	a.input.text = tui.NewEditor("saved private draft")
	a.rememberDraft()
	a.input = nil
	a.selectTab(TabActivity)
	a.ownerTalkTo(s.owner.Owner, ownerGuide)
	if a.input == nil || a.input.text.String() != "saved private draft" {
		t.Fatal("assignment overwrote draft")
	}
}

func TestDispatchSavingsOrder(t *testing.T) {
	a := dispatchScene(t, boardLooks()[0].look)
	a.labels = labelsFromDocument("digest", digestRowsDocument(t, a, true), false)
	a.dispatchCommand("Savings")
	paint := func() { screenOf(a, 160, 38) }
	paint()
	period := a.reportWindow()
	d := &settledReport{members: map[string]settledCounts{}}
	for i := 0; i < 5; i++ {
		d.members[orchRosterID(i)] = settledCounts{messages: uint64(10 + i), batches: 6, measured: 6, idle: uint64(2 + i*2), medianMS: ptr(uint64(20 - i)), complete: i != 4}
	}
	a.labels.replaceSettled(period, d)
	paint()
	base := slices.Clone(a.activityVisibleRows())
	before := *a.selectedMember()
	clickAt(a, dispatchHit(t, a, "by-fewer"))
	paint()
	if a.orch.order != orderFewer || *a.selectedMember() != before {
		t.Fatal("sort changed selection")
	}
	check := func(first, last string) {
		t.Helper()
		rows, order := a.rows(), a.activityVisibleRows()
		if rows[order[0]].Target.Kind != TargetDigestAll || rows[order[1]].Target.Identity != first || rows[order[4]].Target.Identity != last || rows[order[5]].Target.Identity != orchRosterID(4) {
			t.Fatalf("expected %s..%s, got %v", first, last, order)
		}
	}
	check(orchRosterID(3), orchRosterID(0))
	pressKey(a, tui.KeyHome, 0)
	pressKey(a, tui.KeyDown, 0)
	if who := a.selectedMember(); who == nil || who.Identity != orchRosterID(3) {
		t.Fatal("keyboard skipped first visible recipient")
	}
	paint()
	clickAt(a, dispatchHit(t, a, "by-extra"))
	check(orchRosterID(0), orchRosterID(3))
	a.key(plainKey(tui.CharKey('V')))
	if a.menu == nil {
		t.Fatal("keyboard order picker")
	}
	a.key(plainKey(tui.CharKey('4')))
	if a.orch.order != orderDelay {
		t.Fatal("order delay")
	}
	check(orchRosterID(0), orchRosterID(3))
	a.dispatchCommand("what-if")
	if !slices.Equal(base, a.activityVisibleRows()) {
		t.Fatal("order escaped into hypothetical data")
	}
	a.dispatchCommand("what-if")
	d.stale = true
	if !slices.Equal(base, a.activityVisibleRows()) {
		t.Fatal("stale history used for ordering")
	}
	d.stale = false
	a.dispatchCommand("People")
	paint()
	if !slices.Equal(base, a.activityVisibleRows()) || a.reportWindow() != period {
		t.Fatal("order escaped into recipients or changed the period")
	}
}

func TestDispatchPeriodReview(t *testing.T) {
	for _, look := range boardLooks() {
		a := dispatchScene(t, look.look)
		a.dispatchCommand("Rules")
		got := screenOf(a, 160, 42)
		if !strings.Contains(got, "Scheduled together") || !strings.Contains(got, "OTHER RULES") || !strings.Contains(got, "Quiet hours") {
			t.Fatal(got)
		}
		clickAt(a, dispatchHit(t, a, "OrchestrationWeek"))
		if a.orch.query.days != 7 || len(a.jobs) != 0 {
			t.Fatal("range did not change independently")
		}
		read := a.orch.read()
		a.orch.apply(read, read.readWith(orchRosterAPI(t)))
		screenOf(a, 160, 42)
		s := a.orch.snapshot()
		p := a.orch.selectedPlan()
		slots := rulePeriods(s, p)
		if len(slots) < 3 {
			t.Fatal("missing periods")
		}
		var hit *orchHit
		for _, h := range a.orch.hits {
			if h.control.kind == controlPreviewTime && h.control.instant == slots[1].startMS && a.activityLayout(a.workspaceBody(a.screen)).related.Contains(tui.Position{X: h.area.X, Y: h.area.Y}) {
				hit = &h
				break
			}
		}
		if hit == nil {
			t.Fatal("missing period target")
		}
		clickAt(a, hit.area)
		if a.orch.followNow || a.orch.query.atMS != slots[1].startMS || len(a.jobs) != 0 {
			t.Fatal("click did not preview the correct period")
		}
	}
	for _, stale := range []bool{true, false} {
		a := dispatchScene(t, boardLooks()[0].look)
		a.dispatchCommand("Rules")
		screenOf(a, 80, 24)
		a.key(plainKey(tui.CharKey('V')))
		if a.menu == nil || len(a.menu.entries) < 4 {
			t.Fatal("no keyboard period menu")
		}
		doc := a.orch.snapshot().document
		want := doc.timeline[0].startMS
		if stale {
			doc.timeline = nil
		}
		for range 3 {
			pressKey(a, tui.KeyDown, 0)
		}
		pressKey(a, tui.KeyEnter, 0)
		if a.orch.followNow != stale || !stale && a.orch.query.atMS != want || a.menu != nil || len(a.jobs) != 0 {
			t.Fatal("keyboard preview accepted stale data or missed valid period")
		}
	}
}

func TestDispatchSavingsBalance(t *testing.T) {
	for _, theme := range boardLooks() {
		a := dispatchScene(t, theme.look)
		a.labels = labelsFromDocument("digest", digestRowsDocument(t, a, true), false)
		a.dispatchCommand("Savings")
		d := &settledReport{members: map[string]settledCounts{
			orchRosterID(1): {messages: 42, batches: 10, measured: 10, idle: 17, medianMS: ptr(uint64(8000)), complete: true},
			orchRosterID(2): {messages: 18, batches: 4, measured: 4, idle: 1, medianMS: ptr(uint64(84000)), complete: true},
			orchRosterID(3): {messages: 10, batches: 3, complete: true},
		}}
		a.labels.replaceSettled(a.reportWindow(), d)
		draw := func() string { return screenOf(a, 188, 53) }
		text := draw()
		for _, want := range []string{"FEWER WAKES", "Partial", "7 fewer", "3 extra", "4 net avoided", "MAX P50", "Wake balance", "70 messages → 17 deliveries"} {
			if !strings.Contains(text, want) {
				t.Fatalf("missing %s: %s", want, text)
			}
		}
		if _, found := d.counts([]string{orchRosterID(1), orchRosterID(2)}); !found {
			t.Fatal("missing settled data")
		}
		var bar tui.Rect
		for _, h := range a.hits {
			if h.kind == hitRow && h.area.X > 88 && h.target.Identity == orchRosterID(2) {
				bar = h.area
			}
		}
		if bar.IsEmpty() {
			t.Fatal("missing chart hit")
		}
		clickAt(a, bar)
		if m := a.selectedMember(); m == nil || m.Identity != orchRosterID(2) {
			t.Fatal("chart did not select contributor")
		}
		prev := *a.selectedMember()
		draw()
		clickAt(a, dispatchHit(t, a, "total-estimate"))
		if a.orch.jobText == nil || !strings.Contains(a.orch.jobText.text, "All agents") || !strings.Contains(a.orch.jobText.text, "70 settled messages") || *a.selectedMember() != prev {
			t.Fatal("headline opened an individual estimate")
		}
		a.orch.jobText = nil
		for _, w := range []uint16{60, 80, 110, 144, 188} {
			if text = screenOf(a, w, 24); !strings.Contains(text, "FEWER WAKES") || !strings.Contains(text, "WAKES") {
				t.Fatal(text)
			}
			clickAt(a, dispatchHit(t, a, "by-delay"))
			if a.orch.order != orderDelay || *a.selectedMember() != prev {
				t.Fatal("wait order changed identity")
			}
		}
		d.stale = true
		if text = draw(); strings.Contains(text, "4 net avoided") || strings.Contains(text, "70 messages") || !strings.Contains(text, "Read failed") {
			t.Fatal("stale history displayed as current")
		}
	}
}

func TestDispatchRouteTrialReturnsToDirection(t *testing.T) {
	for _, w := range []uint16{60, 80, 120, 160, 210} {
		a := dispatchScene(t, boardLooks()[0].look)
		a.labels = labelsFromDocument("digest", digestRowsDocument(t, a, true), false)
		before := *a.workspace.Selected
		paint := func() string { return screenOf(a, w, 36) }
		paint()
		a.togglePairs()
		pressKey(a, tui.KeyLeft, 0)
		from, to := a.matrixSelected()
		if from == nil || to == nil {
			t.Fatal("missing route")
		}
		actual := &settledReport{members: map[string]settledCounts{
			to.identityID:   {messages: 40, batches: 21, complete: true},
			from.identityID: {messages: 70, batches: 33, complete: true}}}
		estimate := &settledReport{members: map[string]settledCounts{
			to.identityID:   {messages: 40, batches: 12, complete: true},
			from.identityID: {messages: 70, batches: 31, complete: true}}}
		a.labels.replaceSettled(a.digestWindow, actual)
		a.digest.trials = map[trialKey]trialRead{{a.digestWindow, 15}: {report: &trialReport{actual, estimate, 12}}}
		original := paint()
		if w == 160 && (!strings.Contains(original, "40 messages") || !strings.Contains(original, "all senders")) {
			t.Fatalf("inbox missing:\n%s", original)
		}
		if w > 100 {
			clickAt(a, dispatchHit(t, a, "route-trial"))
		} else {
			a.key(plainKey(tui.CharKey('t')))
		}
		screen := paint()
		if !a.showImpact() || a.orch.trialMinutes != 15 || a.selectedMember() == nil || a.selectedMember().Identity != to.identityID || !strings.Contains(screen, "all senders") || !strings.Contains(screen, "21 → ~12") {
			t.Fatalf("wrong trial at %d:\n%s", w, screen)
		}
		pressKey(a, tui.KeyRight, 0)
		if a.orch.trialMinutes != 30 {
			t.Fatal("interval")
		}
		paint()
		pressKey(a, tui.KeyEsc, 0)
		paint()
		f, r := a.matrixSelected()
		if a.orch.section != sectionMatrix || !a.orch.matrix.heat || f != from || r != to || *a.workspace.Selected != before || a.orch.trialMinutes != 0 || len(a.jobs) > 0 {
			t.Fatalf("lost direction or wrote from preview at %d", w)
		}
	}
}

func TestDispatchBannerHoverHasNoUnderlinedRows(t *testing.T) {
	for _, look := range boardLooks() {
		a := dispatchScene(t, look.look)
		screenOf(a, 188, 53)
		var r tui.Rect
		for _, hit := range a.orch.hits {
			if (hit.control.command == "Routes" || hit.control.command == "restrictions") && hit.area.Height > 1 {
				r = hit.area
				break
			}
		}
		if r.IsEmpty() {
			t.Fatal("no Routes banner")
		}
		a.mouse(tui.MouseEvent{Kind: tui.MouseMoved, Column: r.X + 1, Row: r.Y + 1})
		b := tui.EmptyBuffer(tui.NewRect(0, 0, 188, 53))
		a.renderFrame(b)
		if a.pointerCue != r {
			t.Fatalf("hover target %v want %v", a.pointerCue, r)
		}
		for y := r.Y; y < r.Bottom(); y++ {
			for x := r.X; x < r.Right(); x++ {
				if b.At(x, y).Modifier&tui.ModifierUnderlined != 0 {
					t.Fatalf("underlined banner at %d,%d", x, y)
				}
			}
		}
	}
}
