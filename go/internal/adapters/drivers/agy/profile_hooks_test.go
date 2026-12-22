package agy

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

// An isolated profile has its own hooks file and transcripts. Consent to read
// usage stays the person's choice for agy.
func TestAgyObserversFollowTheProfile(t *testing.T) {
	base := t.TempDir()
	previous := processHome
	t.Cleanup(func() { processHome = previous })
	processHome = func() (string, error) { return filepath.Join(base, "home"), nil }
	profile := filepath.Join(base, "state", home.ProfilesDirectory, "worker", "agy")
	if err := os.MkdirAll(filepath.Join(profile, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	const command = `{"type":"command","command":"'/private/example/tmt' __hook agy","timeout":3}`
	if err := os.WriteFile(filepath.Join(profile, "config", "hooks.json"),
		[]byte(`{"tmt":{"Stop":[`+command+`],"SessionStart":[`+command+`]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	selected := []string{"--gemini_dir=" + profile, "--no-server", "-p", "hi"}
	t.Setenv("ANTIGRAVITY_APP_DATA_DIR", "")
	if HasSetupStopObserver() || SeatHasStopObserver("") || LaunchHasStartObserver(nil) {
		t.Error("the profile's hooks count for the person's own agy")
	}
	if !LaunchHasStartObserver(selected) || !SeatHasStopObserver(profile) {
		t.Error("the profile's hooks are not seen from outside it")
	}
	if LaunchHasStartObserver([]string{"-p", "--gemini_dir=" + profile}) {
		t.Error("a prompt selected a profile")
	}
	data := filepath.Join(profile, "antigravity-cli")
	t.Setenv("ANTIGRAVITY_APP_DATA_DIR", data)
	if !HasSetupStopObserver() || SeatHasStopObserver("") {
		t.Error("inside the profile, its own hooks and the person's are confused")
	}
	if brain, ok := agyUsageRoot(home.Root{Dir: t.TempDir()}); !ok || brain != filepath.Join(data, "brain") {
		t.Errorf("usage root = %q, %t", brain, ok)
	}
	// A data directory the person chose is not a profile.
	t.Setenv("ANTIGRAVITY_APP_DATA_DIR", filepath.Join(base, "elsewhere", "antigravity-cli"))
	if HasSetupStopObserver() {
		t.Error("a chosen data directory replaced the person's hooks file")
	}
}
