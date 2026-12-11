package ops

import (
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Ports of top_bar.rs tests.

var defaultLook = Look{Depth: clistyle.TrueColor}

func topBarText(buffer *tui.Buffer) string {
	var text strings.Builder
	for _, cell := range buffer.Content {
		text.WriteString(cell.Symbol)
	}
	return text.String()
}

func topBarVersion(width uint16, version bool, controls ...uint16) (string, topBarPainted) {
	area := tui.NewRect(0, 0, width, 1)
	buffer := tui.EmptyBuffer(area)
	caption := topBarCaption{}
	if version {
		caption = topBarCaption{version: ptr("5.0.0-alpha.378"), ops: ptr("0.1.0-alpha.4"), compact: ptr("alpha.378")}
	}
	if len(controls) == 1 && controls[0] == 0 {
		controls = nil
	}
	painted := paintTopBar(buffer, area, caption, &topBarAttention{online: "28"}, nil, defaultLook, controls)
	return topBarText(buffer), painted
}

func TestTopBarOptionalControlNeverClipsTheCaptionOrAttention(t *testing.T) {
	for _, width := range []uint16{60, 100} {
		text, painted := topBarVersion(width, false, 15)
		if !strings.Contains(text, "OPS / UI") || !strings.Contains(text, "✓ 28 online") || painted.control == nil || painted.control.Width != 15 {
			t.Fatal(width, text)
		}
		for x := painted.control.X; x < painted.control.Right(); x++ {
			if text := []rune(text)[x]; text != ' ' {
				t.Fatal("control area painted")
			}
		}
	}
}

func TestTopBarASecondControlYieldsBeforeTheFirstEverDoes(t *testing.T) {
	both := 0
	for width := uint16(20); width <= 200; width++ {
		alone, aloneControl := topBarVersion(width, true, 13)
		text, painted := topBarVersion(width, true, 13, 7)
		switch painted.controls {
		case 0, 1:
			if text != alone || !reflect.DeepEqual(painted.control, aloneControl.control) {
				t.Fatal(width, text, alone)
			}
		default:
			both++
			if aloneControl.control == nil || painted.control.Width != 13+1+7 {
				t.Fatal(width)
			}
		}
	}
	if both == 0 {
		t.Fatal("never both")
	}
}

func TestTopBarVersionFollowsTheMarkAndYieldsInOrder(t *testing.T) {
	if text, _ := topBarVersion(150, true, 0); !strings.HasPrefix(text, " ▚ TMT 5.0.0-alpha.378 · ops 0.1.0-alpha.4   OPS / UI") {
		t.Fatal(text)
	}
	if text, _ := topBarVersion(150, false, 0); !strings.HasPrefix(text, " ▚ TMT   OPS / UI") {
		t.Fatal(text)
	}
	area := tui.NewRect(0, 0, 150, 1)
	buffer := tui.EmptyBuffer(area)
	paintTopBar(buffer, area, topBarCaption{version: ptr("5.0.0")}, nil, nil, defaultLook, nil)
	if cell := buffer.At(7, 0); cell.Symbol != "5" || cell.Fg != defaultLook.role(clistyle.RoleMuted).Fg || buffer.At(2, 0).Fg != defaultLook.role(clistyle.RoleText).Fg {
		t.Fatal(cell)
	}
	rank := func(text string, control *tui.Rect) int {
		switch ops, full, compact := strings.Contains(text, "ops 0.1.0"), strings.Contains(text, "5.0.0-alpha.378"), strings.Contains(text, "alpha.378"); {
		case ops && full && control != nil:
			return 0
		case !ops && full && control != nil:
			return 1
		case !ops && full:
			return 2
		case !ops && !full && compact && control == nil:
			return 3
		case !ops && !full && !compact:
			return 4
		}
		t.Fatalf("not a stage: %q", text)
		return 0
	}
	stages, last := [5]int{}, 0
	for width := uint16(150); width >= 14; width-- {
		with, painted := topBarVersion(width, true, 15)
		without, _ := topBarVersion(width, false, 15)
		stage := rank(with, painted.control)
		if stage < last {
			t.Fatal(width, "stages only advance as the bar narrows")
		}
		stages[stage]++
		last = stage
		if stage < 4 {
			for _, word := range []string{"online", "OPS / UI"} {
				if strings.Contains(with, word) != strings.Contains(without, word) {
					t.Fatal(width, word)
				}
			}
		} else if strings.Join(strings.Fields(with), " ") != strings.Join(strings.Fields(without), " ") {
			t.Fatal(width, "a dropped version leaves no trace")
		}
	}
	for _, count := range stages {
		if count == 0 {
			t.Fatal(stages)
		}
	}
}
