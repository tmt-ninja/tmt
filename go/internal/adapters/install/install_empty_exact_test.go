package install

import (
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// Native's extension install passes --to on as written, an empty one
// included (extension_install_command/install.rs), and a fresh install
// parses it before anything is fetched (native_install/online.rs :514-519):
// "Select a valid exact version or unpin, not both.". No --to is another
// thing: it goes on to the channel's latest release.
func TestFreshExtensionInstallRefusesAnEmptyOrInvalidExactVersion(t *testing.T) {
	if flavor.Trial {
		t.Skip("the trial flavor refuses every installation first")
	}
	prefix := filepath.Join(t.TempDir(), "prefix")
	for _, exact := range []string{"", "latest", "1.2"} {
		_, err := installPublishedExtension(t.Context(), "ops", prefix, &exact, release.NativeAlpha, "1000.0.0", nil, nil, false, nil)
		if err == nil || err.Error() != "Select a valid exact version or unpin, not both." {
			t.Errorf("--to %q = %v", exact, err)
		}
	}
	_, err := installPublishedExtension(t.Context(), "ops", prefix, nil, release.NativeAlpha, "1000.0.0", nil, nil, false, nil)
	if err == nil || err.Error() == "Select a valid exact version or unpin, not both." {
		t.Errorf("without --to = %v", err)
	}
}
