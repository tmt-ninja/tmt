package agy

import (
	"reflect"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Native finds Agy's settings below ProviderEnvironment's home (drivers/
// agy.rs config_root :56-58, app_data_dir :60-65), which is env::home_dir of
// the process: the account's entry when HOME is unset or empty
// (skill_installation/providers.rs :29-47). Without HOME Go answered "no
// observer" and "no consent".
func TestAgySettingsAreFoundBelowTheProcessHomeWithoutHOME(t *testing.T) {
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
	config := filepath.Join(account, ".gemini", "config")
	if err := os.MkdirAll(config, 0700); err != nil {
		t.Fatal(err)
	}
	const hooks = `{"tmt":{"Stop":[{"type":"command","command":"'/private/example/tmt' __hook agy","timeout":3}]}}`
	if err := os.WriteFile(filepath.Join(config, "hooks.json"), []byte(hooks), 0600); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]*string{"HOME unset": nil, "HOME empty": new("")} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("HOME", "")
			if value == nil {
				os.Unsetenv("HOME")
			}
			t.Setenv("ANTIGRAVITY_APP_DATA_DIR", "")
			if !HasSetupStopObserver() {
				t.Error("the owned Stop observer below the process home is not seen")
			}
			brain, consented := agyUsageRoot(home.Root{Dir: t.TempDir()})
			if want := filepath.Join(account, ".gemini", "antigravity-cli", "brain"); !consented || brain != want {
				t.Errorf("usage root = %q, %t; want %q below the process home", brain, consented, want)
			}
		})
	}
}
