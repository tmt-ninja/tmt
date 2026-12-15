package tui

import (
	"strconv"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// paintedStyle reads the cell style back from one Paint result's SGR.
func paintedStyle(t *testing.T, painted string) Style {
	t.Helper()
	if !strings.HasPrefix(painted, "\x1b[") {
		return NewStyle()
	}
	end := strings.IndexByte(painted, 'm')
	var nums []int
	for _, p := range strings.Split(painted[2:end], ";") {
		n, err := strconv.Atoi(p)
		if err != nil {
			t.Fatalf("SGR %q", painted)
		}
		nums = append(nums, n)
	}
	if len(nums) == 5 && (nums[0] == 38 || nums[0] == 48) && nums[1] == 2 {
		color := RGBColor(uint8(nums[2]), uint8(nums[3]), uint8(nums[4]))
		if nums[0] == 48 {
			return NewStyle().WithBg(color)
		}
		return NewStyle().WithFg(color)
	}
	if len(nums) != 1 {
		t.Fatalf("SGR %q has %d codes", painted, len(nums))
	}
	return sgrStyle(nums[0])
}

// A screen cell carries exactly the paint the CLI writes for the same
// role, for every base, kind of override and depth.
func TestScreenStyleIsWhatPaintWrites(t *testing.T) {
	settings := []map[string]string{{}, {"base": "tmt"}, {"base": "tmt-light"}, {"base": "terminal"}, {"base": "mono"},
		{"accent": "#ff8800", "selection": "#203040", "muted": "bright black", "keycap": "blue", "text": "bold", "dim": "default", "link": "reverse"}}
	for _, setting := range settings {
		theme, err := clistyle.ParseTheme("theme", setting)
		if err != nil {
			t.Fatal(err)
		}
		for role := clistyle.Role(0); role.String() != ""; role++ {
			for _, depth := range []clistyle.Depth{clistyle.NoColor, clistyle.ANSI16, clistyle.TrueColor} {
				want := paintedStyle(t, theme.Paint(role, depth, "x"))
				if got := ScreenStyle(theme, role, depth); got != want {
					t.Fatalf("%v %s depth %d: screen %+v, paint %+v", setting, role, depth, got, want)
				}
			}
		}
	}
	allocs := testing.AllocsPerRun(100, func() {
		ScreenStyle(clistyle.Theme{}, clistyle.RoleAccent, clistyle.TrueColor)
	})
	if allocs != 0 {
		t.Fatalf("ScreenStyle allocates %.0f times; it should read the resolved ink", allocs)
	}
}
