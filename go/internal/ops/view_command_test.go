package ops

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// Ports of view.rs tests.

func viewFixture(t *testing.T, text string) (string, *Config) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ops.toml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	config, err := ReadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	return path, config
}

func viewWords(t *testing.T, config *Config, words ...string) *Object {
	t.Helper()
	matches, err := Grammar(Version).Parse(append([]string{"squad", "view"}, words...))
	if err != nil {
		t.Fatalf("%v: %v", words, err)
	}
	document, problem := runViewCommand(config, matches.Sub.Sub)
	if problem != nil {
		t.Fatalf("%v: %v", words, problem)
	}
	return document
}

func readText(t *testing.T, path string) string {
	t.Helper()
	bytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(bytes)
}

func TestViewCommandAliasesScopesSourcesAndResetPreserveUnrelatedBytes(t *testing.T) {
	original := "# user file\n[board]\nview = 'notes' # retain\nrefresh = 'off'\n[squad.product]\nlayout = 'crew'\n[squad.product.board]\nview = 'focus' # own\n[squad.other]\nlayout = 'minimal'\n"
	path, config := viewFixture(t, original)
	listed := viewWords(t, config)
	if Encode(listed) != Encode(viewWords(t, config, "ls")) || Encode(listed) != Encode(viewWords(t, config, "list", "--json")) {
		t.Fatal("aliases differ")
	}
	if Path(listed, "effective", "view") != "notes" {
		t.Fatal(Encode(listed))
	}
	human := viewText(listed, clistyle.Terminal{})
	if !strings.HasPrefix(human, "VIEWS 6\n") || strings.Count(human, "board\n") != 1 || !strings.Contains(human, "workflow: team\n") ||
		!strings.HasSuffix(human, "hint: tmt ops sq view set <name> [--squad <name>]\n") {
		t.Fatal(human)
	}
	scoped := viewWords(t, config, "ls", "--squad", "product")
	if Path(scoped, "effective", "source") != "squad" || Path(scoped, "effective", "layout") != "crew" {
		t.Fatal(Encode(scoped))
	}
	if Path(viewWords(t, config, "set", "wide", "--squad", "product"), "changed") != true {
		t.Fatal("not changed")
	}
	if got := readText(t, path); got != strings.Replace(original, "view = 'focus' # own", "view = \"wide\" # own", 1) {
		t.Fatal(got)
	}
	if Path(viewWords(t, config, "set", "wide", "--squad", "product"), "changed") != false {
		t.Fatal("changed twice")
	}
	if Path(viewWords(t, config, "rm", "--squad", "product"), "changed") != true {
		t.Fatal("rm unchanged")
	}
	withoutOwn := strings.Replace(strings.Replace(original, "view = 'focus' # own\n", "", 1), "[squad.product.board]\n", "", 1)
	if got := readText(t, path); got != withoutOwn {
		t.Fatal(got)
	}
	if Path(viewWords(t, config, "ls", "--squad", "product"), "effective", "view") != "notes" {
		t.Fatal("inherited view")
	}
	viewWords(t, config, "rm")
	for _, squad := range []string{"product", "other"} {
		if board, _ := config.Board(squad); !reflect.DeepEqual(board.Panes, []Pane{PaneRows, PaneNotes}) {
			t.Fatal(squad, board)
		}
	}
	if got := readText(t, path); got != strings.Replace(withoutOwn, "view = 'notes' # retain\n", "", 1) {
		t.Fatal(got)
	}
}

func TestFactoryViewsUseTheSplitReaderWithoutChangingWorkflowProjection(t *testing.T) {
	for _, workflow := range []string{"team", "crew", "pr-queue", "minimal"} {
		_, config := viewFixture(t, "[squad.product]\nlayout = '"+workflow+"'\n[squad.product.rows]\ncolumns = [{ name = 'member', width = 16 }, { name = 'task', grow = 1 }]\nlines = [[{ field = 'member' }, { field = 'task' }]]\n")
		projection := func() []any {
			layout, _ := config.Layout("product")
			rows, _ := config.Rows("product")
			providers, _ := config.Providers("product")
			reminders, _ := config.Reminders("product")
			states, _ := config.States("product")
			return []any{layout, rows, providers, reminders, states}
		}
		baseline := projection()
		for _, name := range allViews {
			if _, err := config.SetView(ViewScope{"product"}, name); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(projection(), baseline) {
				t.Fatal(workflow, name)
			}
			board, _ := config.Board("product")
			want := 4
			if name == ViewMembers {
				want = 2
			}
			if board.Mode != BoardSplit || len(board.Panes) != want || !containsPane(board.Panes, PaneRows) {
				t.Fatal(name, board)
			}
			for _, width := range []uint16{80, 120, 200} {
				folds := map[Pane]bool{}
				for _, pane := range board.Collapsed {
					folds[pane] = true
				}
				if board.FoldBelow != nil && width < board.FoldBelow.Width {
					for _, pane := range board.FoldBelow.Panes {
						folds[pane] = true
					}
				}
				var expected []Pane
				switch {
				case name == ViewTeam && width < 100, name == ViewNotes, name == ViewWide && width < 180:
					expected = []Pane{PaneDetail, PaneReplies}
				case name == ViewFocus:
					expected = []Pane{PaneNotes, PaneDetail, PaneReplies}
				case name == ViewDetail && width < 100:
					expected = []Pane{PaneNotes, PaneReplies}
				case name == ViewDetail:
					expected = []Pane{PaneNotes}
				}
				want := map[Pane]bool{}
				for _, pane := range expected {
					want[pane] = true
				}
				if !reflect.DeepEqual(folds, want) {
					t.Fatal(name, width, folds)
				}
			}
		}
	}
}

func TestCustomViewPrecedenceRefusalResetAndStaleNoopAreSafe(t *testing.T) {
	original := "[board]\nview = 'wide'\n[squad.product.board]\npanes = ['rows', 'notes'] # custom\nview = 'focus'\n"
	path, config := viewFixture(t, original)
	scope := ViewScope{"product"}
	if view, source, _ := config.ViewSource("product"); view != "" || source != "custom" {
		t.Fatal(view, source)
	}
	if !strings.Contains(viewText(viewWords(t, config, "ls", "--squad", "product"), clistyle.Terminal{}), "custom layout; workflow: crew") {
		t.Fatal("custom note")
	}
	if board, _ := config.Board("product"); !reflect.DeepEqual(board.Panes, []Pane{PaneRows, PaneNotes}) {
		t.Fatal(board)
	}
	if _, err := config.SetView(scope, ViewFocus); err == nil || err.Code != "SQUAD_VIEW_CUSTOM" {
		t.Fatal(err)
	}
	if readText(t, path) != original {
		t.Fatal("written")
	}
	if _, err := config.RemoveView(scope); err != nil {
		t.Fatal(err)
	}
	if got := readText(t, path); got != strings.Replace(original, "view = 'focus'\n", "", 1) {
		t.Fatal(got)
	}
	os.WriteFile(path, []byte("# concurrent edit\n"), 0o600)
	if _, err := config.RemoveView(scope); err == nil || err.Code != "SQUAD_CONFIG_CHANGED" {
		t.Fatal(err)
	}
	if readText(t, path) != "# concurrent edit\n" {
		t.Fatal("overwrote")
	}
}

func TestViewResetDropsOnlyATableEmptiedByResetAndPreservesHeaderComments(t *testing.T) {
	for _, c := range [][2]string{
		{"[board]\nview = 'focus'\n", ""},
		{"# user table\n[board] # keep\nview = 'focus'\n", "# user table\n[board] # keep\n"},
		{"[board]\n", "[board]\n"},
	} {
		path, config := viewFixture(t, c[0])
		if _, err := config.RemoveView(ViewScope{}); err != nil {
			t.Fatal(err)
		}
		if got := readText(t, path); got != c[1] {
			t.Fatalf("%q: %q", c[0], got)
		}
	}
}

func TestInvalidMaskedViewNamesFailBeforeWritingAndDefaultMatchesMembers(t *testing.T) {
	for _, text := range []string{
		"[board]\nview = 'bogus'\n[squad.product.board]\nview = 'focus'\n",
		"[squad.product.board]\nview = 4\npanes = ['rows']\n",
	} {
		path := filepath.Join(t.TempDir(), "ops.toml")
		os.WriteFile(path, []byte(text), 0o600)
		if _, err := ReadConfig(path); err == nil || err.Code != "SQUAD_CONFIG_INVALID" {
			t.Fatal(text, err)
		}
		if readText(t, path) != text {
			t.Fatal("written")
		}
	}
	_, config := viewFixture(t, "")
	baseline, _ := config.Board("product")
	if _, err := config.SetView(ViewScope{}, ViewMembers); err != nil {
		t.Fatal(err)
	}
	if board, _ := config.Board("product"); !reflect.DeepEqual(board, baseline) {
		t.Fatal(board)
	}
}
