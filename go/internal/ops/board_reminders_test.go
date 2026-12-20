package ops

import (
	"os"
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
	drawReminders(a, 84, 24)
	for _, hit := range a.tabHits {
		if hit.tab == 4 {
			a.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: hit.area.X, Row: hit.area.Y})
		}
	}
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

func TestReminderEditorAndWrite(t *testing.T) {
	a := reminderScene(t)
	core := fakeTMT(t, `body=$(cat)
 case "$body" in
 *'"operation":"digest.rules.list"'*) echo '{"items":[]}' ;;
 *'"operation":"digest.rules.set"'*) printf '%s' "$body" > "$0.request"
 id=$(printf '%s' "$body" | sed -E 's/.*"id":"([^"]+)".*/\1/')
 echo '{"id":"'"$id"'","name":"daily","actor":"`+sceneMember+`","revision":1,"enabled":true,"mode":"enforce","trigger":{"kind":"discipline","mode":"active","zone":"UTC","cron":"0 9 * * 1-5"},"check":{"kind":"none"},"scope":{"seats":["`+sceneMember+`"]},"output":{"prompt":"Read notes"},"reason":"Team policy"}' ;;
 *) exit 2 ;;
 esac`)
	reminderRun(t, a, core)
	p := a.reminders
	if got := drawReminders(a, 84, 24); !strings.Contains(got, "No reminders") {
		t.Fatal(got)
	}
	a.key(plainKey(tui.CharKey('n')))
	draw := func() string { return drawReminders(a, 84, 24) }
	key := func(code tui.KeyCodeKind) { a.key(plainKey(tui.KeyCode{Kind: code})) }
	draw()
	a.paste("daily")
	key(tui.KeyTab)
	key(tui.KeyRight)
	for range 4 {
		key(tui.KeyTab)
	}
	a.paste("Read notes")
	key(tui.KeyEnter)
	if len(a.jobs) != 0 || p.draft.problem == "" {
		t.Fatal("missing reason accepted")
	}
	if p.draft.state.Focus != (tui.Focus{Kind: tui.FocusField, Index: 7}) {
		t.Fatal("missing reason must focus the reason field")
	}
	a.paste("Team policy")
	key(tui.KeyEsc)
	if p.editing() {
		t.Fatal("Esc did not close form")
	}
	a.key(plainKey(tui.CharKey('d')))
	if got := draw(); !strings.Contains(got, "worker") || !strings.Contains(got, "Read notes") {
		t.Fatal(got)
	}
	key(tui.KeyEnter)
	reminderRun(t, a, core)
	if got := draw(); !strings.Contains(got, "Review reminder") || !strings.Contains(got, "worker") {
		t.Fatal(got)
	}
	key(tui.KeyRight)
	key(tui.KeyEnter)
	key(tui.KeyEnter)
	reminderRun(t, a, core)
	data, err := os.ReadFile(core.executable + ".request")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := Decode(data)
	q := Path(doc, "input")
	if err != nil || Path(q, "team") != sceneRoom || Path(q, "teamId") != sceneRoom || Path(q, "seat") != nil || Path(q, "ifRevision") != Num(0) || Path(q, "reason") != "Team policy" || !Equal(Path(q, "rule", "scope", "seats"), []any{sceneMember}) || Path(q, "rule", "output", "prompt") != "Read notes" || Path(q, "rule", "trigger", "mode") != "active" || Path(q, "rule", "mode") != "enforce" {
		t.Fatalf("wrong audited request %s", data)
	}
	if p.draft != nil || len(a.jobs) != 1 || !p.reading {
		t.Fatalf("save not confirmed %v", p)
	}
}

func TestReminderListAndConflict(t *testing.T) {
	a := reminderScene(t)
	core := fakeTMT(t, `body=$(cat)
 case "$body" in
 *'"operation":"digest.rules.list"'*) echo '{"items":[{"id":"other","trigger":{"kind":"hook"}},{"id":"daily","actor":"`+sceneMember+`","revision":7,"enabled":true,"mode":"enforce","trigger":{"kind":"discipline","mode":"active","zone":"UTC","cron":"0 9 * * 1-5"},"check":{"kind":"none"},"scope":{"seats":["*"]},"output":{"prompt":"Read notes"},"reason":"Keep context"}]}' ;;
 *'"operation":"digest.rules.set"'*) printf '%s' "$body" > "$0.request"; echo '{"error":{"code":"DIGEST_RULE_CONFLICT","message":"stale"}}';exit 1;;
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
	drawReminders(a, 84, 24)
	a.key(plainKey(tui.CharKey(' ')))
	drawReminders(a, 84, 24)
	a.paste("Pause for review")
	pressKey(a, tui.KeyEnter, 0)
	reminderRun(t, a, core)
	drawReminders(a, 84, 24)
	pressKey(a, tui.KeyRight, 0)
	pressKey(a, tui.KeyEnter, 0)
	reminderRun(t, a, core)
	data, err := os.ReadFile(core.executable + ".request")
	if err != nil {
		t.Fatal(err)
	}
	doc, _ := Decode(data)
	q := Path(doc, "input")
	if Path(q, "enabled") != false || Path(q, "rule") != nil || Path(q, "ifRevision") != Num(7) || Path(q, "id") != "daily" {
		t.Fatalf("wrong toggle %s", data)
	}
	if len(a.jobs) != 0 || p.saving || !p.rules[0].enabled || p.draft == nil || p.draft.reason() != "Pause for review" || !strings.Contains(p.draft.problem, "Changed elsewhere") {
		t.Fatal("conflict changed rule or lost draft")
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

func TestReminderTriggerAndDraft(t *testing.T) {
	a := reminderScene(t)
	core := fakeTMT(t, `echo '{"items":[]}'`)
	reminderRun(t, a, core)
	a.reminderAction('n')
	d := a.reminders.draft
	if d.editors[0].String() != "" {
		t.Fatal("new name must start empty")
	}
	drawReminders(a, 84, 24)
	a.paste("Review")
	pressKey(a, tui.KeyTab, 0)
	pressKey(a, tui.KeyTab, 0)
	pressKey(a, tui.KeyRight, 0)
	if got := drawReminders(a, 84, 24); !strings.Contains(got, "After compaction") || strings.Contains(got, "Time zone") {
		t.Fatal(got)
	}
	pressKey(a, tui.KeyTab, 0)
	a.paste("Read the checklist")
	pressKey(a, tui.KeyTab, 0)
	pressKey(a, tui.KeyTab, 0)
	a.paste("handoff")
	pressKey(a, tui.KeyEsc, 0)
	pressKey(a, tui.KeyEsc, 0)
	a.openReminders()
	reminderRun(t, a, core)
	a.reminderAction('d')
	if a.reminders.draft != d || !a.reminders.editing() || d.validate() != "" || d.pending.prompt != "Read the checklist" {
		t.Fatal("draft lost")
	}
	def := d.pending.definition()
	if !Equal(Path(def, "trigger"), Obj("kind", "discipline", "mode", "compact")) {
		t.Fatal("timer fields leaked")
	}
	a.changeReminderChoice(2, 1)
	if d.validate() != "" || d.pending.cron != "0 9 * * 1-5" || d.pending.schedule() != "Weekdays 09:00" || d.pending.prompt != "Read the checklist" {
		t.Fatal(d.pending)
	}
	d.editors[3] = tui.NewEditor("Daily 13:45")
	if d.validate() != "" || d.pending.cron != "45 13 * * *" || d.pending.schedule() != "Daily 13:45" {
		t.Fatal(d.pending)
	}
	d.editors[3] = tui.NewEditor("Daily 26:00")
	if d.validate() == "" {
		t.Fatal("invalid hour accepted")
	}
}

func TestReminderDeleteConfirmation(t *testing.T) {
	a := reminderScene(t)
	core := fakeTMT(t, `body=$(cat)
 rule='"id":"a","name":"Check","actor":"`+sceneMember+`","mode":"enforce","enabled":true,"scope":{"seats":["*"]},"trigger":{"kind":"discipline","mode":"compact"},"output":{"prompt":"Read notes"},"check":{"kind":"none"}'
 case "$body" in
 *'"operation":"digest.rules.list"'*) echo '{"items":[{'"$rule"',"revision":2,"reason":"Keep"}]}' ;;
 *'"operation":"digest.rules.delete"'*) echo "$body" > "$0.request"; echo '{'"$rule"',"operation":"delete","revision":3,"reason":"Retired"}' ;;
 *) exit 2 ;;
 esac`)
	reminderRun(t, a, core)
	a.reminderAction('x')
	drawReminders(a, 84, 24)
	a.paste("Retired")
	pressKey(a, tui.KeyEnter, 0)
	reminderRun(t, a, core)
	if got := drawReminders(a, 84, 24); !strings.Contains(got, "Permanent") {
		t.Fatal(got)
	}
	pressKey(a, tui.KeyEnter, 0)
	if a.reminders.draft.review || len(a.jobs) != 0 {
		t.Fatal("default confirmed deletion")
	}
	drawReminders(a, 84, 24)
	pressKey(a, tui.KeyEnter, 0)
	reminderRun(t, a, core)
	drawReminders(a, 84, 24)
	pressKey(a, tui.KeyRight, 0)
	pressKey(a, tui.KeyEnter, 0)
	reminderRun(t, a, core)
	raw, err := os.ReadFile(core.executable + ".request")
	doc, _ := Decode(raw)
	if err != nil || !Equal(Path(doc, "input"), Obj("team", sceneRoom, "teamId", sceneRoom, "id", "a", "ifRevision", Num(2), "reason", "Retired")) || a.reminders.draft != nil {
		t.Fatalf("delete %s %v", raw, err)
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
	pressKey(a, tui.KeyEnter, 0)
	if p.draft == nil || p.draft.original != other || p.draft.editors[0].String() != other.name {
		t.Fatal("display numbering changed the selected rule or editable name")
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
	if a.menu != nil || p.selected != "third" || p.draft != nil || len(a.jobs) != 0 || a.workspace.Query != "unrelated" {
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
	pressKey(a, tui.KeyEnter, 0)
	draft := p.draft
	pressKey(a, tui.KeyEsc, 0)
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
	if a.menu != nil || p.selected != "two" || draft == nil || p.draft != draft || p.editing() || draft.original.id != "one" {
		t.Fatal("jump lost the original parked draft")
	}
}

func TestReminderFeedbackKeepsTeamButtons(t *testing.T) {
	a := reminderScene(t)
	core := fakeTMT(t, `echo '{"items":[]}'`)
	reminderRun(t, a, core)
	p := a.reminders
	first := p.team.room
	other := OpsSquad{Name: "harbor", RoomID: "other"}
	a.snapshot().Roster.Squads = append(a.snapshot().Roster.Squads, other)
	a.reminderAction('r')
	reminderRun(t, a, core)
	for _, tc := range []struct {
		width  uint16
		notice string
		key    rune
		room   string
	}{
		{64, "Saved Resume checklist", ']', other.RoomID},
		{80, "Deleted Release handoff checklist", '[', first},
		{51, "Saved Resume checklist", ']', other.RoomID},
	} {
		p.replace([]reminderRule{{id: "one", name: "Resume checklist", enabled: true, target: "*", compact: true}}, 0)
		p.notice = tc.notice
		drawReminders(a, 132, 34)
		if small := drawReminders(a, 50, 19); strings.Contains(small, "‹ Team") || strings.Contains(small, "Team ›") {
			t.Fatalf("partial team controls:\n%s", small)
		}
		frame := drawReminders(a, tc.width, 19)
		for _, label := range []string{"Disable", "‹ Team", "Team ›", tc.notice} {
			if !strings.Contains(frame, label) {
				t.Fatalf("missing %q after resize:\n%s", label, frame)
			}
		}
		for _, hit := range p.hits {
			if hit.key == tc.key {
				clickAt(a, hit.area)
				break
			}
		}
		reminderRun(t, a, core)
		if p.team.room != tc.room || p.notice != "" {
			t.Fatalf("after %c got room %q and notice %q", tc.key, p.team.room, p.notice)
		}
	}
}

func TestReminderLongFeedbackKeepsActions(t *testing.T) {
	a := reminderScene(t)
	p := a.reminders
	p.reading = false
	p.replace([]reminderRule{{id: "one", name: "Check", enabled: true, target: "*", compact: true}}, 0)
	p.notice = "Deleted #" + sceneMember
	frame := drawReminders(a, 54, 16)
	if !strings.Contains(frame, "Refresh") || !strings.Contains(frame, p.notice) {
		t.Fatal(frame)
	}
	for _, action := range []rune{' ', 'x'} {
		a.reminderAction(action)
		if got := drawReminders(a, 60, 9); !strings.Contains(got, "Reason") || p.draft.hits.Fields[0].IsEmpty() {
			t.Fatal(got)
		}
		a.paste("On hold")
		if p.draft.reason() != "On hold" {
			t.Fatal("reason no longer editable in one row")
		}
		pressKey(a, tui.KeyBackTab, 0)
		pressKey(a, tui.KeyEnter, 0)
		if p.draft != nil {
			t.Fatal("discard lost focus")
		}
	}
}

func TestReminderExistingRuleReview(t *testing.T) {
	for _, action := range []rune{'e', ' ', 'x'} {
		a := reminderScene(t)
		p := a.reminders
		p.reading = false
		a.jobs = nil
		r := reminderRule{id: "handoff-b", name: "Handoff", target: sceneMember, revision: 7, compact: true, enabled: true, prompt: "Check the queue"}
		p.replace([]reminderRule{r}, 0)
		a.reminderAction(action)
		d := p.draft
		form := drawReminders(a, 84, 24)
		if action != 'e' && (!strings.Contains(form, "worker") || !strings.Contains(form, r.id)) {
			t.Errorf("missing context before entering a reason\n%s", form)
		}
		d.editors[len(d.editors)-1] = tui.NewEditor("Shift change")
		pressKey(a, tui.KeyEnter, 0)
		reminderRun(t, a, fakeTMT(t, "exit 2"))
		review := drawReminders(a, 84, 24)
		for _, want := range []string{"worker", "Handoff", "revision 7", "Rule ID", r.id, "Shift change"} {
			if !strings.Contains(review, want) {
				t.Errorf("action %q missing %q\n%s", action, want, review)
			}
		}
		if action == ' ' && !strings.Contains(review, "Disable") || action == 'x' && !strings.Contains(review, "Permanent") {
			t.Fatal(review)
		}
		if action == 'x' {
			if narrow := drawReminders(a, 36, 12); !strings.Contains(narrow, "Delete permanently?") {
				t.Fatalf("the warning scrolled out of view\n%s", narrow)
			}
		}
		pressKey(a, tui.KeyEnter, 0)
		if d.review || len(a.jobs) != 0 || d.reason() != "Shift change" {
			t.Fatal("default action changed a rule or lost the reason")
		}
	}
}

func TestReminderDeleteNeighbor(t *testing.T) {
	for _, tc := range []struct {
		remove, want string
		duplicate    bool
	}{{"b", "c", false}, {"c", "b", false}, {"d", "c", false}, {"b", "c", true}} {
		a := reminderScene(t)
		p := a.reminders
		a.jobs = nil
		p.reading = false
		var rows []reminderRule
		var remaining []any
		var deleted *Object
		for _, id := range []string{"a", "b", "c", "d"} {
			r := reminderRule{id: id, name: "Check " + id, target: "*", revision: 2, compact: true, enabled: true, prompt: "Review", actor: sceneMember, reason: "Keep"}
			if id == "d" {
				r.target = sceneMember
			}
			if tc.duplicate && id == "c" {
				r.name = "Check b"
			}
			rows = append(rows, r)
			item := r.definition().Set("id", id).Set("actor", r.actor).Set("revision", Num(2)).Set("reason", r.reason)
			if id == tc.remove {
				deleted = item.Set("operation", "delete").Set("revision", Num(3)).Set("reason", "Retired")
			} else {
				remaining = append(remaining, item)
			}
		}
		p.replace(rows, 0)
		p.selectRule(tc.remove)
		a.reminderAction('x')
		drawReminders(a, 84, 24)
		a.paste("Retired")
		pressKey(a, tui.KeyEnter, 0)
		core := fakeTMT(t, `case "$(cat)" in
 *digest.rules.delete*) echo '`+Encode(deleted)+`' ;;
 *digest.rules.list*) echo '`+Encode(Obj("items", remaining))+`' ;;
 *) exit 2 ;;
 esac`)
		reminderRun(t, a, core)
		drawReminders(a, 84, 24)
		pressKey(a, tui.KeyRight, 0)
		pressKey(a, tui.KeyEnter, 0)
		reminderRun(t, a, core)
		reminderRun(t, a, core)
		got := drawReminders(a, 36, 15)
		notice := "Deleted Check " + tc.remove
		if tc.duplicate {
			notice = "Deleted #" + tc.remove
		}
		if p.selected != tc.want || !strings.Contains(got, notice) || !strings.Contains(got, "Disable") {
			t.Errorf("delete %s selected %q, want %s and feedback\n%s", tc.remove, p.selected, tc.want, got)
		}
	}
}

func TestReminderRankingsAndClearedFrame(t *testing.T) {
	a := liveScene(t, "live-providers", boardLooks()[0].look)
	drawReminders(a, 100, 36)
	before := a.leaderboard.agents
	for _, hit := range a.tabHits {
		if hit.tab == 3 {
			a.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: hit.area.X, Row: hit.area.Y})
		}
	}
	if a.leaderboard.agents == before || a.reminders != nil {
		t.Fatal("rankings action")
	}
	a.key(plainKey(tui.CharKey('4')))
	if a.leaderboard.agents != before {
		t.Fatal("4 did not restore ranking")
	}
	a = reminderScene(t)
	p := a.reminders
	p.reading = false
	p.replace([]reminderRule{{id: "morning-review", revision: 17, target: "*", cron: "0 9 * * 1-5", zone: "UTC", prompt: "Checklist", enabled: true}}, 0)
	p.notice = "Saved Morning review"
	frame := drawReminders(a, 100, 30)
	for _, text := range []string{"Weekdays 09:00 UTC", "0 9 * * 1-5", "Revision 17", "Rule ID", "morning-review", "Saved Morning review"} {
		if strings.Count(frame, text) != 1 {
			t.Fatalf("%s\n%s", text, frame)
		}
	}
	a.reminderAction('n')
	frame = drawReminders(a, 100, 30)
	if strings.Contains(frame, "ision 17") || strings.Contains(frame, "Saved Morning review") || strings.Contains(frame, "Checklist") || !strings.Contains(frame, "New reminder") {
		t.Fatal(frame)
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

func TestReminderRefreshParkedDraft(t *testing.T) {
	a := reminderScene(t)
	p := a.reminders
	p.reading = false
	a.jobs = nil
	original := reminderRule{id: "morning", name: "Morning", revision: 3, enabled: true, target: "*", compact: true, prompt: "Initial"}
	p.replace([]reminderRule{original}, 0)
	a.reminderAction('e')
	d := p.draft
	d.editors[3] = tui.NewEditor("My changes")
	d.editors[len(d.editors)-1] = tui.NewEditor("Keep the checklist")
	pressKey(a, tui.KeyEsc, 0)
	current := original
	current.revision = 4
	current.prompt = "Team edits"
	current.name = "Updated"
	current.enabled = false
	p.replace([]reminderRule{current}, 0)
	a.reminderAction('d')
	drawReminders(a, 90, 28)
	pressKey(a, tui.KeyEnter, 0)
	core := fakeTMT(t, `cat > "$0.request"; echo '{"error":{"code":"DIGEST_RULE_CONFLICT","message":"stale"}}';exit 1`)
	reminderRun(t, a, core)
	if !d.review || !strings.Contains(d.summary, "Team edits") || !strings.Contains(d.summary, "My changes") || !strings.Contains(d.summary, "Updated") || !strings.Contains(d.summary, "revision 4") {
		t.Fatal(d.summary)
	}
	drawReminders(a, 90, 28)
	pressKey(a, tui.KeyEnter, 0)
	if d.review || len(a.jobs) != 0 || d.editors[3].String() != "My changes" {
		t.Fatal("Back lost draft or wrote")
	}
	drawReminders(a, 90, 28)
	pressKey(a, tui.KeyEnter, 0)
	reminderRun(t, a, core)
	drawReminders(a, 90, 28)
	pressKey(a, tui.KeyRight, 0)
	pressKey(a, tui.KeyEnter, 0)
	reminderRun(t, a, core)
	data, err := os.ReadFile(core.executable + ".request")
	doc, _ := Decode(data)
	q := Path(doc, "input")
	if err != nil || Path(q, "ifRevision") != Num(4) || Path(q, "rule", "name") != "Updated" || Path(q, "rule", "enabled") != false || Path(q, "rule", "output", "prompt") != "My changes" {
		t.Fatalf("stale or destructive write %s", data)
	}
	drawReminders(a, 90, 28)
	pressKey(a, tui.KeyEnter, 0)
	if len(a.jobs) != 0 {
		t.Fatal("conflict retried before refresh")
	}
	pressKey(a, tui.KeyEsc, 0)
	if got := drawReminders(a, 60, 18); strings.Contains(got, "1 off") || !strings.Contains(got, "r to refresh") {
		t.Fatal(got)
	}
	a.reminderAction('r')
	reminderRun(t, a, fakeTMT(t, `echo '{"items":[]}'`))
	if got := drawReminders(a, 60, 18); !strings.Contains(got, "resume your draft") || strings.Contains(got, "+ New") {
		t.Fatal(got)
	}
	a.reminderAction('d')
	drawReminders(a, 90, 28)
	pressKey(a, tui.KeyEnter, 0)
	if len(a.jobs) != 0 || d.problem == "" || d.editors[3].String() != "My changes" {
		t.Fatal("missing rule could be saved or draft lost")
	}
}

func TestReminderMessageEditing(t *testing.T) {
	a := reminderScene(t)
	p := a.reminders
	p.reading = false
	a.jobs = nil
	a.reminderAction('n')
	d := p.draft
	drawReminders(a, 80, 24)
	a.paste("Handoff")
	for range 5 {
		pressKey(a, tui.KeyTab, 0)
	}
	a.paste("One\rTwo\r\nThree")
	if d.editors[5].String() != "One\nTwo\nThree" {
		t.Fatalf("terminal paste: %q %s", d.editors[5].String(), d.problem)
	}
	pressKey(a, tui.KeyEnter, tui.KeyModShift)
	a.paste("Four")
	a.key(tui.NewKeyEvent(tui.CharKey('n'), tui.KeyModControl))
	a.paste("Five")
	if d.editors[5].String() != "One\nTwo\nThree\nFour\nFive" || len(a.jobs) != 0 {
		t.Fatal("newline started a review or changed field")
	}
	pressKey(a, tui.KeyUp, 0)
	pressKey(a, tui.KeyEnd, 0)
	a.paste(" more")
	if got := d.editors[5].String(); got != "One\nTwo\nThree\nFour more\nFive" {
		t.Fatal(got)
	}
	a.paste("rejected\x1b[31m")
	if d.problem == "" || strings.Contains(d.editors[5].String(), "rejected") {
		t.Fatal("unsafe paste accepted")
	}
}

func TestReminderMessagePreview(t *testing.T) {
	a := reminderScene(t)
	a.jobs = nil
	p := a.reminders
	p.reading = false
	const message = "Check the notes\nFirst task\nSecond task\nLast task"
	p.replace([]reminderRule{{id: "notes", name: "Handoff", revision: 1, target: "*", compact: true, prompt: message}}, 0)
	a.reminderAction('e')
	d := p.draft
	draw := func() string { return drawReminders(a, 36, 15) }
	preview := func() {
		t.Helper()
		if got := draw(); !strings.Contains(got, "↓ Check the notes") || !strings.Contains(got, "First task") || strings.Contains(got, "Last task") {
			t.Fatal(got)
		}
	}
	preview()
	for range 3 {
		pressKey(a, tui.KeyTab, 0)
	}
	if got := draw(); !strings.Contains(got, "Last task") || a.inputCaret == nil {
		t.Fatal(got)
	}
	pressKey(a, tui.KeyHome, tui.KeyModControl)
	if got := draw(); !strings.Contains(got, "Check the notes") || d.editors[3].Cursor() != 0 {
		t.Fatal(got)
	}
	pressKey(a, tui.KeyEnd, tui.KeyModControl)
	pressKey(a, tui.KeyTab, 0)
	drawReminders(a, 84, 24)
	pressKey(a, tui.KeyEsc, 0)
	a.reminderAction('d')
	preview()
	pressKey(a, tui.KeyBackTab, 0)
	if got := draw(); d.editors[3].Cursor() != len(message) || !strings.Contains(got, "Last task") {
		t.Fatal(got)
	}
	pressKey(a, tui.KeyTab, 0)
	preview()
	r := d.hits.Fields[3]
	clickAt(a, tui.NewRect(r.X, r.Y+1, 1, 1))
	a.paste("New ")
	if got := d.editors[3].String(); got != "Check the notes\nNew First task\nSecond task\nLast task" || len(a.jobs) != 0 {
		t.Fatalf("click missed the preview row: %q", got)
	}
}

func TestReminderMessagePreviewBoundary(t *testing.T) {
	a := reminderScene(t)
	a.jobs = nil
	a.reminders.reading = false
	a.reminderAction('n')
	d := a.reminders.draft
	draw := func() string { return drawReminders(a, 36, 15) }
	draw()
	r := d.hits.Fields[5]
	if r.Width < 3 || r.Height != 1 {
		t.Fatal(r)
	}
	// End with a two-cell grapheme so byte length cannot stand in for width.
	full := strings.Repeat("a", int(r.Width)-2) + "\u754c"
	for _, ending := range []string{"", "\n", "next"} {
		d.editors[5] = tui.NewEditor(full + ending)
		frame := draw()
		row := strings.Split(frame, "\n")[r.Y]
		if !strings.Contains(row, full) || strings.Contains(row, "↑") || strings.Contains(row, "↓") != (ending != "") {
			t.Errorf("preview ending %q: %s", ending, row)
		}
	}
}

func TestReminderInputLimits(t *testing.T) {
	a := reminderScene(t)
	reminderRun(t, a, fakeTMT(t, `echo '{"items":[]}'`))
	a.reminderAction('n')
	d := a.reminders.draft
	drawReminders(a, 60, 15)
	for _, i := range []int{0, 5, 7} {
		d.state.Focus = tui.Focus{Kind: tui.FocusField, Index: i}
		text := strings.Repeat("x", d.limit(i)-1)
		a.paste(text)
		pressKey(a, tui.KeyLeft, tui.KeyModShift)
		e := &d.editors[i]
		selection := e.Selection()
		a.key(plainKey(tui.CharKey('€')))
		if e.String() != text || selection.Len() != 1 || e.Selection() != selection || !strings.Contains(d.problem, itoa(d.limit(i))) {
			t.Fatalf("missing byte-limit feedback for %s: %q", d.labels[i], d.problem)
		}
		a.key(plainKey(tui.CharKey('é')))
		if d.problem != "" || e.String() != text[:len(text)-1]+"é" || !e.Selection().IsEmpty() {
			t.Fatalf("replacement at the limit failed for %s", d.labels[i])
		}
		a.paste("x")
		if !strings.Contains(d.problem, itoa(d.limit(i))) || e.Len() != d.limit(i) {
			t.Fatalf("paste at limit for %s: %q", d.labels[i], d.problem)
		}
		if i == 5 {
			pressKey(a, tui.KeyEnter, tui.KeyModShift)
			if !strings.Contains(d.problem, "4096") || e.Len() != 4096 {
				t.Fatal("missing newline feedback")
			}
		}
		pressKey(a, tui.KeyBackspace, 0)
		if d.problem != "" || e.Len() != d.limit(i)-2 {
			t.Fatal("correction did not clear the error")
		}
	}
	if len(a.jobs) != 0 {
		t.Fatal("a rejected edit scheduled work")
	}
}

func TestReminderScheduleRecovery(t *testing.T) {
	a := reminderScene(t)
	core := fakeTMT(t, `echo '{"items":[]}'`)
	reminderRun(t, a, core)
	a.reminderAction('n')
	d := a.reminders.draft
	draw := func() string { return drawReminders(a, 44, 12) }
	d.editors[0] = tui.NewEditor("Review")
	d.editors[5] = tui.NewEditor("Check the queue")
	d.editors[7] = tui.NewEditor("Daily handoff")
	for _, tc := range []struct {
		i         int
		bad, good string
	}{
		{3, "99 9 * * *", "Daily 08:00"},
		{4, "No/Such_City", "UTC"},
		{4, "Local", "UTC"},
	} {
		d.editors[tc.i] = tui.NewEditor(tc.bad)
		d.state.Focus = tui.Focus{Kind: tui.FocusField, Index: 7}
		draw()
		pressKey(a, tui.KeyEnter, 0)
		reminderRun(t, a, core)
		frame := draw()
		if d.review || d.checking || d.problem == "" || d.state.Focus != (tui.Focus{Kind: tui.FocusField, Index: tc.i}) || d.hits.Fields[tc.i].IsEmpty() || !strings.Contains(frame, tc.bad) || d.reason() != "Daily handoff" {
			t.Fatalf("%q focus %+v\n%s", d.problem, d.state.Focus, frame)
		}
		d.editors[tc.i] = tui.NewEditor(tc.good)
	}
	pressKey(a, tui.KeyEnter, 0)
	reminderRun(t, a, core)
	if !d.review || !strings.Contains(d.summary, "Daily 08:00 UTC") || len(a.jobs) != 0 {
		t.Fatalf("could not recover: %s", d.problem)
	}
}

func TestReminderExactWidthField(t *testing.T) {
	a := reminderScene(t)
	reminderRun(t, a, fakeTMT(t, `echo '{"items":[]}'`))
	a.reminderAction('n')
	d := a.reminders.draft
	draw := func() string { return drawReminders(a, 30, 14) }
	if got := draw(); !strings.Contains(got, "Weekdays 09:00") {
		t.Fatal(got)
	}
	for range 3 {
		pressKey(a, tui.KeyTab, 0)
	}
	if got := draw(); !strings.Contains(got, "Weekdays 09:00") || !strings.Contains(got, "Daily 09:00") || a.inputCaret == nil || a.inputCaret.Y != d.hits.Fields[3].Y {
		t.Fatal(got)
	}
	r := d.hits.Fields[3]
	clickAt(a, tui.NewRect(r.X, r.Y, 1, 1))
	if d.editors[3].Cursor() != 0 {
		t.Fatal("click missed the start of the schedule")
	}
	pressKey(a, tui.KeyEnd, 0)
	a.key(tui.NewKeyEvent(tui.CharKey('u'), tui.KeyModControl))
	if !d.editors[3].IsEmpty() {
		t.Fatal("Ctrl+U left a hidden schedule")
	}
	a.paste("Weekdays 09:00")
	pressKey(a, tui.KeyTab, 0)
	if got := drawReminders(a, 26, 14); !strings.Contains(got, "Weekdays") || !strings.Contains(got, "Asia/Taipei") || !strings.Contains(got, "Fields 1–6 of 8 ─") {
		t.Fatal(got)
	}
	r = d.hits.Fields[3]
	clickAt(a, tui.NewRect(r.X+1, r.Y, 1, 1))
	if d.editors[3].Cursor() != 1 {
		t.Fatal("click on the preview used the previously hidden row")
	}
}

func TestReminderReviewReader(t *testing.T) {
	a := reminderScene(t)
	core := fakeTMT(t, `echo '{"items":[]}'`)
	reminderRun(t, a, core)
	a.reminderAction('n')
	d := a.reminders.draft
	d.editors[0] = tui.NewEditor("Review")
	d.editors[5] = tui.NewEditor(strings.Repeat("One more check.\n", 26))
	d.editors[7] = tui.NewEditor("Daily handoff")
	draw := func() string { return drawReminders(a, 44, 14) }
	draw()
	pressKey(a, tui.KeyEnter, 0)
	reminderRun(t, a, core)
	draw()
	pressKey(a, tui.KeyEnd, 0)
	if frame := draw(); !strings.Contains(frame, "Daily handoff") || d.scroll.Offset() != d.scroll.Limit() || d.scroll.Offset() == 0 {
		t.Fatal(frame)
	}
	pressKey(a, tui.KeyHome, 0)
	if d.scroll.Offset() != 0 {
		t.Fatal("Home did not return to the start")
	}
	a.key(plainKey(tui.CharKey('j')))
	if d.scroll.Offset() != 1 {
		t.Fatal("j did not scroll by one row")
	}
	a.key(plainKey(tui.CharKey('k')))
	if d.scroll.Offset() != 0 || d.state.Focus != (tui.Focus{Kind: tui.FocusButtons, Index: 0}) {
		t.Fatal("scrolling moved confirmation focus")
	}
	action := *d.hits.Buttons[1]
	a.mouse(tui.MouseEvent{Kind: tui.MouseMoved, Column: action.X, Row: action.Y})
	if a.pointerCue != action || d.state.Focus.Index != 0 {
		t.Fatal("hover should highlight Save without arming it")
	}
	pressKey(a, tui.KeyEnter, 0)
	if d.review || len(a.jobs) != 0 || d.reason() != "Daily handoff" {
		t.Fatal("Back lost the draft or scheduled a write")
	}
}

func TestReminderChoiceTargets(t *testing.T) {
	a := reminderScene(t)
	reminderRun(t, a, fakeTMT(t, `echo '{"items":[]}'`))
	a.reminderAction('n')
	d := a.reminders.draft
	drawReminders(a, 84, 24)
	r := d.hits.Fields[1]
	a.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: d.hits.Content.Right() - 1, Row: r.Y})
	if d.pending.target != "*" || d.state.Focus.Index != 0 {
		t.Fatal("blank space after the recipient changed the draft")
	}
	clickAt(a, tui.NewRect(r.Right()-1, r.Y, 1, 1))
	if d.pending.target != sceneMember {
		t.Fatal("next target missed")
	}
	a.reminders.team.members[0].Name = strings.Repeat("Long name ", 8)
	frame := drawReminders(a, 36, 20)
	r = d.hits.Fields[1]
	row := strings.Split(frame, "\n")[r.Y]
	if !strings.Contains(row, "‹ Long") || !strings.Contains(row, " ›") || r.Right() > d.hits.Content.Right() {
		t.Fatal(frame)
	}
	a.mouse(tui.MouseEvent{Kind: tui.MouseMoved, Column: r.X, Row: r.Y})
	if a.pointerCue != r || d.pending.target != sceneMember {
		t.Fatal("hover changed the recipient or missed the painted choice")
	}
	clickAt(a, tui.NewRect(r.X, r.Y, 1, 1))
	if d.pending.target != "*" {
		t.Fatal("previous target missed")
	}
	d.problem = "Invalid zone · try UTC"
	clickAt(a, d.hits.Fields[2])
	if !d.pending.compact || d.problem != "" {
		t.Fatal("switching to compaction left a hidden timer error")
	}
}

func TestReminderRecipientSearch(t *testing.T) {
	a := reminderScene(t)
	p := a.reminders
	a.jobs = nil
	p.reading = false
	const alternate = "33333333-3333-4333-8333-333333333333"
	name := "Release reviewers for the second shift"
	p.team.members = []ManagementActor{{sceneMember, name}, {alternate, name}}
	a.reminderAction('n')
	d := p.draft
	draw := func() string { return drawReminders(a, 84, 24) }
	draw()
	a.paste("Notes")
	a.key(plainKey(tui.CharKey('/')))
	pressKey(a, tui.KeyTab, 0)
	pressKey(a, tui.KeyRight, 0)
	open := func() {
		t.Helper()
		a.key(plainKey(tui.CharKey('/')))
		if a.menu == nil || a.menu.find == nil {
			t.Fatal("Send to did not open the recipient picker")
		}
	}
	open()
	if got := draw(); a.menu.selected != 1 || !strings.Contains(got, "Whole team") || !strings.Contains(got, alternate) || !strings.Contains(got, sceneMember) {
		t.Fatal(got)
	}
	a.paste("second shift")
	if len(a.menu.entries) != 2 {
		t.Fatal("the full name must match both agents")
	}
	pressKey(a, tui.KeyDown, 0)
	pressKey(a, tui.KeyEsc, 0)
	if a.menu != nil || !p.editing() || d.pending.target != sceneMember || d.state.Focus != (tui.Focus{Kind: tui.FocusField, Index: 1}) {
		t.Fatal("cancel changed the recipient or left the draft")
	}
	open()
	a.paste("no such person")
	pressKey(a, tui.KeyEnter, 0)
	if got := drawReminders(a, 36, 15); a.menu == nil || !strings.Contains(got, "No match") {
		t.Fatal(got)
	}
	pressKey(a, tui.KeyEsc, 0)
	open()
	a.paste(alternate)
	pressKey(a, tui.KeyEnter, 0)
	if a.menu != nil || d.pending.target != alternate || d.editors[0].String() != "Notes/" || d.editors[3].String() != "Weekdays 09:00" || len(a.jobs) != 0 {
		t.Fatal("selection should change only the recipient")
	}
	draw()
	for range 4 {
		pressKey(a, tui.KeyTab, 0)
	}
	a.paste("Read notes")
	pressKey(a, tui.KeyTab, 0)
	pressKey(a, tui.KeyTab, 0)
	a.paste("Policy")
	pressKey(a, tui.KeyEnter, 0)
	reminderRun(t, a, fakeTMT(t, "exit 2"))
	if !d.review || d.reviewed.target != alternate || !strings.Contains(d.summary, name) || !strings.Contains(d.summary, alternate) {
		t.Fatal(d.summary)
	}
}

func TestReminderRecipientMouse(t *testing.T) {
	a := reminderScene(t)
	a.jobs = nil
	p := a.reminders
	p.reading = false
	a.reminderAction('n')
	d := p.draft
	var oldArrow tui.Rect
	open := func() {
		t.Helper()
		drawReminders(a, 36, 15)
		r := d.hits.Fields[1]
		oldArrow = tui.NewRect(r.Right()-1, r.Y, 1, 1)
		clickAt(a, tui.NewRect(r.X+2, r.Y, 1, 1))
		if a.menu == nil || d.state.Focus.Index != 1 {
			t.Fatal("click on the recipient label must open the picker")
		}
		drawReminders(a, 36, 15)
	}
	open()
	clickAt(a, tui.NewRect(0, 0, 1, 1))
	if a.menu != nil || !p.editing() || d.pending.target != "*" {
		t.Fatal("outside press leaked to the draft")
	}
	clickAt(a, oldArrow)
	if d.pending.target != "*" {
		t.Fatal("hidden arrow stayed live before the form repainted")
	}
	open()
	members := p.team.members
	p.team.members = nil
	pressKey(a, tui.KeyDown, 0)
	pressKey(a, tui.KeyEnter, 0)
	if d.pending.target != "*" || !strings.Contains(d.problem, "unavailable") {
		t.Fatal("stale picker accepted a removed recipient")
	}
	p.team.members = members
	open()
	a.paste("worker")
	if got := drawReminders(a, 36, 15); !strings.Contains(got, "22222222") {
		t.Error(got)
	}
	clickAt(a, a.menu.surface.state.frame.List.Geometry[0].Visible)
	if a.menu != nil || d.pending.target != sceneMember {
		t.Fatal("filtered click missed the agent")
	}
	p.team.members = nil
	open()
	if got := drawReminders(a, 36, 15); !strings.Contains(got, "› Unavailable") || strings.Contains(got, "› Whole team") {
		t.Fatal(got)
	}
	pressKey(a, tui.KeyEnter, 0)
	if d.pending.target != sceneMember || a.menu == nil {
		t.Fatal("missing agent silently became a whole-team selection")
	}
	if got := drawReminders(a, 36, 15); !strings.Contains(got, "Choose another recipient") {
		t.Fatal(got)
	}
	pressKey(a, tui.KeyDown, 0)
	pressKey(a, tui.KeyEnter, 0)
	if a.menu != nil || d.pending.target != "*" || !p.editing() {
		t.Fatal("could not explicitly choose the whole team")
	}
}

func TestReminderUnavailableRecipientArrows(t *testing.T) {
	for _, mouse := range []bool{false, true} {
		for _, key := range []tui.KeyCodeKind{tui.KeyLeft, tui.KeyRight} {
			a := reminderScene(t)
			reminderRun(t, a, fakeTMT(t, `echo '{"items":[]}'`))
			a.reminderAction('n')
			d := a.reminders.draft
			d.pending.target = sceneMember
			d.state.Focus = tui.Focus{Kind: tui.FocusField, Index: 1}
			a.reminders.team.members = nil
			if got := drawReminders(a, 36, 15); !strings.Contains(got, "Unavailable") {
				t.Errorf("missing recipient looks live:\n%s", got)
			}
			if mouse {
				r := d.hits.Fields[1]
				x := r.X
				if key == tui.KeyRight {
					x = r.Right() - 1
				}
				clickAt(a, tui.NewRect(x, r.Y, 1, 1))
			} else {
				pressKey(a, key, 0)
			}
			if a.menu == nil || a.menu.entries[a.menu.selected].id != sceneMember || d.pending.target != sceneMember {
				t.Errorf("mouse %v, arrow %v changed missing recipient to %q", mouse, key, d.pending.target)
				continue
			}
			pressKey(a, tui.KeyEsc, 0)
			if a.menu != nil || d.pending.target != sceneMember || !a.reminders.editing() || len(a.jobs) != 0 {
				t.Fatal("leaving the picker changed the draft or submitted work")
			}
		}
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
	p.notice = "Saved Release handoff"
	if got := drawReminders(a, 60, 18); !strings.Contains(got, "Saved Release handoff") || !strings.Contains(got, "PgUp/PgDn") {
		t.Fatal(got)
	}
	pressKey(a, tui.KeyPageDown, 0)
	if got := drawReminders(a, 120, 48); strings.Contains(got, "PgUp") || !strings.Contains(got, "Revision 42") || p.detail.Offset() != 0 {
		t.Fatal(got)
	}
}

func TestReminderRefreshActions(t *testing.T) {
	old := reminderRule{id: "timer", name: "Daily", revision: 2, enabled: true, target: "*", cron: "0 9 * * *", zone: "UTC", prompt: "Original"}
	current := old
	current.revision++
	current.name = "New title"
	current.zone = "Asia/Taipei"
	current.prompt = "Other message"
	d := newReminderDraft(reminderTeam{}, old, 'e')
	d.pending.cron = "0 8 * * *"
	got := d.proposal(current)
	want := current
	want.cron = d.pending.cron
	if got != want {
		t.Fatalf("unrelated fields changed: %+v", got)
	}
	for _, action := range []rune{'x', ' '} {
		a := reminderScene(t)
		a.jobs = nil
		p := a.reminders
		p.reading = false
		p.replace([]reminderRule{old}, 0)
		a.reminderAction(action)
		d := p.draft
		a.paste("Review change")
		pressKey(a, tui.KeyEsc, 0)
		current.enabled = false
		p.replace([]reminderRule{current}, 0)
		a.reminderAction('d')
		drawReminders(a, 84, 24)
		pressKey(a, tui.KeyEnter, 0)
		if action == ' ' {
			if len(a.jobs) != 0 || d.review || !strings.Contains(d.problem, "Already changed") {
				t.Fatal("redundant toggle was offered")
			}
			continue
		}
		reminderRun(t, a, fakeTMT(t, "exit 2"))
		if !d.review || d.reviewed != current || !strings.Contains(d.summary, current.prompt) || !strings.Contains(d.summary, "Permanent") || !strings.Contains(d.summary, "Rule ID  timer") || !strings.Contains(d.summary, "revision 3") {
			t.Fatal(d.summary)
		}
		drawReminders(a, 84, 24)
		pressKey(a, tui.KeyEnter, 0)
		if d.review || len(a.jobs) != 0 {
			t.Fatal("delete must default to Back")
		}
	}
}

func TestReminderShortForm(t *testing.T) {
	a := reminderScene(t)
	reminderRun(t, a, fakeTMT(t, `echo '{"items":[]}'`))
	a.reminderAction('n')
	d := a.reminders.draft
	draw := func() string { return drawReminders(a, 60, 14) }
	check := func(i int) {
		t.Helper()
		got := draw()
		if d.state.Focus != (tui.Focus{Kind: tui.FocusField, Index: i}) || len(d.hits.Fields) != len(d.fields) || d.hits.Fields[i].IsEmpty() || !strings.Contains(got, d.labels[i]) {
			t.Fatalf("missing field %d at %+v\n%s", i, d.state.Focus, got)
		}
	}
	check(0)
	if got := draw(); !strings.Contains(got, "of 8") {
		t.Fatal(got)
	}
	a.paste("Daily handoff")
	pressKey(a, tui.KeyEnter, 0)
	check(5)
	if d.problem != "Message is required." || len(a.jobs) != 0 {
		t.Fatal(d.problem)
	}
	a.paste("Review\nOpen questions")
	if got := draw(); !strings.Contains(got, "↑ Open questions") {
		t.Fatal(got)
	}
	pressKey(a, tui.KeyUp, 0)
	if got := draw(); !strings.Contains(got, "↓ Review") {
		t.Fatal(got)
	}
	pressKey(a, tui.KeyEnter, 0)
	check(7)
	if !d.hits.Fields[0].IsEmpty() || !strings.Contains(draw(), "Reason is required.") {
		t.Fatal(draw())
	}
	a.paste("Daily check")
	pressKey(a, tui.KeyBackTab, 0)
	check(6)
	mouse := func(kind tui.MouseEventKind, i int) {
		t.Helper()
		r := d.hits.Fields[i]
		a.mouse(tui.MouseEvent{Kind: kind, Button: tui.MouseLeft, Column: r.X + 2, Row: r.Y})
	}
	mouse(tui.MouseDown, 6)
	if d.pending.enabled {
		t.Fatal("click on scrolled Enabled field missed")
	}
	mouse(tui.MouseScrollUp, 6)
	check(5)
	for range 3 {
		pressKey(a, tui.KeyBackTab, 0)
	}
	check(2)
	pressKey(a, tui.KeyRight, 0)
	check(2)
	if got := draw(); !strings.Contains(got, "After compaction") || strings.Contains(got, "Schedule") {
		t.Fatal(got)
	}
	pressKey(a, tui.KeyLeft, 0)
	check(2)
	if got := drawReminders(a, 92, 30); !strings.Contains(got, "Weekdays 09:00") || !strings.Contains(got, "Open questions") || strings.Contains(got, "of 8") {
		t.Fatal(got)
	}
	check(2)
	pressKey(a, tui.KeyEnter, 0)
	reminderRun(t, a, fakeTMT(t, "exit 2"))
	if got := draw(); !d.review || !strings.Contains(got, "Review reminder") || !strings.Contains(got, "PgUp") {
		t.Fatal(got)
	}
	pressKey(a, tui.KeyRight, 0)
	drawReminders(a, 15, 12)
	pressKey(a, tui.KeyEnter, 0)
	if !d.review || len(a.jobs) != 0 {
		t.Fatal("hidden review submitted")
	}
	pressKey(a, tui.KeyEsc, 0)
	check(2)
	if d.review || d.reason() != "Daily check" || d.editors[5].String() != "Review\nOpen questions" || d.pending.enabled {
		t.Fatal("Back lost edits")
	}
}

func TestReminderUnusableForm(t *testing.T) {
	a := reminderScene(t)
	reminderRun(t, a, fakeTMT(t, `echo '{"items":[]}'`))
	a.reminderAction('n')
	d := a.reminders.draft
	drawReminders(a, 84, 24)
	a.paste("Keep")
	pressKey(a, tui.KeyEsc, 0)
	drawReminders(a, 15, 14)
	a.reminderAction('d')
	a.paste("hidden before first draw")
	for _, size := range [][2]uint16{{15, 14}, {60, 8}, {1, 1}} {
		drawReminders(a, size[0], size[1])
		a.paste("hidden")
		a.key(plainKey(tui.CharKey('x')))
		pressKey(a, tui.KeyEnter, 0)
		if d.editors[0].String() != "Keep" || len(a.jobs) != 0 || d.problem != "" {
			t.Fatalf("invisible edit at %v: %s", size, d.editors[0].String())
		}
	}
	pressKey(a, tui.KeyEsc, 0)
	if d.shown || a.reminderDraft != d {
		t.Fatal("Esc did not park draft")
	}
}

func TestReminderOneRowForm(t *testing.T) {
	a := reminderScene(t)
	reminderRun(t, a, fakeTMT(t, `echo '{"items":[]}'`))
	a.reminderAction('n')
	d := a.reminders.draft
	for i, label := range d.labels {
		got := drawReminders(a, 60, 9)
		if d.state.Focus.Index != i || !strings.Contains(got, label) || len(d.hits.Fields) != len(d.fields) || d.hits.Fields[i].Height != 1 {
			t.Fatalf("missing %s\n%s", label, got)
		}
		pressKey(a, tui.KeyTab, 0)
	}
	drawReminders(a, 60, 9)
	pressKey(a, tui.KeyEnter, 0)
	if got := drawReminders(a, 60, 9); !strings.Contains(got, "Name is required.") || d.hits.Fields[0].IsEmpty() || len(a.jobs) != 0 {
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
	if got := draw(); !strings.Contains(got, "No reminders") || !strings.Contains(got, "CLI") || !strings.Contains(got, "+ New") || strings.Contains(got, "Team ›") {
		t.Fatal(got)
	}
	p.notice = "Saved an earlier change"
	press := func(k rune) { a.key(plainKey(tui.CharKey(k))) }
	press('r')
	reminderRun(t, a, fakeTMT(t, `echo '{"error":{"code":"UNAVAILABLE","message":"Could not read the reminder list. The team is unavailable."}}'; exit 1`))
	got := draw()
	if !strings.Contains(got, "unavailable.") || !strings.Contains(got, "Refresh") || strings.Contains(got, "+ New") || strings.Contains(got, "Saved") {
		t.Fatal(got)
	}
	press('n')
	if p.editing() || len(a.jobs) != 0 {
		t.Fatal("edit admitted on read failure")
	}
	for _, hit := range p.hits {
		if hit.key == 'r' {
			a.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: hit.area.X, Row: hit.area.Y})
		}
	}
	reminderRun(t, a, fakeTMT(t, `echo '{"items":[]}'`))
	if got := draw(); !strings.Contains(got, "No reminders") || !strings.Contains(got, "+ New") || strings.Contains(got, "unavailable") || strings.Contains(got, "CLI") {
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
	if p.selected != "b" || p.editing() {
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
	for _, part := range []string{"Home", "End", "Esc", "PgUp", "Ctrl+N", "Ctrl+Home", "Ctrl+End", "is:off", "⏎ / e"} {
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
	if p.editing() {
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

func TestReminderCompactStrip(t *testing.T) {
	for index, title := range []string{"Agents", "Activity", "Flow"} {
		page := '1' + rune(index)
		a := sceneBoard(t, boardLooks()[0].look)
		a.snapshot().Preferences.LiveBoardOff = false
		a.key(plainKey(tui.CharKey(page)))
		for _, width := range []uint16{36, 26, 54, 80} {
			frame := drawReminders(a, width, 15)
			strip := strings.Split(frame, "\n")[1]
			if !strings.Contains(strip, title) ||
				width >= 36 && !strings.Contains(strip, "Reminders") {
				t.Errorf("%c at %d: %s", page, width, strip)
			}
			var target tui.Rect
			for _, hit := range a.tabHits {
				if hit.tab == 4 {
					target = hit.area
				}
			}
			if target.IsEmpty() || target.Right() > width || !strings.Contains(strip, "5") {
				t.Errorf("missing Reminders target at %d: %s", width, strip)
				continue
			}
			clickAt(a, target)
			if a.reminders == nil || a.flow.open {
				t.Fatal("click did not switch to Reminders")
			}
			active := strings.Split(drawReminders(a, width, 15), "\n")[1]
			if !strings.Contains(active, "5  Reminders") {
				t.Errorf("active tab at %d: %s", width, active)
			}
			a.key(plainKey(tui.CharKey(page)))
		}
	}
}

func TestReminderCompactBoundKey(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	a.snapshot().Preferences.LiveBoardOff = false
	keys := WorkspaceKeys{Bindings: a.bindings(), Sources: map[string]string{"5": "section"}}
	keys.Bindings["5"] = mustParseAction("help")
	a.snapshot().Sections = map[OpsTarget]map[OpsKeyScope]WorkspaceKeys{*a.workspace.Selected: {a.scope(): keys}}
	strip := strings.Split(drawReminders(a, 26, 12), "\n")[1]
	if strings.Contains(strip, "5") || !strings.Contains(strip, "Reminders") {
		t.Fatal(strip)
	}
	a.key(plainKey(tui.CharKey('5')))
	if a.help == nil || a.reminders != nil {
		t.Fatal("custom key should still open help")
	}
	pressKey(a, tui.KeyEsc, 0)
	drawReminders(a, 26, 12)
	for _, hit := range a.tabHits {
		if hit.tab == 4 {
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
		if !strings.Contains(parts[1], "Reminders") || !strings.Contains(got, "PgUp") || !strings.Contains(got, "▌  Last") || !strings.Contains(got, "▾ worker") {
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

func TestReminderMissingDraftTeam(t *testing.T) {
	a := reminderScene(t)
	core := fakeTMT(t, `echo '{"items":[]}'`)
	reminderRun(t, a, core)
	p := a.reminders
	squads := a.snapshot().Roster.Squads
	other := squads[0]
	other.RoomID = "another"
	other.Name = "Another squad"
	a.reminderAction('n')
	d := p.draft
	drawReminders(a, 84, 24)
	a.paste("Team review")
	pressKey(a, tui.KeyEsc, 0)
	a.snapshot().Roster.Squads = []OpsSquad{other}
	a.reminderAction('r')
	got := drawReminders(a, 40, 14)
	if !strings.Contains(got, "Original squad unavailable") || p.team.room != "" || len(a.jobs) != 0 || !strings.Contains(got, "Resume draft") {
		t.Fatal(got)
	}
	a.reminderAction('d')
	drawReminders(a, 60, 18)
	if d.editors[0].String() != "Team review" || !d.shown {
		t.Fatal("missing squad lost draft")
	}
	pressKey(a, tui.KeyEsc, 0)
	a.snapshot().Roster.Squads = append(a.snapshot().Roster.Squads, squads...)
	a.reminderAction('r')
	reminderRun(t, a, core)
	if p.team.room != d.room || !p.multiple || p.draft != d || p.problem != "" {
		t.Fatal("draft did not recover on its own team")
	}
	a.reminderAction(']')
	if len(a.jobs) != 0 || p.team.room != d.room {
		t.Fatal("team switch admitted with parked draft")
	}
	a.reminderAction('d')
	drawReminders(a, 60, 18)
	pressKey(a, tui.KeyBackTab, 0)
	pressKey(a, tui.KeyEnter, 0)
	if p.draft != nil {
		t.Fatal("discard did not release draft")
	}
	drawReminders(a, 100, 24)
	for _, h := range p.hits {
		if h.key == ']' {
			a.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: h.area.X, Row: h.area.Y})
		}
	}
	reminderRun(t, a, core)
	if p.team.room != other.RoomID {
		t.Fatal("team button did not switch rooms")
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
				click(p.snapshots)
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
			if a.reminders != p || p.editing() {
				t.Fatal("shell action changed tab or draft")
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
	if got := drawReminders(a, 40, 16); !strings.Contains(got, "No reminders") || !strings.Contains(got, "+ New") {
		t.Fatal(got)
	}
}

func TestReminderDiscardMissingTeam(t *testing.T) {
	a := reminderScene(t)
	core := fakeTMT(t, `echo '{"items":[]}'`)
	reminderRun(t, a, core)
	a.reminderAction('n')
	drawReminders(a, 60, 16)
	pressKey(a, tui.KeyEsc, 0)
	a.snapshot().Roster.Squads[0].RoomID = "replacement"
	a.reminderAction('r')
	a.reminderAction('d')
	drawReminders(a, 60, 16)
	pressKey(a, tui.KeyBackTab, 0)
	pressKey(a, tui.KeyEnter, 0)
	reminderRun(t, a, core)
	if got := drawReminders(a, 60, 16); a.reminders.team.room != "replacement" || a.reminderDraft != nil || !strings.Contains(got, "No reminders") || strings.Contains(got, "Draft kept") {
		t.Fatal(got)
	}
}
