package ops

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// boardLooks are the recorder's four looks.
func boardLooks() []struct {
	name string
	look Look
} {
	theme := func(base clistyle.ThemeBase) clistyle.Theme {
		parsed, _ := clistyle.ParseTheme("look", map[string]string{"base": map[clistyle.ThemeBase]string{
			clistyle.ThemeDark: "tmt", clistyle.ThemeLight: "tmt-light", clistyle.ThemeTerminal: "terminal"}[base]})
		return parsed
	}
	return []struct {
		name string
		look Look
	}{
		{"tmt", Look{theme(clistyle.ThemeDark), clistyle.TrueColor}},
		{"tmt-light", Look{theme(clistyle.ThemeLight), clistyle.TrueColor}},
		{"terminal", Look{theme(clistyle.ThemeTerminal), clistyle.ANSI16}},
		{"NO_COLOR", Look{theme(clistyle.ThemeDark), clistyle.NoColor}},
	}
}

func TestOpeningFramesMatchTheNativeBoard(t *testing.T) {
	t.Parallel()
	activity := TabActivity
	terminal := boardLooks()[2].look.Theme
	for _, look := range []struct {
		name string
		look Look
	}{{"terminal", Look{terminal, clistyle.ANSI16}}, {"NO_COLOR", Look{terminal, clistyle.NoColor}}} {
		for _, scene := range []struct {
			state string
			tab   *OpsTab
		}{{"opening-cold", nil}, {"opening-reload", &activity}} {
			for _, size := range [][2]uint16{{160, 36}, {100, 24}, {60, 8}} {
				buffer := tui.EmptyBuffer(tui.NewRect(0, 0, size[0], size[1]))
				paintOpening(buffer, look.look, scene.tab)
				assertFrame(t, scene.state, look.name, buffer)
			}
		}
	}
}
