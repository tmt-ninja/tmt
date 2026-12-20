package ops

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestOtherRulesReadOnly(t *testing.T) {
	a := reminderScene(t)
	p := a.reminders
	room := p.team.room
	core := fakeTMT(t, `body=$(cat)
 case "$body" in
 *'"operation":"digest.rules.list"'*) echo '{"items":[{"id":"watch","trigger":{"kind":"hook","matcher":"polling"},"mode":"observe","enabled":true,"revision":1,"output":{"message":"private"}},{"id":"timer","name":"Daily review","trigger":{"kind":"timer"},"mode":"enforce","enabled":false,"revision":2,"check":{"body":"private"}},{"id":"pattern","trigger":{"kind":"hook","pattern":"private"}}]}' ;;
 *'"operation":"digest.rules.counts"'*'"teamId":"`+room+`"'*) echo '{"teamId":"`+room+`","fromMs":60000,"throughMs":86460000,"items":[{"id":"timer","kind":"timer","revision":2,"matches":null,"matchingSeats":null,"lastRunMs":120000,"run":5,"queued":0,"skipped":4},{"id":"watch","kind":"hook","revision":1,"matches":12,"matchingSeats":3,"lastRunMs":null,"run":null,"queued":null,"skipped":null}]}' ;;
 *) exit 2 ;;
 esac`)
	reminderRun(t, a, core)
	if len(p.rules) != 0 || p.hidden != 1 || len(p.other.rows) != 2 || p.other.missing {
		t.Fatalf("unexpected inventory %+v", p)
	}
	if frame := drawReminders(a, 64, 19); !strings.Contains(frame, "Other rules") || !strings.Contains(frame, "No reminders") {
		t.Fatal(frame)
	}
	for _, hit := range p.hits {
		if hit.key == 'o' {
			clickAt(a, hit.area)
			break
		}
	}
	wide := drawReminders(a, 132, 30)
	for _, want := range []string{"Other rules", "12 matches", "3 matching seats", "5 run", "0 queued", "4 skipped", "Observe", "Enforce", "Off", "01 Jan 1970 00:02"} {
		if !strings.Contains(wide, want) {
			t.Fatalf("missing %s\n%s", want, wide)
		}
	}
	for _, bad := range []string{"private", "Delete", "Disable", "Edit", "savings", "woke", "blocks"} {
		if strings.Contains(wide, bad) {
			t.Fatal(wide)
		}
	}
	for _, hit := range p.hits {
		if hit.id == "timer" {
			clickAt(a, hit.area)
			break
		}
	}
	if p.other.selected != "timer" {
		t.Fatal("timer click")
	}
	for _, size := range [][2]uint16{{36, 15}, {26, 12}, {80, 24}, {1, 1}, {120, 30}} {
		got := drawReminders(a, size[0], size[1])
		if size[0] >= 26 && !strings.Contains(got, "▌ Daily review") {
			t.Fatal(got)
		}
	}
	pressKey(a, tui.KeyHome, 0)
	drawReminders(a, 36, 15)
	a.mouse(tui.MouseEvent{Kind: tui.MouseScrollDown, Column: p.list.X, Row: p.list.Y})
	if p.other.selected != "timer" {
		t.Fatal("wheel did not select timer")
	}
	if s := drawReminders(a, 36, 15); !strings.Contains(s, "5 run   0 queued   4 skipped") || !strings.Contains(s, "00:02 UTC") || !strings.Contains(s, "Woke       —") {
		t.Fatal(s)
	}
	p.other.rows[1].title = "Daily review " + strings.Repeat("handoff ", 8) + "final"
	drawReminders(a, 26, 12)
	pressKey(a, tui.KeyPageDown, 0)
	if p.other.detail.Offset() == 0 {
		t.Fatal("narrow details did not scroll")
	}
	if s := drawReminders(a, 120, 30); !strings.Contains(s, "final") {
		t.Fatal(s)
	}
	pressKey(a, tui.KeyEsc, 0)
	if p.other.open || a.reminders != p {
		t.Fatal("lost reminders")
	}
	p.replace([]reminderRule{{id: "alarm", name: "Editable", target: "*", compact: true, prompt: strings.Repeat("text\n", 14)}}, p.hidden)
	drawReminders(a, 36, 15)
	pressKey(a, tui.KeyPageDown, 0)
	offset := p.detail.Offset()
	a.reminderAction('o')
	for _, k := range "nex d/" {
		a.key(plainKey(tui.CharKey(k)))
	}
	pressKey(a, tui.KeyEnter, 0)
	if !p.other.open || p.draft != nil || a.menu != nil || len(a.jobs) != 0 {
		t.Fatal("write or editable action admitted")
	}
	a.reminderAction('?')
	if frame := drawReminders(a, 100, 30); !strings.Contains(frame, "Other rules") || !strings.Contains(frame, "matching seats") {
		t.Fatal(frame)
	}
	pressKey(a, tui.KeyEsc, 0)
	pressKey(a, tui.KeyEsc, 0)
	if p.selected != "alarm" || p.detail.Offset() != offset || offset == 0 || p.other.open {
		t.Fatal("reminder context lost")
	}
	a.reminderAction('n')
	drawReminders(a, 64, 20)
	a.paste("Draft")
	pressKey(a, tui.KeyEsc, 0)
	draft := p.draft
	a.reminderAction('o')
	a.reminderAction('d')
	a.reminderAction(']')
	if draft == nil || p.draft != draft || p.editing() || len(a.jobs) != 0 {
		t.Fatal("parked draft lost or opened")
	}
	a.reminderAction('o')
	a.reminderAction('d')
	if !p.editing() || draft.editors[0].String() != "Draft" {
		t.Fatal("draft not restored")
	}
}

func TestOtherRulesCountsFailClosed(t *testing.T) {
	hook := Obj("id", "poll", "revision", Num(2), "kind", "hook", "matches", Num(6), "matchingSeats", Num(2), "lastRunMs", nil, "run", nil, "queued", nil, "skipped", nil)
	row := otherRule{id: "poll", revision: 2, kind: "hook", matches: "—", seats: "—"}
	for _, bad := range []*Object{hook.Clone().Set("revision", Num(1)), hook.Clone().Set("matchingSeats", Num(1)), hook.Clone().Set("matches", nil), hook.Clone().Set("kind", "timer")} {
		rows := []otherRule{row}
		doc := Obj("teamId", "atlas", "fromMs", Num(1), "throughMs", Num(86400001), "items", []any{bad})
		if joinOtherCounts(rows, "atlas", doc) || rows[0] != row {
			t.Fatal("bad response admitted")
		}
		doc.Set("items", []any{hook})
		if joinOtherCounts(rows, "harbor", doc) || rows[0] != row {
			t.Fatal("cross-team response admitted")
		}
	}
}

func TestOtherRulesTeamRefresh(t *testing.T) {
	a := reminderScene(t)
	p := a.reminders
	a.snapshot().Roster.Squads = append(a.snapshot().Roster.Squads, OpsSquad{Name: "harbor", RoomID: "other"})
	core := fakeTMT(t, `case "$(cat)" in
 *digest.rules.list*) echo '{"items":[{"id":"watch","trigger":{"kind":"hook","matcher":"polling"},"mode":"observe","enabled":true,"revision":1}]}' ;;
 *) exit 1 ;;
 esac`)
	reminderRun(t, a, core)
	a.reminderAction('o')
	if frame := drawReminders(a, 80, 24); !strings.Contains(frame, "Counts unavailable") || !strings.Contains(frame, "watch") || !strings.Contains(frame, "— matches") {
		t.Fatal(frame)
	}
	a.reminderAction('r')
	reminderRun(t, a, core)
	a.reminderAction(']')
	if !p.reading || p.team.room != "other" || len(p.other.rows) != 0 {
		t.Fatal("previous team leaked")
	}
	reminderRun(t, a, fakeTMT(t, `echo '{"items":[]}'`))
	if got := drawReminders(a, 64, 20); !strings.Contains(got, "harbor") || !strings.Contains(got, "No hooks or timers") || strings.Contains(got, "watch") {
		t.Fatal(got)
	}
	a.reminderAction('r')
	a.reminders = &reminderBoard{}
	reminderRun(t, a, core)
	if len(a.reminders.other.rows) > 0 {
		t.Fatal("late response replaced new board")
	}
}
