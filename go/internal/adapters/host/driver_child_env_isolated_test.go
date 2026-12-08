//go:build !nativecompat

package host

import (
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// The isolated build's root is not native's: a driver is given this root
// explicitly (home.ChildEnv) besides the guard.
func TestDriverChildEnvPinsTheIsolatedRoot(t *testing.T) {
	child := driverChildEnv([]string{"TMT_HOME=/callers", home.EnvHome + "=/callers", "PATH=/bin"}, home.Root{Dir: "/resolved"})
	for _, want := range []string{"TMT_HOME=/resolved", home.EnvHome + "=/resolved", "PATH=/bin", driverprotocol.CallEnv + "=1"} {
		if !slices.Contains(child, want) {
			t.Errorf("child %v lacks %s", child, want)
		}
	}
	if slices.Contains(child, "TMT_HOME=/callers") || slices.Contains(child, home.EnvHome+"=/callers") {
		t.Errorf("child %v keeps the caller's root", child)
	}
}
