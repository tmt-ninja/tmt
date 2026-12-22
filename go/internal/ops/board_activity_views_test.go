package ops

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestRankingsColumnsAndWindowChip(t *testing.T) {
	for _, theme := range boardLooks() {
		a := liveScene(t, "live-activity", theme.look)
		a.key(plainKey(tui.CharKey('4')))
		draw := func(w, h uint16) []string {
			b := tui.EmptyBuffer(tui.NewRect(0, 0, w, h))
			a.renderFrame(b)
			return frameText(b)
		}
		wide := strings.Join(draw(120, 30), "\n")
		if !strings.Contains(wide, "│ ── Agents") || !strings.Contains(wide, "TEAM %") || !strings.Contains(wide, "100.0%") {
			t.Fatal(theme.name, wide)
		}
		narrow := draw(80, 24)
		if text := strings.Join(narrow, "\n"); strings.Contains(text, "│") || !strings.Contains(text, "── Agents") || !strings.Contains(text, "~ lower bound") {
			t.Fatal(theme.name, text)
		}
		clickBoardLabel(t, a, narrow, "60s ▾")
		if !a.modalOpen() {
			t.Fatal(theme.name, "window chip did not open the range menu")
		}
		pressKey(a, tui.KeyEsc, 0)
		if a.modalOpen() || a.rankings == nil {
			t.Fatal(theme.name, "Esc did not return to Rankings")
		}
		for _, size := range [][2]uint16{{1, 1}, {16, 6}, {40, 14}, {110, 24}, {160, 36}} {
			draw(size[0], size[1])
		}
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

func TestRankingsFrames(t *testing.T) {
	for _, size := range append([][2]uint16{{60, 24}}, viewSizes...) {
		a := liveScene(t, "live-activity", boardLooks()[0].look)
		a.snapshot().Roster.Members[sceneMember].Name = longCJKName
		a.key(plainKey(tui.CharKey('4')))
		got := viewFrame(a, size[0], size[1])
		// Partial coverage keeps its mark and explanation; the long name clips.
		for _, want := range []string{"partial", "~21", "~ lower bound", "審查員", "PROVIDER", "12×5s"} {
			if !strings.Contains(got, want) {
				t.Errorf("%v: missing %q\n%s", size, want, got)
			}
		}
		if strings.Contains(got, "checklist") {
			t.Errorf("%v: long name was not clipped\n%s", size, got)
		}
		a.key(plainKey(tui.CharKey('W')))
		if got = viewFrame(a, size[0], size[1]); strings.Contains(got, "12×5s") {
			t.Errorf("%v: trend heading ignored the window\n%s", size, got)
		}
	}
}

func TestRankingsHeadingsYieldToRows(t *testing.T) {
	a := liveScene(t, "live-activity", boardLooks()[0].look)
	a.key(plainKey(tui.CharKey('4')))
	got := viewFrame(a, 80, 10)
	if strings.Contains(got, "PROVIDER") || !strings.Contains(got, "  1 Codex") || !strings.Contains(got, "  1 worker") {
		t.Fatal(got)
	}
}

func TestRankingsEmptyFrames(t *testing.T) {
	for _, size := range viewSizes {
		a := liveScene(t, "live-activity", boardLooks()[0].look)
		a.history.meter, a.limits = nil, nil
		a.snapshot().Roster.Members = map[string]*OpsMember{}
		a.key(plainKey(tui.CharKey('4')))
		got := viewFrame(a, size[0], size[1])
		if strings.Count(got, "Waiting for token data") != 2 || strings.Contains(got, "PROVIDER") || strings.Contains(got, "lower bound") {
			t.Errorf("%v\n%s", size, got)
		}
	}
}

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
