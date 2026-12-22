package ops

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The Rankings page is gone and 4 is free. Its tab, its link beside the usage
// panel and its Go to entry are gone with it; 5 still opens Reminders.
func TestRankingsPageIsGone(t *testing.T) {
	for _, size := range append([][2]uint16{{40, 20}}, viewSizes...) {
		for _, scene := range []string{"live-activity", "live-providers"} {
			a := liveScene(t, scene, boardLooks()[0].look)
			before := viewFrame(a, size[0], size[1])
			if strings.Contains(before, "Rank") {
				t.Errorf("%s %v\n%s", scene, size, before)
			}
			a.key(plainKey(tui.CharKey('4')))
			if a.activityViewOpen() || a.modalOpen() || viewFrame(a, size[0], size[1]) != before {
				t.Errorf("%s %v: 4 changed the board", scene, size)
			}
			a.key(plainKey(tui.CharKey('5')))
			if a.reminders == nil {
				t.Errorf("%s %v: 5 did not open Reminders", scene, size)
			}
			a.key(plainKey(tui.CharKey('4')))
			if a.reminders == nil {
				t.Errorf("%s %v: 4 left Reminders", scene, size)
			}
		}
	}
	a := liveScene(t, "live-activity", boardLooks()[0].look)
	for _, section := range a.helpModel().Sections {
		for _, entry := range section.Entries {
			if entry.Keys == "4" || strings.Contains(entry.Description, "Rankings") {
				t.Errorf("Help still names it: %q %q", entry.Keys, entry.Description)
			}
		}
	}
	a.openGoTo()
	if got := viewFrame(a, 160, 60); strings.Contains(got, "Rankings") {
		t.Error("Go to still lists it")
	}
}

func TestReminderStatesAndSplit(t *testing.T) {
	a := reminderScene(t)
	p := a.reminders
	p.reading = false
	a.jobs = nil
	on := reminderRule{id: "standup", name: "Morning standup", target: "*", revision: 2, enabled: true, cron: "0 9 * * 1-5", zone: "UTC", prompt: "Report", actor: sceneMember, reason: "Align"}
	off := reminderRule{id: "notes", name: "Save notes", target: sceneMember, revision: 1, compact: true, prompt: "Write", actor: sceneMember, reason: "Keep"}
	p.replace([]reminderRule{on, off}, 0)
	for _, width := range []uint16{110, 160} {
		got := drawReminders(a, width, 36)
		for _, want := range []string{"✓ On", "○ Off", "│ ── Morning standup", "Weekdays 09:00 UTC  ·  cron", "Read only · tmt digest rules"} {
			if !strings.Contains(got, want) {
				t.Errorf("%d: missing %q\n%s", width, want, got)
			}
		}
	}
	if got := drawReminders(a, 80, 24); strings.Contains(got, "│") || strings.Index(got, "Message") > strings.Index(got, "Set by") {
		t.Fatal(got)
	}
}

const longCJKName = "審查員工作站點甲乙丙丁戊己庚辛壬癸-release-checklist"

func viewFrame(a *boardApp, w, h uint16) string {
	b := tui.EmptyBuffer(tui.NewRect(0, 0, w, h))
	a.renderFrame(b)
	return strings.Join(frameText(b), "\n")
}

var viewSizes = [][2]uint16{{80, 24}, {100, 36}, {160, 36}}

func TestReminderFrames(t *testing.T) {
	for _, size := range viewSizes {
		a := reminderScene(t)
		p := a.reminders
		p.reading = false
		a.jobs = nil
		p.replace(nil, 0)
		if got := viewFrame(a, size[0], size[1]); !strings.Contains(got, "No reminders.") || strings.Contains(got, "│") {
			t.Errorf("%v\n%s", size, got)
		}
		p.replace([]reminderRule{{id: "cjk", name: longCJKName, target: sceneMember, revision: 1, enabled: true, cron: "0 9 * * *", zone: "Asia/Taipei", prompt: "請回報今天的進度。", actor: sceneMember, reason: "對齊"}}, 0)
		// Painted lines keep a spacer cell after each wide character.
		got := strings.ReplaceAll(viewFrame(a, size[0], size[1]), " ", "")
		for _, want := range []string{"✓On", "1.審查員", "請回報", "Daily09:00", "cjk"} {
			if !strings.Contains(got, want) {
				t.Errorf("%v: missing %q\n%s", size, want, got)
			}
		}
		if split := strings.Contains(got, "│"); split != (size[0] >= reminderTwoColumns) {
			t.Errorf("%v: split=%t\n%s", size, split, got)
		}
	}
}
