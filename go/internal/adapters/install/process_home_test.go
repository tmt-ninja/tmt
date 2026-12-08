package install

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// The variable every site of this package asks IS the one owner. A guarded
// test may not read the account's entry, so the rows below stand in for it.
func TestProcessHomeIsTheOneOwner(t *testing.T) {
	if reflect.ValueOf(processHome).Pointer() != reflect.ValueOf(invoke.HomeDir).Pointer() {
		t.Fatal("the process home is not invoke.HomeDir")
	}
}

// standInAccountHome answers for the account's entry while HOME is unset or
// empty, the two states in which os.UserHomeDir failed.
func standInAccountHome(t *testing.T, unset bool) string {
	t.Helper()
	account, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	previous := processHome
	t.Cleanup(func() { processHome = previous })
	processHome = func() (string, error) {
		if home, _ := invoke.LookupEnv("HOME"); home != "" {
			return home, nil
		}
		return account, nil
	}
	t.Setenv("HOME", "")
	if unset {
		if err := os.Unsetenv("HOME"); err != nil {
			t.Fatal(err)
		}
	}
	return account
}

// Native reads the home with std::env::home_dir at every site this package
// ports (config/paths.rs :102, :160; skill_installation/providers.rs :32;
// native_install/online.rs :56; the display sites of tmt-cli): HOME when it
// is set and not empty, otherwise the account's entry. invoke.HomeDir is
// its one owner here. os.UserHomeDir is HOME alone and fails without it, so
// no file of this package may ask it, directly or through invoke.
func TestNoFileAsksTheHomeVariableAlone(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("package files: %v, %v", files, err)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		body, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for number, line := range strings.Split(string(body), "\n") {
			if strings.Contains(line, "UserHomeDir(") {
				t.Errorf("%s:%d asks os.UserHomeDir: %s", name, number+1, strings.TrimSpace(line))
			}
		}
	}
}

// Provider detection starts from the process home when HOME is unset or
// empty (native ProviderEnvironment::capture, skill_installation/
// providers.rs :29-47). The read-only setup status is the route held here:
// it names Claude's settings below the stand-in account home, where
// os.UserHomeDir failed the whole command. Every provider override is
// emptied, so nothing outside the test's directories is looked at.
func TestSetupStatusStartsFromTheProcessHomeWithoutHOME(t *testing.T) {
	for name, unset := range map[string]bool{"HOME unset": true, "HOME empty": false} {
		t.Run(name, func(t *testing.T) {
			account := standInAccountHome(t, unset)
			for _, key := range []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME", "GEMINI_CLI_HOME", "PI_CODING_AGENT_DIR",
				"OPENCODE_CONFIG_DIR", "ANTIGRAVITY_APP_DATA_DIR", "XDG_CONFIG_HOME"} {
				t.Setenv(key, "")
			}
			rows, err := ReadSetupStatus(home.Root{Dir: filepath.Join(account, "state")}, "claude")
			if err != nil || len(rows) != 1 || rows[0].SettingsPath != filepath.Join(account, ".claude", "settings.json") {
				t.Fatalf("setup status = %+v, %v; want Claude's settings below %s", rows, err, account)
			}
		})
	}
}
