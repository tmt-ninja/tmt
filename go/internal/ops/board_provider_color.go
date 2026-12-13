package ops

import (
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// providerStyle colors charts and per-provider numbers by driver ID.
// Codex and identities without a driver keep the surrounding foreground.
func providerStyle(look Look, provider string) tui.Style {
	switch strings.ToLower(provider) {
	case "claude":
		return look.role(clistyle.RoleWaiting)
	case "", "codex":
		return tui.NewStyle()
	case "agy":
		return look.role(clistyle.RoleAccent)
	default:
		return look.role(clistyle.RoleDim)
	}
}
