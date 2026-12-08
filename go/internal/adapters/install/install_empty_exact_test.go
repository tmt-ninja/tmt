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
	// Then the channel is asked, still before any fetch (:521-525).
	for _, row := range []struct {
		exact   string
		channel release.NativeChannel
	}{{"1.2.3", release.NativeAlpha}, {"1.2.4-alpha.1", release.NativeStable}, {"1.2.4-beta.1", release.NativeAlpha}, {"1.2.4-beta.1", release.NativeStable}, {"1.2.3", ""}} {
		_, err := installPublishedExtension(t.Context(), "ops", prefix, &row.exact, row.channel, "1000.0.0", nil, nil, false, nil)
		if err == nil || err.Error() != "The selected version does not belong to the selected channel." {
			t.Errorf("--to %q --channel %q = %v", row.exact, row.channel, err)
		}
	}
	_, err := installPublishedExtension(t.Context(), "ops", prefix, nil, release.NativeAlpha, "1000.0.0", nil, nil, false, nil)
	if err == nil || err.Error() == "Select a valid exact version or unpin, not both." {
		t.Errorf("without --to = %v", err)
	}
}
