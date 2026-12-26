package workspace

import (
	"fmt"
	"math"
	"slices"
	"strings"
)

// layoutGrid is the width and height of a saved window whose host names only
// shares of a window, no columns or rows.
const layoutGrid = 1000

// splitTree is a window of such a host: one pane, or two parts and the share
// of the first one.
type splitTree struct {
	pane          uint32
	columns       bool // side by side, else one above the other
	ratio         float64
	first, second *splitTree
}

func (t splitTree) leaf() bool { return t.first == nil }

// gridLayout writes the tree as a saved tmux layout, so that one format opens
// in every host. Nested splits of one direction become one row of panes, as in
// tmux.
func gridLayout(tree splitTree) (string, layoutCell, error) {
	root, ok := splitCell(tree, layoutCell{width: layoutGrid, height: layoutGrid}, 0)
	if !ok {
		return "", layoutCell{}, errLayout
	}
	text := layoutText(root)
	if _, err := parseSavedLayout(text); err != nil {
		return "", layoutCell{}, err
	}
	return text, root, nil
}

// splitCell fills the area with the tree. It fails when a pane has no room.
func splitCell(tree splitTree, area layoutCell, depth int) (layoutCell, bool) {
	if tree.leaf() {
		area.kind, area.pane = 'p', tree.pane
		return area, area.width > 0 && area.height > 0
	}
	if depth >= maxLayoutDepth || tree.second == nil || !(tree.ratio > 0 && tree.ratio < 1) {
		return layoutCell{}, false
	}
	extent := area.height
	if tree.columns {
		extent = area.width
	}
	if extent < 3 { // Two panes and the line between them.
		return layoutCell{}, false
	}
	share := uint16(min(max(math.Round(tree.ratio*float64(extent-1)), 1), float64(extent-2)))
	first, second := area, area
	area.kind = 'v'
	if tree.columns {
		area.kind = 'h'
		first.width, second.width, second.left = share, extent-1-share, area.left+share+1
	} else {
		first.height, second.height, second.top = share, extent-1-share, area.top+share+1
	}
	for _, part := range []struct {
		tree *splitTree
		area layoutCell
	}{{tree.first, first}, {tree.second, second}} {
		cell, ok := splitCell(*part.tree, part.area, depth+1)
		if !ok {
			return layoutCell{}, false
		}
		if cell.kind == area.kind {
			area.children = append(area.children, cell.children...)
		} else {
			area.children = append(area.children, cell)
		}
	}
	return area, true
}

// scaleLayout fits a saved layout into another window size with the same
// shares. tmux itself takes the same number of cells from every pane when a
// window shrinks, which leaves the small ones with nothing. It fails when a
// pane has no room.
func scaleLayout(cell layoutCell, width, height uint16) (layoutCell, bool) {
	cell.left, cell.top = 0, 0
	return scaleCell(cell, layoutCell{width: width, height: height})
}

func scaleCell(cell, area layoutCell) (layoutCell, bool) {
	area.kind, area.pane = cell.kind, cell.pane
	if cell.kind == 'p' {
		return area, area.width > 0 && area.height > 0
	}
	size := func(cell *layoutCell) *uint16 {
		if area.kind == 'h' {
			return &cell.width
		}
		return &cell.height
	}
	lines := len(cell.children) - 1
	saved, room := int(*size(&cell))-lines, int(*size(&area))-lines
	if saved <= 0 || room < len(cell.children) {
		return layoutCell{}, false
	}
	// Each border goes to its share of the whole, so errors never add up. The
	// panes after it keep one cell each.
	before, used := 0, 0
	for i := range cell.children {
		child := cell.children[i]
		before += int(*size(&child))
		left := len(cell.children) - 1 - i
		end := min(max(int(math.Round(float64(before)*float64(room)/float64(saved))), used+1), room-left)
		part := area
		part.children = nil
		*size(&part) = uint16(end - used)
		if area.kind == 'h' {
			part.left += uint16(used + i)
		} else {
			part.top += uint16(used + i)
		}
		scaled, ok := scaleCell(child, part)
		if !ok {
			return layoutCell{}, false
		}
		area.children = append(area.children, scaled)
		used = end
	}
	return area, true
}

func layoutText(cell layoutCell) string {
	var text strings.Builder
	writeLegacyRestoreLayout(&text, cell)
	return fmt.Sprintf("%04x,%s", savedLayoutChecksum(text.String()), text.String())
}

// fitWindows gives every window of a snapshot this size, or the next multiple
// of it in which each of its panes has room.
func (s Snapshot) fitWindows(width, height uint16) (Snapshot, error) {
	s.Windows, s.Panes = slices.Clone(s.Windows), slices.Clone(s.Panes)
	for i := range s.Windows {
		window := &s.Windows[i]
		saved, err := parseSavedLayout(window.Layout)
		if err != nil {
			return Snapshot{}, err
		}
		fitted, ok := layoutCell{}, false
		for size := uint16(1); !ok; size *= 2 {
			if width > math.MaxUint16/2/size || height > math.MaxUint16/2/size {
				return Snapshot{}, errLayout
			}
			fitted, ok = scaleLayout(saved.tiled, width*size, height*size)
		}
		window.Layout, window.VisibleLayout = layoutText(fitted), layoutText(fitted)
		window.Width, window.Height = uint64(fitted.width), uint64(fitted.height)
		cells := make(map[string]layoutCell)
		for _, cell := range layoutLeaves(fitted) {
			cells[savedPaneID(cell.pane)] = cell
		}
		for p := range s.Panes {
			if cell, found := cells[s.Panes[p].ID]; found && s.Panes[p].Window == window.ID {
				pane := &s.Panes[p]
				pane.Left, pane.Top = uint64(cell.left), uint64(cell.top)
				pane.Width, pane.Height = uint64(cell.width), uint64(cell.height)
			}
		}
	}
	return s, nil
}
