package parity

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// buildGoBinary builds the replacement CLI in the same flavor as this test
// binary, so a nativecompat run compares the nativecompat executable.
func buildGoBinary(t *testing.T, output string) {
	t.Helper()
	var args []string
	if flavor.NativeCompatible {
		args = append(args, "-tags", "nativecompat")
	}
	args = append(args, "-o", output, "../../cmd/tmt-go")
	if out, err := clitest.FixtureBuild(t.Context(), args...).CombinedOutput(); err != nil {
		t.Fatalf("build tmt-go: %v\n%s", err, out)
	}
}
