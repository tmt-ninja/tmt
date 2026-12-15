package tui

import "testing"

// nestedScene alternates rows and columns depth levels deep, each with two
// growing children, down to text leaves.
func nestedScene(t *testing.T, depth int) SceneNode {
	t.Helper()
	var build func(level int) string
	build = func(level int) string {
		if level == depth {
			return "<tmt-text class='grow'>leaf text</tmt-text>"
		}
		tag := "tmt-row"
		if level%2 == 1 {
			tag = "tmt-col"
		}
		inner := build(level+1) + build(level+1)
		return "<" + tag + " class='grow gap-1'>" + inner + "</" + tag + ">"
	}
	return literalScene(t, "class='flex-col'", build(0))
}

// Layout measures each text leaf a bounded number of times however deep
// the tree is: a node's measure for the same inputs is computed once per
// pass (Taffy's per-node cache), never once per ancestor's probe.
func TestLayoutMeasuresEachLeafABoundedNumberOfTimes(t *testing.T) {
	for _, depth := range []int{4, 6, 8} {
		root := nestedScene(t, depth)
		calls := 0
		cells, err := Layout(&root, [2]uint16{200, 60}, func(text string, flow TextFlow, space Space) [2]uint16 {
			calls++
			return [2]uint16{uint16(len(text)), 1}
		})
		if err != nil {
			t.Fatal(err)
		}
		leaves := 1 << depth
		if len(cells) == 0 {
			t.Fatal("no cells")
		}
		perLeaf := float64(calls) / float64(leaves)
		t.Logf("depth %d: %d leaves, %d measures (%.1f per leaf)", depth, leaves, calls, perLeaf)
		// Each leaf answers a handful of distinct probes (min, max and
		// definite sizes, then the commit): seven today, flat with depth.
		// Main measured 20, 54 and 143 per leaf at depths 4, 6 and 8.
		if perLeaf > 8 {
			t.Fatalf("depth %d: %.1f measures per leaf; the layout re-measures subtrees per ancestor", depth, perLeaf)
		}
	}
}

// MeasureText's height is exactly the number of lines TextLines builds,
// without building them.
func TestMeasureTextCountsTheLinesTextLinesBuilds(t *testing.T) {
	texts := []string{"", "word", "two words here", "a much longer sentence that wraps over several narrow lines", "wide 漢字 and emoji 👍 mixed", "trailing   spaces   ", "x\ny"}
	flows := []TextFlow{{Kind: TextFlowClip}, {Kind: TextFlowWrap}, {Kind: TextFlowClamp, Lines: 2}, {Kind: TextFlowMiddle}}
	for _, text := range texts {
		for _, flow := range flows {
			for _, width := range []uint16{0, 1, 3, 7, 12, 40} {
				got := MeasureText(text, flow, CellsSpace(width))[1]
				if want := uint16(len(TextLines(text, width, flow))); got != want {
					t.Fatalf("%q %+v width %d: measured %d lines, TextLines has %d", text, flow, width, got, want)
				}
			}
		}
	}
}

// Measuring wrapped ASCII text allocates only for escaping and the word
// scan, not for padded lines.
func TestMeasureTextDoesNotBuildLines(t *testing.T) {
	text := "a much longer sentence that wraps over several narrow lines of text"
	allocs := testing.AllocsPerRun(200, func() {
		MeasureText(text, TextFlow{Kind: TextFlowWrap}, CellsSpace(10))
	})
	t.Logf("MeasureText allocs: %.0f", allocs)
	if allocs > 4 {
		t.Fatalf("MeasureText allocates %.0f times; it builds the lines it only counts", allocs)
	}
}
