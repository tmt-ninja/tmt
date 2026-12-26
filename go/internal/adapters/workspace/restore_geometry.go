package workspace

import (
	"errors"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

var errRestoreTopology = errors.New("Workspace layout does not match the captured topology.")

// These leaves refer only to saved IDs. Restore maps them to new pane IDs
// returned by its own fenced invocation before using any host target.
type restoreSplit struct {
	target, created uint32
	axis            byte
	extent          uint16
}

type restoreWindow struct {
	window          SnapshotWindow
	tiled           layoutCell
	panes           []SnapshotPane
	floating        []SnapshotPane
	splits          []restoreSplit
	zoomed          bool
	borderStatus    string
	creationOrdered bool
}

func prepareRestoreGeometry(snapshot Snapshot) ([]restoreWindow, error) {
	if !snapshot.consistent() || len(snapshot.Panes) > maxPanes ||
		len(snapshot.Windows) > maxPanes || len(snapshot.Sessions) > maxPanes {
		return nil, errRestoreTopology
	}
	usedWindows := make(map[string]bool, len(snapshot.Windows))
	names := make(map[string]bool, len(snapshot.Sessions))
	for _, session := range snapshot.Sessions {
		if session.Name == "" || strings.ContainsAny(session.Name, ".:") ||
			strings.ContainsFunc(session.Name, unicode.IsControl) || names[session.Name] {
			return nil, errRestoreTopology
		}
		names[session.Name] = true
		local := make(map[string]bool, len(session.Windows))
		for _, link := range session.Windows {
			if link.Index > math.MaxInt32 || local[link.Window] {
				return nil, errRestoreTopology
			}
			local[link.Window] = true
			usedWindows[link.Window] = true
		}
	}
	panes := make(map[string]map[string]SnapshotPane, len(snapshot.Windows))
	for _, pane := range snapshot.Panes {
		if !filepath.IsAbs(pane.Cwd) || strings.ContainsRune(pane.Cwd, 0) {
			return nil, errRestoreTopology
		}
		if panes[pane.Window] == nil {
			panes[pane.Window] = make(map[string]SnapshotPane)
		}
		panes[pane.Window][pane.ID] = pane
	}
	windows := make([]restoreWindow, 0, len(snapshot.Windows))
	for _, window := range snapshot.Windows {
		if !usedWindows[window.ID] || strings.ContainsRune(window.Name, 0) {
			return nil, errRestoreTopology
		}
		planned, err := prepareRestoreWindow(window, panes[window.ID])
		if err != nil {
			return nil, err
		}
		windows = append(windows, planned)
	}
	return windows, nil
}

func prepareRestoreWindow(window SnapshotWindow, panes map[string]SnapshotPane) (restoreWindow, error) {
	saved, err := parseSavedLayout(window.Layout)
	if err != nil {
		return restoreWindow{}, err
	}
	if uint64(saved.tiled.width) != window.Width || uint64(saved.tiled.height) != window.Height {
		return restoreWindow{}, errRestoreTopology
	}
	visible, err := parseSavedLayout(window.VisibleLayout)
	if err != nil {
		return restoreWindow{}, err
	}
	tiled := layoutLeaves(saved.tiled)
	zoomed := window.VisibleLayout != window.Layout
	if zoomed && (visible.tiled.kind != 'p' || savedPaneID(visible.tiled.pane) != window.ActivePane ||
		visible.tiled.width != saved.tiled.width || visible.tiled.height != saved.tiled.height) {
		return restoreWindow{}, errRestoreTopology
	}
	for _, id := range visible.floating {
		if !slices.Contains(saved.floating, id) {
			return restoreWindow{}, errRestoreTopology
		}
	}
	if len(panes) != len(tiled)+len(saved.floating) {
		return restoreWindow{}, errRestoreTopology
	}
	plan := restoreWindow{window: window, tiled: saved.tiled, zoomed: zoomed, creationOrdered: saved.creationOrdered}
	for _, cell := range tiled {
		pane, found := panes[savedPaneID(cell.pane)]
		if !found {
			return restoreWindow{}, errRestoreTopology
		}
		plan.panes = append(plan.panes, pane)
	}
	for _, id := range saved.floating {
		pane, found := panes[savedPaneID(id)]
		if !found {
			return restoreWindow{}, errRestoreTopology
		}
		plan.floating = append(plan.floating, pane)
	}
	for _, status := range []string{"off", "top", "bottom"} {
		if restorePaneGeometryFits(plan, tiled, visible.tiled, status) {
			plan.borderStatus = status
			plan.splits = restoreSplits(saved.tiled, nil)
			return plan, nil
		}
	}
	return restoreWindow{}, errRestoreTopology
}

func restorePaneGeometryFits(plan restoreWindow, tiled []layoutCell, visible layoutCell, status string) bool {
	for i, pane := range plan.panes {
		cell, fullHeight := tiled[i], plan.tiled.height
		if plan.zoomed && pane.ID == plan.window.ActivePane {
			cell, fullHeight = visible, visible.height
		}
		top, height := uint64(cell.top), uint64(cell.height)
		switch {
		case status == "top" && cell.top == 0:
			top++
			height--
		case status == "bottom" && uint32(cell.top)+uint32(cell.height) == uint32(fullHeight):
			height--
		}
		if pane.Left != uint64(cell.left) || pane.Width != uint64(cell.width) ||
			pane.Top != top || pane.Height != height {
			return false
		}
	}
	return true
}

func layoutLeaves(cell layoutCell) []layoutCell {
	return appendLayoutLeaves(cell, nil)
}

func appendLayoutLeaves(cell layoutCell, leaves []layoutCell) []layoutCell {
	if cell.kind == 'p' {
		return append(leaves, cell)
	}
	for _, child := range cell.children {
		leaves = appendLayoutLeaves(child, leaves)
	}
	return leaves
}

func savedPaneID(id uint32) string {
	return "%" + strconv.FormatUint(uint64(id), 10)
}

func firstLayoutLeaf(cell layoutCell) uint32 {
	for cell.kind != 'p' {
		cell = cell.children[0]
	}
	return cell.pane
}

// Split off the remaining siblings, then finish the earlier subtree. tmux
// inserts after the exact target, so this preserves tree-order pane assignment.
func restoreSplits(cell layoutCell, splits []restoreSplit) []restoreSplit {
	if cell.kind == 'p' {
		return splits
	}
	remaining := cell.height
	horizontal := cell.kind == 'h'
	if horizontal {
		remaining = cell.width
	}
	for index, child := range cell.children[:len(cell.children)-1] {
		extent := child.height
		if horizontal {
			extent = child.width
		}
		remaining -= extent + 1 // validated contiguous nonempty geometry
		splits = append(splits, restoreSplit{
			target: firstLayoutLeaf(child), created: firstLayoutLeaf(cell.children[index+1]),
			axis: cell.kind, extent: remaining,
		})
		splits = restoreSplits(child, splits)
	}
	return restoreSplits(cell.children[len(cell.children)-1], splits)
}

// PreparedLayout freezes the document and the geometry admitted for one restore.
type PreparedLayout struct {
	document Document
	windows  []restoreWindow
	// Progress, when set, hears each member's result as soon as it is known.
	Progress func(name, message string)
	// Held are members that do not start before a person agreed to it.
	Held map[core.IdentityID]bool
	// Refuse decides about the commands that panes were saved with.
	Refuse RefuseCommand
}

// PrepareLayout validates all geometry before any host observation or effect.
func PrepareLayout(document Document) (PreparedLayout, error) {
	windows, err := prepareRestoreGeometry(document.Snapshot)
	if err != nil {
		return PreparedLayout{}, err
	}
	return PreparedLayout{document: document, windows: windows}, nil
}

// Counts reports the exact selected snapshot's panes and agents.
func (r PreparedLayout) Counts() (panes, agents int) {
	return r.document.Counts()
}
