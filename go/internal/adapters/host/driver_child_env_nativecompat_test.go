//go:build nativecompat

package host

import (
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Native starts a host driver through /usr/bin/env, which "only adds the
// guard to core's environment" (driver_protocol/process.rs invoke :276-296):
// TMT_HOME is the caller's or absent, never a root this process resolved.
func TestDriverChildEnvIsTheCallersWithTheGuardAsNative(t *testing.T) {
	root := home.Root{Dir: "/resolved"}
	guard := driverprotocol.CallEnv + "=1"
	for _, caller := range [][]string{
		{"TMT_HOME=/callers", "PATH=/bin"},
		{"TMT_HOME=", "PATH=/bin"},
		{"PATH=/bin"},
	} {
		want := append(slices.Clone(caller), guard)
		if child := driverChildEnv(caller, root); !slices.Equal(child, want) {
			t.Errorf("caller %v: child %v, want %v", caller, child, want)
		}
	}
}
