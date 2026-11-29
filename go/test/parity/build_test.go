package parity

import (
	"os/exec"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// buildGoBinary builds the replacement CLI in the same flavor as this test
// binary, so a nativecompat run compares the nativecompat executable.
func buildGoBinary(t *testing.T, output string) {
	t.Helper()
	args := []string{"build"}
	if flavor.NativeCompatible {
		args = append(args, "-tags", "nativecompat")
	}
	args = append(args, "-o", output, "../../cmd/tmt-go")
	if out, err := exec.CommandContext(t.Context(), "go", args...).CombinedOutput(); err != nil {
		t.Fatalf("build tmt-go: %v\n%s", err, out)
	}
}
