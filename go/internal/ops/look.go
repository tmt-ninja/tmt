package ops

import (
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// lookRole is look.rs role: a design token, or a color name Squad accepted
// before tokens, kept as its token.
func lookRole(name string) (clistyle.Role, bool) {
	if role, ok := clistyle.ParseRole(name); ok {
		return role, true
	}
	switch name {
	case "red":
		return clistyle.RoleBlocked, true
	case "amber":
		return clistyle.RoleWaiting, true
	case "green":
		return clistyle.RoleWorking, true
	case "blue":
		return clistyle.RoleAccent, true
	case "cyan":
		return clistyle.RoleLink, true
	case "magenta":
		return clistyle.RoleReview, true
	}
	return 0, false
}

// lookKnown: `default` (no color) or a token a user may name.
func lookKnown(name string) bool {
	_, ok := lookRole(name)
	return name == "default" || ok
}

// lookNames lists what a color setting accepts, for error messages.
func lookNames() string {
	var tokens []string
	for role := clistyle.RoleText; role <= clistyle.RoleConversation; role++ {
		tokens = append(tokens, role.String())
	}
	return "default or a token (" + strings.Join(tokens, ", ") + "); red, amber, green, blue, cyan and magenta still work"
}

// linkScheme is links.rs scheme: a custom URL scheme name.
func linkScheme(name string) bool {
	if name == "" {
		return false
	}
	for i, b := range []byte(name) {
		if !(b >= 'a' && b <= 'z' || i > 0 && (b >= '0' && b <= '9' || b == '+' || b == '-' || b == '.')) {
			return false
		}
	}
	return true
}
