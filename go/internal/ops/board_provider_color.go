package ops

import (
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// providerStyle colors charts and per-provider numbers from Core's listing.
func providerStyle(look Look, hue string) tui.Style {
	switch hue {
	case "amber":
		return look.role(clistyle.RoleWaiting)
	case "green":
		return tui.NewStyle()
	case "cyan":
		return look.role(clistyle.RoleAccent)
	default:
		return look.role(clistyle.RoleDim)
	}
}

// The member chip keeps the original inventory colors and solid fill.
func memberChipRole(hue string, fallback clistyle.Role) clistyle.Role {
	switch hue {
	case "magenta":
		return clistyle.RoleReview
	case "cyan":
		return clistyle.RoleLink
	case "amber":
		return clistyle.RoleWaiting
	case "green":
		return clistyle.RoleWorking
	case "neutral":
		return clistyle.RoleMuted
	default:
		return fallback
	}
}
