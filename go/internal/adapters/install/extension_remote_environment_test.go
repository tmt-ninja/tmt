//go:build darwin || linux

package install

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// The Remote probe's child keeps the caller's own TMT_HOME in the merged
// build (native post_upgrade.rs invoke hands on the caller's environment):
// a caller without one, or with an empty one, which is no explicit root
// (home/native_cutover.go), must not hand the child the default destination
// by name. The isolated flavor always names its root.
func TestRemoteUpgradeEnvironmentKeepsTheCallersRoot(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	for _, row := range []struct {
		name, value string
		set, handed bool
	}{
		{"unset", "", false, !flavor.NativeCompatible},
		{"empty", "", true, !flavor.NativeCompatible},
		{"explicit", root.Dir, true, true},
	} {
		t.Run(row.name, func(t *testing.T) {
			// Setenv first, so the caller's value is restored afterwards.
			t.Setenv("TMT_HOME", row.value)
			if !row.set {
				if err := os.Unsetenv("TMT_HOME"); err != nil {
					t.Fatal(err)
				}
			}
			environment, err := remoteUpgradeEnvironment(root)
			if err != nil {
				t.Fatal(err)
			}
			if got := slices.Contains(environment, "TMT_HOME="+root.Dir); got != row.handed {
				t.Fatalf("TMT_HOME=%s handed to the child = %v, want %v: %q", root.Dir, got, row.handed, environment)
			}
			// The merged build hands on exactly what the caller had: no
			// entry for none, the empty entry for an empty one (native
			// removes only the two tokens).
			if flavor.NativeCompatible {
				var homes []string
				for _, entry := range environment {
					if strings.HasPrefix(entry, "TMT_HOME=") {
						homes = append(homes, entry)
					}
				}
				var want []string
				if row.set {
					want = []string{"TMT_HOME=" + row.value}
				}
				if !slices.Equal(homes, want) {
					t.Fatalf("the child's TMT_HOME entries %q, want %q", homes, want)
				}
			}
		})
	}
}
