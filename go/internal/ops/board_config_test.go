package ops

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// Ports of split/tests.rs and the board tests in config.rs.

func parseSplit(t *testing.T, text string) (Split, *SquadError) {
	t.Helper()
	document, err := ParseTOML("layout = " + text + "\n")
	if err != nil {
		t.Fatal(err)
	}
	return readSplit(document.Get("layout"), "board.layout")
}

func grow(n uint16) SplitSize    { return SplitSize{Grow: true, Value: n} }
func percent(n uint16) SplitSize { return SplitSize{Value: n} }
func leaf(p Pane) Split          { return Split{Pane: &p} }

func TestUnsizedChildrenShareTheSplitAndGrowTakesWhatPercentagesLeave(t *testing.T) {
	t.Parallel()
	even, err := parseSplit(t, `{ direction = "top-bottom", panes = ["rows", "notes"] }`)
	want := Split{Direction: TopBottom, Children: []SplitChild{{grow(1), leaf(PaneRows)}, {grow(1), leaf(PaneNotes)}}}
	if err != nil || !reflect.DeepEqual(even, want) {
		t.Fatal(even, err)
	}
	mixed, err := parseSplit(t, `{ direction = "left-right", sizes = [30, { grow = 2 }, { grow = 1 }], panes = ["notes", "rows", "detail"] }`)
	if err != nil {
		t.Fatal(err)
	}
	var sizes []SplitSize
	for _, child := range mixed.Children {
		sizes = append(sizes, child.Size)
	}
	if !reflect.DeepEqual(sizes, []SplitSize{percent(30), grow(2), grow(1)}) || !reflect.DeepEqual(mixed.Panes(), []Pane{PaneNotes, PaneRows, PaneDetail}) {
		t.Fatal(sizes, mixed.Panes())
	}
}

func TestSplitNestingReadsInOrderUpToThreeLevels(t *testing.T) {
	t.Parallel()
	three, err := parseSplit(t, `{ direction = "left-right", panes = ["rows", { direction = "top-bottom", panes = ["detail", { direction = "left-right", panes = ["notes", "replies"] }] }] }`)
	if err != nil || !reflect.DeepEqual(three.Panes(), []Pane{PaneRows, PaneDetail, PaneNotes, PaneReplies}) {
		t.Fatal(three, err)
	}
	_, err = parseSplit(t, `{ direction = "left-right", panes = ["rows", { direction = "top-bottom", panes = ["detail", { direction = "left-right", panes = ["notes", { direction = "top-bottom", panes = ["replies"] }] }] }] }`)
	if err == nil || !strings.Contains(err.Message, "deeper than 3") {
		t.Fatal(err)
	}
}

func TestSplitMistakesAreRefusedWithTheirPlace(t *testing.T) {
	t.Parallel()
	for _, c := range [][2]string{
		{`{ direction = "left-right", panes = ["notes"] }`, "must include rows"},
		{`{ direction = "left-right", panes = ["rows", "rows"] }`, "rows twice"},
		{`{ direction = "left-right", panes = ["rows", { direction = "top-bottom", panes = ["rows"] }] }`, "rows twice"},
		{`{ direction = "diagonal", panes = ["rows"] }`, "board.layout.direction"},
		{`{ direction = "left-right", panes = [] }`, "board.layout.panes"},
		{`{ direction = "left-right", panes = ["rows", "chat"] }`, "board.layout.panes[1]"},
		{`{ direction = "left-right", sizes = [50], panes = ["rows", "notes"] }`, "one size per pane"},
		{`{ direction = "left-right", sizes = [60, 30], panes = ["rows", "notes"] }`, "total 100"},
		{`{ direction = "left-right", sizes = [80, 40], panes = ["rows", "notes"] }`, "total 100"},
		{`{ direction = "left-right", sizes = [5, 95], panes = ["rows", "notes"] }`, "board.layout.sizes[0]"},
		{`{ direction = "left-right", sizes = [{ grow = 0 }, 50], panes = ["rows", "notes"] }`, "grow"},
		{`{ direction = "left-right", sizes = [{ share = 1 }, 50], panes = ["rows", "notes"] }`, "not a size setting"},
		{`{ direction = "left-right", panes = ["rows"], mode = "tabs" }`, "not a layout setting"},
	} {
		_, err := parseSplit(t, c[0])
		if err == nil || err.Code != "SQUAD_CONFIG_INVALID" || !strings.Contains(err.Message, c[1]) {
			t.Fatal(c[0], err)
		}
	}
}

type boardFixture struct {
	t    *testing.T
	path string
}

func newBoardFixture(t *testing.T) *boardFixture {
	return &boardFixture{t, filepath.Join(t.TempDir(), "ops.toml")}
}

func (f *boardFixture) read(body string) *Config {
	f.t.Helper()
	if err := os.WriteFile(f.path, []byte(body), 0o600); err != nil {
		f.t.Fatal(err)
	}
	config, err := ReadConfig(f.path)
	if err != nil {
		f.t.Fatal(body, err)
	}
	return config
}

func (f *boardFixture) board(body string) Board {
	f.t.Helper()
	board, err := f.read(body).Board("x")
	if err != nil {
		f.t.Fatal(body, err)
	}
	return board
}

func (f *boardFixture) refused(body string) *SquadError {
	f.t.Helper()
	_, err := f.read(body).Board("x")
	if err == nil || err.Code != "SQUAD_CONFIG_INVALID" {
		f.t.Fatal(body, err)
	}
	return err
}

func TestMembersIsTheDefaultBoardAndWorkflowPresetsKeepTheirOverrides(t *testing.T) {
	t.Parallel()
	f := newBoardFixture(t)
	members := factoryBoard(ViewMembers)
	for _, layout := range []string{"crew", "pr-queue", "minimal"} {
		for _, body := range []string{"[squad.x.board]\n", "[squad.x.board]\nrefresh = \"10s\"\n"} {
			if got := f.board("[squad.x]\nlayout = \"" + layout + "\"\n" + body); !reflect.DeepEqual(got, members) {
				t.Fatal(layout, body, got)
			}
		}
	}
	preset := f.board("[squad.x]\nlayout = \"team\"\n")
	split, _ := readSplit(ViewMembers.Settings().Get("layout"), "team")
	if !preset.Members || !reflect.DeepEqual(preset.Panes, []Pane{PaneRows, PaneNotes}) || !reflect.DeepEqual(preset.Split, split) {
		t.Fatal(preset)
	}
	if got := f.board("[squad.x]\nlayout = \"team\"\n[squad.x.board]\nrefresh = \"10s\"\n"); !reflect.DeepEqual(got, preset) {
		t.Fatal(got)
	}
	for _, setting := range []string{"direction = \"left-right\"", "sizes = [50, 50]"} {
		err := f.refused("[squad.x]\nlayout = \"team\"\n[squad.x.board]\n" + setting + "\n")
		if !strings.Contains(err.Message, "squad.x.board") || !strings.Contains(err.Message, "partially override the resolved arrangement") {
			t.Fatal(err)
		}
	}
	if got := f.board("[squad.x]\nlayout = \"team\"\n[squad.x.board]\npanes = [\"rows\", \"notes\"]\n"); !reflect.DeepEqual(got.Panes, []Pane{PaneRows, PaneNotes}) {
		t.Fatal(got)
	}
	if got := f.board("[squad.x]\nlayout = \"team\"\n[squad.x.board]\nmode = \"tabs\"\n"); got.Mode != BoardTabs {
		t.Fatal(got)
	}
}

func TestBoardPresetsOverridesAndValidation(t *testing.T) {
	t.Parallel()
	f := newBoardFixture(t)
	if got := f.board("[squad.x]\nlayout = \"crew\"\n[squad.x.board]\npanes=[\"rows\",\"notes\"]\nsizes=[60,40]\n"); !reflect.DeepEqual(got.Split, simpleSplit(LeftRight, []Pane{PaneRows, PaneNotes}, []uint16{60, 40})) {
		t.Fatal(got.Split)
	}
	if got := f.board("[squad.x]\nlayout = \"pr-queue\"\n[squad.x.board]\npanes=[\"rows\",\"detail\"]\nsizes=[70,30]\n"); !reflect.DeepEqual(got.Split, simpleSplit(TopBottom, []Pane{PaneRows, PaneDetail}, []uint16{70, 30})) {
		t.Fatal(got.Split)
	}
	if got := f.board("[squad.x]\nlayout = \"minimal\"\n[squad.x.board]\npanes=[\"rows\"]\n"); !reflect.DeepEqual(got.Panes, []Pane{PaneRows}) {
		t.Fatal(got)
	}
	custom := f.board("[squad.x.board]\ndirection = \"top-bottom\"\npanes = [\"detail\", \"rows\", \"replies\"]\n")
	three := []Pane{PaneDetail, PaneRows, PaneReplies}
	if !reflect.DeepEqual(custom.Panes, three) || !reflect.DeepEqual(custom.Split, simpleSplit(TopBottom, three, []uint16{33, 33, 34})) {
		t.Fatal(custom)
	}
	nested := f.board("[squad.x.board]\nlayout = { direction = \"left-right\", sizes = [60, 40], panes = [\n  \"rows\",\n  { direction = \"top-bottom\", sizes = [40, 60], panes = [\"detail\", \"notes\"] },\n] }\n")
	want := Split{Direction: LeftRight, Children: []SplitChild{{percent(60), leaf(PaneRows)}, {percent(40), simpleSplit(TopBottom, []Pane{PaneDetail, PaneNotes}, []uint16{40, 60})}}}
	if !reflect.DeepEqual(nested.Panes, []Pane{PaneRows, PaneDetail, PaneNotes}) || !reflect.DeepEqual(nested.Split, want) {
		t.Fatal(nested)
	}
	if got := f.board("[squad.x.board]\nmode = \"tabs\"\npanes = [\"rows\", \"detail\"]\n"); !reflect.DeepEqual(got.Panes, []Pane{PaneRows, PaneDetail, PaneNotes}) {
		t.Fatal("notes always get a tab", got)
	}
	for _, body := range []string{
		"[squad.x.board]\nmode = \"grid\"\n",
		"[squad.x.board]\ndirection = \"diagonal\"\n",
		"[squad.x.board]\npanes = [\"notes\"]\n",
		"[squad.x.board]\npanes = [\"rows\", \"rows\"]\n",
		"[squad.x.board]\npanes = [\"rows\", \"chat\"]\n",
		"[squad.x.board]\nsizes = [50, 40]\n",
		"[squad.x.board]\nsizes = [95, 5]\n",
		"[squad.x.board]\nsizes = [100]\n",
		"[squad.x.board]\nmode = \"tabs\"\nsizes = [60, 40]\n",
		"[squad.x.board]\ncolumns = 2\n",
		"[squad.x.board]\ndirection = \"left-right\"\nlayout = { direction = \"left-right\", panes = [\"rows\"] }\n",
		"[squad.x.board]\nmode = \"tabs\"\nlayout = { direction = \"left-right\", panes = [\"rows\"] }\n",
	} {
		f.refused(body)
	}
}

func TestImplicitTeamPreservesSimpleBoardConfigsAndExplicitTeamIsStrict(t *testing.T) {
	t.Parallel()
	f := newBoardFixture(t)
	if layout, _ := f.read("").Layout("x"); layout != LayoutTeam || !reflect.DeepEqual(f.board(""), factoryBoard(ViewMembers)) {
		t.Fatal(layout)
	}
	for _, key := range []string{"direction = \"top-bottom\"", "panes = [\"rows\", \"notes\"]", "sizes = [60, 40]"} {
		body := "[squad.x.board]\n" + key + "\n"
		if layout, _ := f.read(body).Layout("x"); layout != LayoutCrew {
			t.Fatal(key, layout)
		}
		implicit := f.board(body)
		if implicit.FoldBelow != nil || !reflect.DeepEqual(implicit, f.board("[squad.x]\nlayout = \"crew\"\n"+body)) {
			t.Fatal(key, implicit)
		}
	}
	for _, key := range []string{"direction = \"top-bottom\"", "sizes = [60, 40]"} {
		if err := f.refused("[squad.x]\nlayout = \"team\"\n[squad.x.board]\n" + key + "\n"); !strings.Contains(err.Message, "partially override the resolved arrangement") {
			t.Fatal(err)
		}
	}
}

func TestFoldBelowValidatesWidthPanesAndModeWithPlacedErrors(t *testing.T) {
	t.Parallel()
	f := newBoardFixture(t)
	for _, c := range [][2]string{
		{"{ width = 0, panes = [] }", "width"},
		{"{ width = 1001, panes = [] }", "width"},
		{"{ width = 100.5, panes = [] }", "width"},
		{"{ panes = [] }", "width"},
		{"{ width = 100 }", "panes"},
		{"{ width = 100, panes = [\"missing\"] }", "panes[0]"},
		{"{ width = 100, panes = [\"notes\"] }", "panes[0]"},
		{"{ width = 100, panes = [\"detail\", \"detail\"] }", "panes"},
		{"{ width = 100, panes = [], extra = true }", "extra"},
	} {
		err := f.refused("[squad.x.board]\npanes = [\"rows\", \"detail\"]\nfold_below = " + c[0] + "\n")
		if !strings.Contains(err.Message, "squad.x.board.fold_below."+c[1]) {
			t.Fatal(c, err)
		}
	}
	if err := f.refused("[squad.x.board]\nmode = \"tabs\"\nfold_below = { width = 100, panes = [] }\n"); !strings.Contains(err.Message, "fold_below") {
		t.Fatal(err)
	}
	board := f.board("[squad.x.board]\nview = \"team\"\nfold_below = { width = 80, panes = [\"detail\"] }\ncollapsed = [\"notes\"]\n")
	if !reflect.DeepEqual(board.FoldBelow, &FoldBelow{80, []Pane{PaneDetail}}) || !reflect.DeepEqual(board.Collapsed, []Pane{PaneNotes}) {
		t.Fatal(board)
	}
}

func TestCollapsedIsStrictAndValidatesTheResolvedBoardBeforeUse(t *testing.T) {
	t.Parallel()
	f := newBoardFixture(t)
	for _, layout := range []string{
		"panes = [\"rows\", \"detail\"]\n",
		"layout = { direction = \"left-right\", panes = [\"rows\", { direction = \"top-bottom\", panes = [\"detail\", \"notes\"] }] }\n",
	} {
		if got := f.board("[squad.x.board]\n" + layout + "collapsed = [\"detail\"]\n"); !reflect.DeepEqual(got.Collapsed, []Pane{PaneDetail}) {
			t.Fatal(got)
		}
	}
	for _, value := range []string{"3", "\"detail\"", "[1]", "[\"other\"]", "[\"detail\",\"detail\"]", "[\"notes\"]"} {
		body := "[squad.x.board]\npanes = [\"rows\",\"detail\"]\ncollapsed = " + value + "\n"
		if err := f.refused(body); !strings.Contains(err.Message, "squad.x.board.collapsed") {
			t.Fatal(value, err)
		}
		if bytes, _ := os.ReadFile(f.path); string(bytes) != body {
			t.Fatal("config changed")
		}
	}
	if err := f.refused("[squad.x.board]\nmode = \"tabs\"\ncollapsed = []\n"); !strings.Contains(err.Message, "squad.x.board.collapsed") {
		t.Fatal(err)
	}
	if got := f.board("[squad.x.board]\ncollapsed = []\n"); len(got.Collapsed) != 0 {
		t.Fatal(got)
	}
}
