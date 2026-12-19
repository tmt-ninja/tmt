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
	key(tui.KeyTab)
	key(tui.KeyTab)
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
	d.choice(a.reminders.team, 2, 1)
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
