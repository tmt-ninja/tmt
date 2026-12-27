package workspace

import (
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func pane(id uint32) *splitTree { return &splitTree{pane: id} }

func split(columns bool, ratio float64, first, second *splitTree) *splitTree {
	return &splitTree{columns: columns, ratio: ratio, first: first, second: second}
}

func nestedSplits() splitTree {
	return *split(true, 0.37, pane(1), split(false, 0.6, pane(2), split(true, 0.25, pane(3), pane(4))))
}

func sizes(cell layoutCell) (found [][4]uint16) {
	for _, leaf := range layoutLeaves(cell) {
		found = append(found, [4]uint16{leaf.left, leaf.top, leaf.width, leaf.height})
	}
	return found
}

func TestGridLayoutKeepsTheTreeAndItsShares(t *testing.T) {
	text, _, err := gridLayout(nestedSplits())
	if err != nil {
		t.Fatal(err)
	}
	saved, err := parseSavedLayout(text)
	if err != nil {
		t.Fatal(err)
	}
	want := [][4]uint16{{0, 0, 370, 1000}, {371, 0, 629, 599}, {371, 600, 157, 400}, {529, 600, 471, 400}}
	if got := sizes(saved.tiled); !slices.Equal(got, want) {
		t.Fatalf("the grid holds %v, want %v", got, want)
	}
	scaled, ok := scaleLayout(saved.tiled, 200, 50)
	want = [][4]uint16{{0, 0, 74, 50}, {75, 0, 125, 29}, {75, 30, 31, 20}, {107, 30, 93, 20}}
	if got := sizes(scaled); !ok || !validLayoutRoot(scaled) || !slices.Equal(got, want) {
		t.Fatalf("a 200x50 window holds %v, want %v", got, want)
	}
}

func TestGridLayoutJoinsSplitsOfOneDirection(t *testing.T) {
	_, root, err := gridLayout(*split(true, 0.5, split(true, 0.5, pane(1), pane(2)), pane(3)))
	if err != nil {
		t.Fatal(err)
	}
	if root.kind != 'h' || len(root.children) != 3 {
		t.Fatalf("one row of three panes became %+v", root)
	}
}

func TestGridLayoutRefusesATreeItCannotDraw(t *testing.T) {
	deep := pane(0)
	for id := range uint32(30) {
		deep = split(id%2 == 0, 0.5, pane(id+1), deep)
	}
	for name, tree := range map[string]splitTree{
		"no room":     *deep,
		"ratio 0":     *split(true, 0, pane(1), pane(2)),
		"ratio 1":     *split(true, 1, pane(1), pane(2)),
		"pane twice":  *split(true, 0.5, pane(1), pane(1)),
		"second gone": {first: pane(1), ratio: 0.5},
	} {
		if text, _, err := gridLayout(tree); err == nil {
			t.Errorf("%s was drawn as %s", name, text)
		}
	}
}

func TestScaleLayoutGivesEveryPaneRoomOrFails(t *testing.T) {
	row := pane(0)
	for id := range uint32(15) {
		row = split(true, 0.05, pane(id+1), row)
	}
	_, root, err := gridLayout(*row)
	if err != nil {
		t.Fatal(err)
	}
	for width := uint16(1); width < 200; width++ {
		scaled, ok := scaleLayout(root, width, 10)
		if fits := width >= 16+15; ok != fits {
			t.Fatalf("16 panes in %d columns: %v", width, ok)
		}
		if ok && (!validLayoutRoot(scaled) || scaled.width != width || len(layoutLeaves(scaled)) != 16) {
			t.Fatalf("%d columns gave an invalid layout: %s", width, layoutText(scaled))
		}
	}
	if !strings.HasPrefix(layoutText(root)[5:], "1000x1000,0,0{") {
		t.Fatalf("unexpected root: %s", layoutText(root))
	}
}

// gridDocument is a saved window whose host names only shares.
func gridDocument(t *testing.T, socket, session, cwd string, tree splitTree) Document {
	t.Helper()
	text, root, err := gridLayout(tree)
	if err != nil {
		t.Fatal(err)
	}
	document := restoreFenceDocument(socket, session, cwd, 1)
	saved := &document.Snapshot
	saved.Windows[0].Layout, saved.Windows[0].VisibleLayout = text, text
	saved.Windows[0].Width, saved.Windows[0].Height = layoutGrid, layoutGrid
	saved.Panes = nil
	for i, cell := range layoutLeaves(root) {
		saved.Panes = append(saved.Panes, SnapshotPane{ID: savedPaneID(cell.pane), Window: "@1", Index: uint64(i),
			Left: uint64(cell.left), Top: uint64(cell.top), Width: uint64(cell.width), Height: uint64(cell.height), Cwd: cwd})
	}
	return document
}

func TestAGridLayoutOpensInTmuxAtTheSizeOfARealWindow(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("ENV", "")
	cwd, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	server := tmuxtest.Start(t)
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	document := gridDocument(t, server.Socket, "shares", cwd, nestedSplits())
	if document.Snapshot, err = document.Snapshot.fitWindows(200, 50); err != nil {
		t.Fatal(err)
	}
	prepared, err := PrepareLayout(document)
	if err != nil {
		t.Fatal(err)
	}
	runner := &restoreFenceRunner{path: path}
	result, err := prepared.Restore(t.Context(), tmux.Client{Path: path, Process: runner}, home.Root{}, false, "", nil)
	if err != nil || len(result.Failures) != 0 || len(result.Windows) != 1 {
		t.Fatalf("restore = %+v, %v", result, err)
	}
	got := strings.Split(strings.TrimSpace(server.Run("list-panes", "-t", result.Windows[0].Native, "-F",
		"#{pane_left},#{pane_top} #{pane_width}x#{pane_height} of #{window_width}x#{window_height}")), "\n")
	want := []string{"0,0 74x50 of 200x50", "75,0 125x29 of 200x50", "75,30 31x20 of 200x50", "107,30 93x20 of 200x50"}
	if !slices.Equal(got, want) {
		t.Fatalf("tmux shows %q, want %q", got, want)
	}
}

func TestFitWindowsTakesALargerWindowForManyPanes(t *testing.T) {
	column := pane(0)
	for id := range uint32(31) {
		column = split(false, 1/float64(id+2), pane(id+1), column)
	}
	document := gridDocument(t, "/tmp/unused", "many", "/tmp", *column)
	fitted, err := document.Snapshot.fitWindows(200, 50)
	if err != nil {
		t.Fatal(err)
	}
	if window := fitted.Windows[0]; window.Width != 400 || window.Height != 100 {
		t.Fatalf("32 panes above each other got a window of %dx%d", window.Width, window.Height)
	}
	if document.Snapshot.Windows[0].Width != layoutGrid || document.Snapshot.Panes[0].Width != layoutGrid {
		t.Fatal("the saved snapshot was changed")
	}
	document.Snapshot = fitted
	if _, err := PrepareLayout(document); err != nil {
		t.Fatalf("the fitted window is not one that a restore accepts: %v", err)
	}
}
