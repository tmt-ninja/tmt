package cli

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

// Native extension_install_command/repair.rs :47-51 prints the retained
// release with value::home_path: below HOME it reads from ~, elsewhere it is
// the path as it is. The JSON member keeps the absolute path on both sides.
func TestRepairNamesTheKeptReleaseFromHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, row := range []struct{ path, want string }{
		{filepath.Join(home, ".local", "lib", "tmt-ops", "releases", "x"), "Kept damaged release at ~/.local/lib/tmt-ops/releases/x\n"},
		{"/opt/tmt/lib/tmt-ops/releases/x", "Kept damaged release at /opt/tmt/lib/tmt-ops/releases/x\n"},
	} {
		var out bytes.Buffer
		report := localExtensionInstallReport{repair: true, changed: true, product: "ops", version: "1.0.0", retained: &row.path}
		if err := report.Human(&out); err != nil || !strings.HasSuffix(out.String(), row.want) {
			t.Errorf("human = %q (%v), want it to end with %q", out.String(), err, row.want)
		}
	}
}
