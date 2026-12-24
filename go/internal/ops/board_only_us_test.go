package ops

import (
	"strings"
	"testing"
)

// The list shows an agent's state and unread count. The chat header has them
// only on a screen without the list, and there the count still opens Unread.
func TestHeaderKeepsStateAndUnreadWithoutTheList(t *testing.T) {
	frozenNowMS = 1_791_600_000_000
	t.Cleanup(func() { frozenNowMS = 0 })
	for _, size := range [][2]uint16{{60, 8}, {80, 8}, {160, 36}} {
		var canvas sceneCanvas
		a := sceneCaseAt(t, "unread-core-capture", boardLooks()[0].look, size)
		b := canvas.blank(size)
		a.renderFrame(b)
		header := ""
		for _, line := range frameText(b) {
			if strings.Contains(line, "^O") {
				header = line
			}
		}
		want := !a.listShown
		if want != (size[1] == 8) || header == "" {
			t.Fatalf("%v: list shown %v, header %q", size, a.listShown, header)
		}
		if strings.Contains(header, "● working") != want || strings.Contains(header, "◆ 1") != want {
			t.Errorf("%v: header %q", size, header)
		}
	}
}
