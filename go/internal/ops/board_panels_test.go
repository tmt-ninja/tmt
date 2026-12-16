package ops

import (
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func panelsFixture(t *testing.T, tab OpsTab) (*boardApp, *Core, string) {
	t.Helper()
	a := sceneBoard(t, boardLooks()[0].look)
	a.selectTab(tab)
	path := sceneConfigFile(t, a)
	core := fakeTMT(t, `[ "$*" = "config show --json" ] || exit 1
printf '%s\n' '{"paths":{"global":"`+strings.TrimSuffix(path, "ops.toml")+`config.toml"}}'`)
	a.key(plainKey(tui.CharKey(',')))
	for _, entry := range a.workspaceSettingEntries() {
		a.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 160, 48)))
		if entry.label == "Panels" {
			pressKey(a, tui.KeyEnter, 0)
			break
		}
		pressKey(a, tui.KeyDown, 0)
	}
	if a.panels == nil || a.help != nil || !a.modalOpen() {
		t.Fatal("Settings did not open Panels")
	}
	return a, core, path
}

func clickPanel(t *testing.T, a *boardApp, id string) {
	t.Helper()
	b := tui.EmptyBuffer(tui.NewRect(0, 0, 160, 48))
	a.renderFrame(b)
	if !bufferContains(b, "Panels") {
		t.Fatal("missing dialog")
	}
	for _, hit := range a.panels.ui.frame.List.Geometry {
		if hit.ID == id && !hit.Visible.IsEmpty() {
			a.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: hit.Visible.X + 1, Row: hit.Visible.Y})
			return
		}
	}
	t.Fatalf("missing %s hit", id)
}

func readPanelPrefs(t *testing.T, path string) OpsPreferences {
	t.Helper()
	c, err := ReadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	prefs, err := c.WorkspacePreferences()
	if err != nil {
		t.Fatal(err)
	}
	return prefs
}

func TestPanelsPreviewAndSave(t *testing.T) {
	a, core, path := panelsFixture(t, TabAgents)
	area := tui.NewRect(0, 0, 160, 40)
	clickPanel(t, a, "digest")
	if a.overviewPanels().Shown(OverviewDigest) || !a.snapshot().Preferences.overviewPanels().Shown(OverviewDigest) {
		t.Fatal("click on current row must only preview")
	}
	a.key(plainKey(tui.CharKey(' ')))
	if !a.overviewPanels().Shown(OverviewDigest) {
		t.Fatal("space did not toggle")
	}
	clickPanel(t, a, "monitor")
	if l, _ := a.agentsBody(area); l.placement.list != nil || l.placement.conversation == nil {
		t.Fatal("preview did not hide list")
	}
	clickPanel(t, a, "conversation")
	if !strings.Contains(a.panels.notice, "keep monitor") || !a.overviewPanels().SideShown() {
		t.Fatal("last surface hidden")
	}
	pressKey(a, tui.KeyEsc, 0)
	if a.panels != nil || !a.overviewPanels().Shown(OverviewMonitor) || readPanelPrefs(t, path).OverviewPanels != nil {
		t.Fatal("cancel retained preview")
	}
	if a.help == nil {
		t.Fatal("Esc did not return to Settings")
	}
	pressKey(a, tui.KeyEnter, 0)
	if a.panels == nil {
		t.Fatal("lost Panels selection")
	}
	clickPanel(t, a, "conversation")
	pressKey(a, tui.KeyEnd, 0)
	pressKey(a, tui.KeyEnter, 0)
	runJobs(t, a, core)
	if a.panels != nil || a.notice == nil || a.notice.text != "Panels saved." || readPanelPrefs(t, path).overviewPanels().SideShown() {
		t.Fatalf("save failed %+v %+v", a.panels, a.notice)
	}
	if l, _ := a.agentsBody(area); l.placement.conversation != nil {
		t.Fatal("hidden pane remained")
	}
	pressKey(a, tui.KeyEnter, 0)
	if l, _ := a.agentsBody(area); l.placement.conversation == nil || a.input == nil {
		t.Fatal("Talk did not temporarily reveal the pane")
	}
	typeText(a, "unsent")
	pressKey(a, tui.KeyEsc, 0)
	if l, _ := a.agentsBody(area); l.placement.conversation != nil || a.input != nil {
		t.Fatal("Escape did not restore the configured layout")
	}
	pressKey(a, tui.KeyEnter, 0)
	if a.input == nil || a.input.text.String() != "unsent" {
		t.Fatal("hidden pane lost draft")
	}
}

func TestPanelsActivityLayout(t *testing.T) {
	a, core, path := panelsFixture(t, TabActivity)
	clickPanel(t, a, "chart")
	clickPanel(t, a, "subscriptions")
	clickPanel(t, a, "list")
	for _, width := range []uint16{60, 120, 200} {
		area := tui.NewRect(0, 0, width, 40)
		l := a.activityLayout(area)
		if !l.agents.IsEmpty() || !l.divider.IsEmpty() || l.band.Height != 2 || l.matrix.Width != width || l.deck.IsEmpty() {
			t.Fatalf("layout %+v", l)
		}
	}
	clickPanel(t, a, "details")
	if a.panels.notice == "" {
		t.Fatal("last surface refusal")
	}
	clickPanel(t, a, "list")
	clickPanel(t, a, "details")
	clickPanel(t, a, "save")
	runJobs(t, a, core)
	saved := readPanelPrefs(t, path)
	a.key(plainKey(tui.CharKey('b')))
	if a.menu != nil || a.notice == nil || !strings.Contains(a.notice.text, "hidden by the panel policy") {
		t.Fatal("hidden chart controls")
	}
	a.orch.section = sectionMatrix
	a.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 120, 36)))
	if a.orch.section != sectionAgents {
		t.Fatal("hidden details retained keyboard focus")
	}
	for _, hit := range a.orch.hits {
		if hit.control.kind == controlSelectSection && hit.control.section != sectionAgents {
			t.Fatalf("hidden section retained a mouse target: %+v", hit)
		}
	}
	if saved.OverviewPanels != nil || saved.digestPanels().SideShown() || saved.digestPanels().Shown(DigestChart) {
		t.Fatal("wrong saved policy")
	}
	for _, width := range []uint16{60, 120, 200} {
		area := tui.NewRect(0, 0, width, 40)
		l := a.activityLayout(area)
		if l.agents.Width != width || !l.matrix.IsEmpty() || !l.deck.IsEmpty() || !l.divider.IsEmpty() {
			t.Fatalf("hidden details %+v", l)
		}
	}
	a.openPanels()
	clickPanel(t, a, "reset")
	if !a.digestPanels().Shown(DigestChart) {
		t.Fatal("no default preview")
	}
	clickPanel(t, a, "save")
	runJobs(t, a, core)
	if readPanelPrefs(t, path).DigestPanels != nil {
		t.Fatal("reset left an explicit policy")
	}
}

func TestPanelsStaleAndPending(t *testing.T) {
	a, core, path := panelsFixture(t, TabAgents)
	clickPanel(t, a, "usage")
	if err := os.WriteFile(path, []byte(sceneConfig+"[workspace]\nmotion = false\n"), 0600); err != nil {
		t.Fatal(err)
	}
	clickPanel(t, a, "save")
	runJobs(t, a, core)
	if a.panels == nil || a.panels.saving || !strings.Contains(a.panels.notice, "changed") || a.overviewPanels().Shown(OverviewUsage) || !readPanelPrefs(t, path).MotionOff {
		t.Fatal("stale save lost draft or overwrote settings")
	}
	a, core, path = panelsFixture(t, TabAgents)
	clickPanel(t, a, "usage")
	clickPanel(t, a, "save")
	jobs := a.TakeJobs()
	if len(jobs) != 1 || !a.panels.saving {
		t.Fatal("expected one save")
	}
	clickPanel(t, a, "usage")
	if a.overviewPanels().Shown(OverviewUsage) {
		t.Fatal("pending draft changed")
	}
	clickPanel(t, a, "cancel")
	if a.panels != nil {
		t.Fatal("could not close pending save")
	}
	a.Apply(jobs[0].Run(core))
	if a.panels != nil || a.notice != nil || !a.overviewPanels().Shown(OverviewUsage) || readPanelPrefs(t, path).overviewPanels().Shown(OverviewUsage) {
		t.Fatal("late save changed closed surface or did not commit")
	}
}

func TestPanelsPreserveAuthoredSettings(t *testing.T) {
	for _, section := range []string{
		"[workspace.digest_panels]\norder=['list','report','chart','subscriptions']\nhidden=['report'] # policy\n",
		"[workspace]\ndigest_panels = { order=['list','report','chart','subscriptions'], hidden=['report'] } # policy\n",
	} {
		c, err := configAt(t, sceneConfig+section+"[workspace.overview_panels]\nhidden = ['usage'] # other\n")
		if err != nil {
			t.Fatal(err)
		}
		prefs, err := c.WorkspacePreferences()
		if err != nil {
			t.Fatal(err)
		}
		next := prefs.digestPanels()
		next.hidden = map[int]bool{DigestList: true}
		if err := c.savePanels(prefs, next, false); err != nil {
			t.Fatal(err)
		}
		raw, _ := os.ReadFile(c.Path())
		for _, part := range []string{"['list','report','chart','subscriptions']", "# policy", "# other", "\"report\""} {
			if !strings.Contains(string(raw), part) {
				t.Fatalf("lost %q in %s", part, raw)
			}
		}
		saved := readPanelPrefs(t, c.Path())
		if saved.digestPanels().Shown(DigestList) || saved.overviewPanels().Shown(OverviewUsage) {
			t.Fatalf("bad write %s", raw)
		}
		updated, err := ReadConfig(c.Path())
		if err != nil {
			t.Fatal(err)
		}
		if err := updated.savePanels(saved, digestDefaults, true); err != nil {
			t.Fatal(err)
		}
		restored := readPanelPrefs(t, c.Path())
		if restored.DigestPanels != nil || restored.overviewPanels().Shown(OverviewUsage) {
			t.Fatal("reset changed another dashboard")
		}
	}
}

func TestPanelsSmallAndFixed(t *testing.T) {
	a, _, _ := panelsFixture(t, TabAgents)
	a.key(plainKey(tui.CharKey('u')))
	if !strings.Contains(a.panels.notice, "fixed positions") {
		t.Fatal("missing fixed position guidance")
	}
	for _, width := range []uint16{60, 80, 100, 160} {
		b := tui.EmptyBuffer(tui.NewRect(0, 0, width, 16))
		a.renderFrame(b)
		pressKey(a, tui.KeyEnd, 0)
		a.renderFrame(b)
		if !bufferContains(b, "Save") {
			t.Fatalf("unreachable save at %d", width)
		}
		pressKey(a, tui.KeyHome, 0)
	}
	clickPanel(t, a, "usage")
	clickPanel(t, a, "cancel")
	a.openPanels()
	if !a.overviewPanels().Shown(OverviewUsage) {
		t.Fatal("cancelled draft reused")
	}
}
