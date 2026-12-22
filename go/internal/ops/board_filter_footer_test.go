package ops

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

var footerSizes = [][2]uint16{{40, 20}, {80, 24}, {120, 40}}

func lastRow(screen string) string {
	rows := strings.Split(screen, "\n")
	return rows[len(rows)-1]
}

// The Agents filter stays shared with Activity, so its text and caret must
// show there too, for as long as typing or Esc can change it (#8702).
func TestSharedFilterStaysVisible(t *testing.T) {
	for _, size := range footerSizes {
		a := dispatchScene(t, boardLooks()[0].look)
		a.tab = TabAgents
		draw := func() string { return screenOf(a, size[0], size[1]) }
		draw()
		typeText(a, "/run")
		clickActivity := func() {
			t.Helper()
			draw()
			for _, hit := range a.tabHits {
				if hit.tab == 1 {
					clickAt(a, hit.area)
					return
				}
			}
			t.Fatalf("no Activity tab at %v", size)
		}
		clickActivity()
		typeText(a, "ner")
		if got := draw(); a.tab != TabActivity || a.workspace.Query != "runner" || !strings.Contains(got, "runner▏") {
			t.Fatalf("typing is hidden at %v: %q\n%s", size, a.workspace.Query, got)
		}
		pressKey(a, tui.KeyEnter, 0)
		for _, section := range orchSectionOrder {
			a.orch.section = section
			if got := lastRow(draw()); a.searching || !strings.Contains(got, "runner") || !strings.Contains(got, "Esc") {
				t.Fatalf("section %d hides the applied filter at %v: %q", section, size, got)
			}
		}
		a.orch.section = sectionAgents
		draw()
		clickAt(a, a.searchHit)
		if draw(); !a.searching {
			t.Fatalf("the field takes no click at %v", size)
		}
		pressKey(a, tui.KeyEsc, 0)
		if got := draw(); a.workspace.Query != "" || strings.Contains(lastRow(got), "runner") {
			t.Fatalf("Esc kept the filter at %v: %q", size, a.workspace.Query)
		}

		// The keyboard path starts on Activity itself.
		typeText(a, "/zz")
		if got := draw(); a.workspace.Query != "zz" || !strings.Contains(lastRow(got), "zz▏") {
			t.Fatalf("keyboard filter is hidden at %v:\n%s", size, got)
		}
	}
}

// Flow has no filter: opening it ends typing and keeps the applied text.
func TestFlowEndsFilterTyping(t *testing.T) {
	a := liveScene(t, "live-activity", boardLooks()[0].look)
	a.tab = TabAgents
	screenOf(a, 120, 40)
	typeText(a, "/run")
	screenOf(a, 120, 40)
	for _, hit := range a.tabHits {
		if hit.tab == 2 {
			clickAt(a, hit.area)
		}
	}
	typeText(a, "x")
	if !a.flow.open || a.searching || a.workspace.Query != "run" {
		t.Fatalf("flow=%v searching=%v query=%q", a.flow.open, a.searching, a.workspace.Query)
	}
}

// The way back is the last hint a narrow footer gives up (#8707).
func TestFitHintsKeepsTheWayBack(t *testing.T) {
	core := []keyHint{{"↑↓", "choose"}, {"r", "refresh"}}
	for _, tail := range [][]keyHint{
		{{"?", "help"}, {"Esc", "back"}},
		{{"Esc", "back"}, {"?", "help"}},
		{{"?", "help"}, {"Esc", "back"}, {"q", "quit"}},
	} {
		for width := clistyle.DisplayWidth(hintText([]keyHint{{"Esc", "back"}})); width < 60; width++ {
			got := hintText(fitHints(core, tail, width))
			if !strings.Contains(got, "Esc") || clistyle.DisplayWidth(got) > width {
				t.Fatalf("%v at %d = %q", tail, width, got)
			}
		}
	}
}

func TestCompactFootersKeepTheWayBack(t *testing.T) {
	look := boardLooks()[0].look
	scenes := map[string]func() *boardApp{
		"help": func() *boardApp {
			a := sceneBoard(t, look)
			a.key(plainKey(tui.CharKey('?')))
			return a
		},
		"flow": func() *boardApp { return liveScene(t, "live-flow", look) },
		"checklist": func() *boardApp {
			a, _ := notesReadWith(t, look, []ChecklistItemView{notesLink(1), notesTodo(2)})
			a.tab = TabActivity
			a.openNotes()
			return a
		},
	}
	for name, open := range scenes {
		for _, size := range footerSizes {
			if got := screenOf(open(), size[0], size[1]); !strings.Contains(got, "Esc") {
				t.Errorf("%s at %v names no way back:\n%s", name, size, got)
			}
		}
	}
}

// Every Activity place is there, in order, from the first frame (#8705).
func TestActivityPlacesHoldWhileDataLoads(t *testing.T) {
	look := boardLooks()[0].look
	for _, size := range footerSizes {
		places := func(fixture string, unavailable bool) (names []string) {
			a := orchFixtureCase(t, fixture, look)
			a.tab = TabActivity
			if s := a.orch.snapshot(); s != nil {
				s.jobs.unavailable = unavailable
			}
			screenOf(a, size[0], size[1])
			for _, page := range a.activityFocusable() {
				names = append(names, page.title)
			}
			return names
		}
		want := places("orchestration-plans", false)
		for _, got := range [][]string{places("orchestration-loading", false), places("orchestration-plans", true)} {
			if strings.Join(got, " ") != strings.Join(want, " ") {
				t.Fatalf("places moved at %v: %v, then %v", size, got, want)
			}
		}
	}
}

// Long names give way to each other, never to the count (#8706).
func TestFlowRouteKeepsBothNamesAndCount(t *testing.T) {
	for _, pair := range [][2]string{
		{"infrastructure-release-coordinator", "documentation-translation-reviewer"},
		{"基礎設施發布協調負責人員", "文件翻譯審查負責人員名稱"},
		{"ada", "documentation-translation-reviewer"},
	} {
		for _, width := range []int{12, 21, 33, 60, 90} {
			from, to := fitPair(pair[0], pair[1], width)
			if from == "" || to == "" || clistyle.DisplayWidth(from)+clistyle.DisplayWidth(to) > width {
				t.Fatalf("fitPair(%q, %d) = %q, %q", pair, width, from, to)
			}
			for i, got := range []string{from, to} {
				if got != pair[i] && !strings.HasSuffix(got, "…") {
					t.Fatalf("%q was cut without a mark: %q", pair[i], got)
				}
			}
		}
		for _, size := range footerSizes {
			a := liveScene(t, "live-flow", boardLooks()[0].look)
			for i, id := range []string{"core", "infra"} {
				a.snapshot().Roster.Members[id] = &OpsMember{ID: id, Name: pair[i]}
			}
			data, err := newExchangeTraffic(0, meteredNow, []trafficFlow{{ptr("core"), ptr("infra"), 32}})
			if err != nil {
				t.Fatal(err)
			}
			a.flow.apply(data, meteredNow)
			found := false
			got := screenOf(a, size[0], size[1])
			for _, row := range strings.Split(strings.ReplaceAll(got, "\x00", ""), "\n") {
				_, to, ok := strings.Cut(row, " → ")
				found = found || ok && strings.Contains(to, "32")
			}
			if size[0] == 40 && !found {
				t.Fatalf("%v loses a name or the count at %v:\n%s", pair, size, got)
			}
			for _, hit := range a.flow.members {
				if hit.area.Right() > size[0] {
					t.Fatalf("name hit leaves the screen: %v", hit.area)
				}
			}
		}
	}
}
