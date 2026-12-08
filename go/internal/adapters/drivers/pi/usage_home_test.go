package pi

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// Native finds Pi's sessions below ProviderEnvironment's home (drivers/pi.rs
// agent_dir :50-60, sessions_root :62-64), which is env::home_dir of the
// process: the account's entry when HOME is unset or empty
// (skill_installation/providers.rs :29-47). Without HOME Go failed.
func TestPiSessionsAreFoundBelowTheProcessHomeWithoutHOME(t *testing.T) {
	// The home these sites ask is the one owner of Rust's env::home_dir;
	// the rest of the row stands in for the account's entry, which a
	// guarded test may not read.
	if reflect.ValueOf(processHome).Pointer() != reflect.ValueOf(invoke.HomeDir).Pointer() {
		t.Error("the process home is not invoke.HomeDir")
	}
	account := t.TempDir()
	previous := processHome
	t.Cleanup(func() { processHome = previous })
	processHome = func() (string, error) { return account, nil }
	for name, tc := range map[string]struct {
		unset    bool
		agentDir string
		want     string
	}{
		"HOME unset":                {unset: true, want: filepath.Join(account, ".pi", "agent", "sessions")},
		"HOME empty":                {want: filepath.Join(account, ".pi", "agent", "sessions")},
		"HOME empty, a tilde":       {agentDir: "~", want: filepath.Join(account, "sessions")},
		"HOME empty, below a tilde": {agentDir: "~/pi", want: filepath.Join(account, "pi", "sessions")},
		"HOME empty, an absolute":   {agentDir: "/opt/pi", want: "/opt/pi/sessions"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("HOME", "")
			if tc.unset {
				os.Unsetenv("HOME")
			}
			t.Setenv("PI_CODING_AGENT_DIR", tc.agentDir)
			if got, err := piSessionsRoot(); err != nil || got != tc.want {
				t.Errorf("sessions root = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}
