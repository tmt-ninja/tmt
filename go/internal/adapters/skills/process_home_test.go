package skills

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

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

// The skills inventory finds a provider's roots below the process home when
// HOME is unset or empty (native skill_installation/providers.rs :29-47,
// env::home_dir). os.UserHomeDir failed there and the inventory with it.
func TestInventoryRootsStartFromTheProcessHomeWithoutHOME(t *testing.T) {
	for name, unset := range map[string]bool{"HOME unset": true, "HOME empty": false} {
		t.Run(name, func(t *testing.T) {
			account := standInAccountHome(t, unset)
			t.Setenv("CODEX_HOME", "")
			driver := "codex"
			roots, _, err := inventoryRoots(t.TempDir(), &driver, "")
			if err != nil || len(roots) == 0 || roots[0].path != filepath.Join(account, ".agents", "skills") {
				t.Fatalf("roots = %+v, %v; want the first below %s", roots, err, account)
			}
		})
	}
}
