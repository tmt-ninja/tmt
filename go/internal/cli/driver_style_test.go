package cli

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// Native cli/src/driver_style.rs:11-24: Magenta Review, Cyan Link, Amber
// Waiting, Green Working, Neutral and unknown dimmed, looked up ignoring
// ASCII case. Today's hues make claude Waiting and codex Working.
func TestDriverTokenFollowsTheDeclaredHueLikeNative(t *testing.T) {
	waiting, working := clistyle.RoleWaiting, clistyle.RoleWorking
	dim := clistyle.DriverToken(nil)
	for driver, want := range map[string]clistyle.Token{
		"claude":        clistyle.DriverToken(&waiting),
		"Claude":        clistyle.DriverToken(&waiting),
		"codex":         clistyle.DriverToken(&working),
		"gemini":        dim,
		"agy":           dim,
		"pi":            dim,
		"opencode":      dim,
		"muse":          dim,
		"cursor-agent":  dim,
		"fixture-agent": dim,
		"":              dim,
	} {
		if got := driverToken(driver); got != want {
			t.Errorf("driverToken(%q) = %v, want %v", driver, got, want)
		}
	}
	if dim == clistyle.DriverToken(&waiting) || clistyle.DriverToken(&waiting) == clistyle.DriverToken(&working) {
		t.Fatal("the driver tokens are not distinct")
	}
	// Colour only: without colour every driver address is the same plain text.
	plain := clistyle.Terminal{Depth: clistyle.NoColor}
	for _, driver := range []string{"claude", "codex", "pi"} {
		if got := plain.Paint(driverToken(driver), "claude:%1"); got != "claude:%1" {
			t.Errorf("uncoloured %s address = %q", driver, got)
		}
	}
}
