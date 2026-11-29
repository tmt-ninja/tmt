package workspace

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestWorkspaceRestoreGeometryPreservesNestedLeafCorrespondence(t *testing.T) {
	snapshot, err := DecodeSnapshot(snapshotFixture(t, "/tmp/private/socket", 1, 4))
	if err != nil {
		t.Fatal(err)
	}
	window := &snapshot.Windows[0]
	window.Width, window.Height, window.ActivePane = 120, 40, "%0"
	window.Layout, window.VisibleLayout = tmux38layout, tmux38layout
	// The native 3.8 fixture's geometric order is 0, 3, 2, 1, not ID order.
	for index, position := range [][5]uint64{
		{0, 59, 19, 0, 0}, {1, 60, 20, 60, 20}, {2, 59, 20, 0, 20}, {3, 60, 19, 60, 0},
	} {
		pane := &snapshot.Panes[index]
		pane.ID, pane.Width, pane.Height = savedPaneID(uint32(position[0])), position[1], position[2]
		pane.Left, pane.Top, pane.Cwd = position[3], position[4], "/different/"+pane.ID
	}
	windows, err := prepareRestoreGeometry(snapshot)
	if err != nil || len(windows) != 1 {
		t.Fatalf("restore preparation = %+v, %v", windows, err)
	}
	var ids []string
	for _, pane := range windows[0].panes {
		ids = append(ids, pane.ID)
		if pane.Cwd != "/different/"+pane.ID {
			t.Fatalf("cwd attached to the wrong leaf: %+v", pane)
		}
	}
	expected := []restoreSplit{{0, 2, 'v', 20}, {0, 3, 'h', 60}, {2, 1, 'h', 60}}
	if !slices.Equal(ids, []string{"%0", "%3", "%2", "%1"}) ||
		!slices.Equal(windows[0].splits, expected) || windows[0].borderStatus != "off" {
		t.Fatalf("native nested splits changed: panes %v, plan %+v", ids, windows[0])
	}
	snapshot.Panes[3].Cwd = "relative"
	if _, err := prepareRestoreGeometry(snapshot); err == nil {
		t.Fatal("relative cwd was accepted")
	}
}

func TestWorkspaceRestoreGeometryHandlesZoomAndBorderStatus(t *testing.T) {
	snapshot, err := DecodeSnapshot(snapshotFixture(t, "/tmp/private/socket", 1, 2))
	if err != nil {
		t.Fatal(err)
	}
	window := &snapshot.Windows[0]
	window.Layout = layoutWithChecksum("80x24,0,0{39x24,0,0,1,40x24,40,0,2}")
	window.VisibleLayout = layoutWithChecksum("80x24,0,0,1")
	first, second := &snapshot.Panes[0], &snapshot.Panes[1]
	first.Width, first.Height, first.Top = 80, 23, 1
	second.Width, second.Height, second.Top, second.Left = 40, 23, 1, 40
	windows, err := prepareRestoreGeometry(snapshot)
	if err != nil || len(windows) != 1 || !windows[0].zoomed || windows[0].borderStatus != "top" ||
		!slices.Equal(windows[0].splits, []restoreSplit{{1, 2, 'h', 40}}) {
		t.Fatalf("zoomed border geometry = %+v, %v", windows, err)
	}
	window.VisibleLayout = layoutWithChecksum("80x24,0,0,2")
	if _, err := prepareRestoreGeometry(snapshot); err == nil {
		t.Fatal("accepted zoom layout for the wrong active pane")
	}
	window.VisibleLayout = layoutWithChecksum("80x24,0,0,1")
	second.Height = 20
	if _, err := prepareRestoreGeometry(snapshot); err == nil {
		t.Fatal("accepted a pane with inconsistent geometry")
	}
}

func TestWorkspaceRestoreWaitsForCreatedPaneDirectoryEvidence(t *testing.T) {
	inherited, expected := t.TempDir(), t.TempDir()
	reads := 0
	if err := awaitRestoreDirectory(t.Context(), expected, func(context.Context) (string, error) {
		reads++
		if reads == 1 {
			return inherited, nil
		}
		return expected, nil
	}); err != nil || reads != 2 {
		t.Fatalf("startup cwd evidence = %d observations, %v", reads, err)
	}
	unsafe := errors.New("pane identity changed")
	reads = 0
	if err := awaitRestoreDirectory(t.Context(), expected, func(context.Context) (string, error) {
		reads++
		return "", unsafe
	}); !errors.Is(err, unsafe) || reads != 1 {
		t.Fatalf("changed pane was re-observed: %d, %v", reads, err)
	}
}
