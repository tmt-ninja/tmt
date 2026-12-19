//go:build (darwin || linux) && nativecompat && !trial

package install

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
)

func gateInstallCheck(t *testing.T, archive, manifest, target string, refusal error) {
	t.Helper()
	// The same archive installs through the offline entry point only when the
	// gate passes: a refusal leaves the prefix untouched.
	prefix := filepath.Join(t.TempDir(), "prefix")
	if _, err := InstallOfflineCLI(t.Context(), archive, manifest, prefix, target, release.NativeAlpha, false, false); !errors.Is(err, refusal) {
		t.Fatalf("offline install passed the gate refusal: %v", err)
	}
	if entries, _ := os.ReadDir(prefix); len(entries) != 0 {
		names := []string{}
		for _, e := range entries {
			names = append(names, e.Name())
		}
		sort.Strings(names)
		t.Fatalf("a refused archive wrote %v", names)
	}
}
