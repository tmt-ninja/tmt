package drivers

import (
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// Both tables follow native tmt-core driver/descriptor.rs ALL: the adapter's
// nativeDrivers (hook class) and core's hue column must name the same drivers
// in the same order, so neither can gain or lose one alone.
func TestNativeDriversAndCoreHuesNameTheSameDrivers(t *testing.T) {
	executables := NativeExecutables()
	if hues := core.BuiltinDriverNames(); !slices.Equal(executables[:], hues) {
		t.Fatalf("nativeDrivers = %v, core hue column = %v", executables, hues)
	}
}
