package cli

import (
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

// driverToken is native driver_style.rs token: a driver's address display
// token, from its declared hue. A neutral hue and a driver that is not
// built in render dimmed.
func driverToken(driver string) clistyle.Token {
	hue, _ := core.BuiltinDriverHue(driver)
	var role clistyle.Role
	switch hue {
	case core.DriverHueMagenta:
		role = clistyle.RoleReview
	case core.DriverHueCyan:
		role = clistyle.RoleLink
	case core.DriverHueAmber:
		role = clistyle.RoleWaiting
	case core.DriverHueGreen:
		role = clistyle.RoleWorking
	default:
		return clistyle.DriverToken(nil)
	}
	return clistyle.DriverToken(&role)
}
