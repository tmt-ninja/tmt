package ops

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestProviderStyleAcrossBoardLooks(t *testing.T) {
	for _, theme := range boardLooks() {
		look := theme.look
		for driver, want := range map[string]tui.Style{
			"Claude": look.role(clistyle.RoleWaiting),
			"codex":  tui.NewStyle(),
			"AGY":    look.role(clistyle.RoleAccent),
			"other":  look.role(clistyle.RoleDim),
			"":       look.role(clistyle.RoleDim),
		} {
			if got := providerStyle(look, driver); got != want {
				t.Errorf("%s provider %q: got %+v, want %+v", theme.name, driver, got, want)
			}
		}
	}
}
