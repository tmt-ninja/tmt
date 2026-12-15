package clistyle

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

// paintGoldenThemes cover every base and every kind of override.
var paintGoldenThemes = []map[string]string{{}, {"base": "tmt"}, {"base": "tmt-light"}, {"base": "terminal"}, {"base": "mono"},
	{"accent": "#ff8800", "selection": "#203040", "muted": "bright black", "keycap": "blue", "text": "bold", "dim": "default", "link": "reverse"}}

func paintGolden(t *testing.T) string {
	t.Helper()
	var out strings.Builder
	for i, setting := range paintGoldenThemes {
		theme, err := ParseTheme("theme", setting)
		if err != nil {
			t.Fatal(err)
		}
		for role := range len(roleStyles) {
			for _, depth := range []Depth{NoColor, ANSI16, TrueColor} {
				out.WriteString(strconv.Itoa(i) + " " + Role(role).String() + " " + strconv.Itoa(int(depth)) + " " +
					strconv.Quote(theme.Paint(Role(role), depth, "x")) + " " + strconv.Quote(theme.Paint(Role(role), depth, "")) + "\n")
			}
		}
	}
	return out.String()
}

// The CLI's painted bytes for every theme, role and depth. The golden was
// written by Paint before it was rebuilt on Ink (#7784, base 859643d215).
func TestPaintKeepsItsBytes(t *testing.T) {
	want, err := os.ReadFile("testdata/paint_golden.txt")
	if err != nil {
		t.Fatal(err)
	}
	if got := paintGolden(t); got != string(want) {
		t.Fatalf("Paint output changed:\n%s", got)
	}
}
