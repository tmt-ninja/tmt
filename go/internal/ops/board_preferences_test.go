package ops

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// Ports of config/workspace/panels/tests.rs and the workspace readers.

func panelsOf(t *testing.T, kind *panelKind, text, field string) (Panels, string) {
	t.Helper()
	document, err := ParseTOML(text)
	if err != nil {
		t.Fatal(text, err)
	}
	workspace, _ := TableLike(document.Get("workspace"))
	return parsePanels(kind, workspace.Get(field))
}

func overviewOf(t *testing.T, text string) (Panels, string) {
	return panelsOf(t, overviewPanelKind, text, "overview_panels")
}

func TestPanelsDefaultsAndBothTableForms(t *testing.T) {
	for _, text := range []string{"[workspace.overview_panels]\n", "[workspace]\noverview_panels = {}\n"} {
		if policy, err := overviewOf(t, text); err != "" || !reflect.DeepEqual(policy, defaultPanels(overviewPanelKind)) {
			t.Fatal(text, err)
		}
	}
	normal, _ := overviewOf(t, "[workspace.overview_panels]\nhidden = ['exchanges']\n")
	inline, _ := overviewOf(t, "[workspace]\noverview_panels = { hidden = ['exchanges'] }\n")
	if !reflect.DeepEqual(normal, inline) || normal.Shown(OverviewExchanges) || !normal.SideShown() {
		t.Fatal(normal)
	}
}

func TestPanelsExplicitOrderAndRefusals(t *testing.T) {
	policy, err := overviewOf(t, "[workspace.overview_panels]\norder = ['monitor','usage','summary','digest','exchanges','subscriptions']\nhidden = ['usage','exchanges']\nconversation = false\n")
	if err != "" || policy.Order()[0] != OverviewMonitor || policy.Shown(OverviewUsage) || policy.SideShown() {
		t.Fatal(policy, err)
	}
	for _, field := range []string{
		"order = ['future-panel']",
		"order = ['summary','digest','subscriptions','usage','monitor','monitor']",
		"hidden = ['usage','usage']",
		"hidden = ['future-panel']",
		"hidden = ['Summary']",
		"order = 5",
		"hidden = false",
		"hidden = [1]",
		"conversation = 'true'",
		"future = true",
		"hidden = ['monitor']\nconversation = false",
	} {
		if _, err := overviewOf(t, "[workspace.overview_panels]\n"+field+"\n"); err == "" {
			t.Fatal(field)
		}
	}
	if _, err := overviewOf(t, "[workspace]\noverview_panels = 5\n"); err == "" {
		t.Fatal("number admitted")
	}
}

func TestDigestPanelsIgnoreRetiredSections(t *testing.T) {
	policy, err := panelsOf(t, digestPanelKind, "[workspace.digest_panels]\norder=['list','status','usage','subscriptions','chart','report']\nhidden=['report','chart']\ndetails=false\n", "digest_panels")
	if err != "" || !slices.Equal(policy.Order(), []int{0, 1, 2}) || policy.Shown(DigestChart) || policy.SideShown() || !policy.Shown(DigestList) {
		t.Fatal(policy, err)
	}
	for _, text := range []string{"conversation = false", "hidden = ['list']\ndetails = false"} {
		if _, err := panelsOf(t, digestPanelKind, "[workspace.digest_panels]\n"+text+"\n", "digest_panels"); err == "" {
			t.Fatal(text)
		}
	}
}

func TestEveryOmittedPanelSubsetCompletesOnce(t *testing.T) {
	for _, kind := range []*panelKind{overviewPanelKind, digestPanelKind} {
		for mask := 0; mask < 1<<len(kind.keys); mask++ {
			var saved []int
			var quoted []string
			for index := len(kind.keys) - 1; index >= 0; index-- {
				if mask&(1<<index) != 0 {
					saved = append(saved, index)
					quoted = append(quoted, fmt.Sprintf("'%s'", kind.keys[index]))
				}
			}
			document, _ := ParseTOML(fmt.Sprintf("panels = { order = [%s] }", strings.Join(quoted, ",")))
			policy, err := parsePanels(kind, document.Get("panels"))
			if err != "" || len(policy.order) != len(kind.keys) {
				t.Fatal(mask, err)
			}
			var kept []int
			for _, panel := range policy.order {
				if slices.Contains(saved, panel) {
					kept = append(kept, panel)
				}
			}
			if kind.ordered && !slices.Equal(kept, saved) {
				t.Fatal(mask, policy.order)
			}
			for index := range kind.keys {
				if (!kind.ordered || !slices.Contains(saved, index)) && policy.order[index] != index {
					t.Fatal(mask, policy.order)
				}
			}
		}
	}
}

func TestObservedPanelsKeepTheirError(t *testing.T) {
	document, _ := ParseTOML("[workspace]\noverview_panels = 5\n")
	workspace, _ := TableLike(document.Get("workspace"))
	setting := observePanels(overviewPanelKind, workspace.Get("overview_panels"))
	if setting.Error() == "" || !reflect.DeepEqual(setting.Effective(), defaultPanels(overviewPanelKind)) {
		t.Fatal(setting)
	}
}

func TestWorkspacePreferences(t *testing.T) {
	fixture := newBoardFixture(t)
	const room = "11111111-1111-4111-8111-111111111111"
	config := fixture.read("[workspace]\nhidden = ['" + room + "']\nsort = 'members'\nreverse = true\nlayout = 'stack'\ntok_range = '7d'\nactivity_window = '5m'\nmotion = false\nsavings_unit = 'cost'\npinned = 1\n[workspace.read_markers.22222222-2222-4222-8222-222222222222]\n" + room + " = 5\n[workspace.labels]\nmembers = { " + room + " = 'pr' }\n")
	preferences, err := config.WorkspacePreferences()
	if err != nil {
		t.Fatal(err)
	}
	want := defaultPreferences()
	want.Hidden[room] = true
	want.Sort, want.Reversed, want.Layout, want.TokRange = SortMembers, true, LayoutStack, TokWeek
	want.ActivityWindow, want.MotionOff, want.SavingsUnit = ActivityFiveMinutes, true, SavingsCost
	want.Labels.Definitions = append(want.Labels.Definitions, BoardLabel{"pr", "P", "waiting", "PR"})
	want.Labels.Members[room] = "pr"
	if !reflect.DeepEqual(preferences, want) {
		t.Fatalf("%+v", preferences)
	}
	markers, _ := config.ReadMarkers()
	if markers.Get("22222222-2222-4222-8222-222222222222", room) != 5 {
		t.Fatal(markers)
	}
	for text, message := range map[string]string{
		"hidden = ['AAAAAAAA-1111-4111-8111-111111111111']": "`workspace.hidden` requires canonical room UUIDs.",
		"hidden = ['" + room + "','" + room + "']":          "`workspace.hidden` contains a repeated room UUID.",
		"tok_range = '30d'":                                 "`workspace.tok_range` must be 1h, 3h, 6h, 1d or 7d.",
		"layout = 'grid'":                                   "`workspace.layout` must be auto, side or stack.",
		"future = 1":                                        "`workspace.future` is not a supported preference.",
		"labels = { definitions = [{ id = 'a', glyph = 'AB', color = 'muted', name = 'a' }] }": "Use one nonblank character or emoji, one or two cells wide, without joined characters.",
		"labels = { definitions = [{ id = 'a', glyph = 'A', color = 'plaid', name = 'a' }] }":  "Choose a board palette color.",
		"labels = { members = { " + room + " = 'nope' } }":                                     "A member label requires a canonical identity UUID and an existing label ID.",
	} {
		_, err := fixture.read("[workspace]\n" + text + "\n").WorkspacePreferences()
		if err == nil || err.Message != message {
			t.Fatal(text, err)
		}
	}
}
