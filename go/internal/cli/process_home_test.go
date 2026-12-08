package cli

import (
	"bytes"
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

// The data root's default is below the process home when HOME is unset or
// empty and no root is named (native config/paths.rs :160-166,
// env::home_dir). os.UserHomeDir failed there with HOME_UNKNOWN, so every
// command that needs the root failed. adapterRoot is the route held: the
// main entry, the consumption sample, the hook flush and the cutover ask the
// same variable and the same home.Resolve.
func TestTheDefaultRootStartsFromTheProcessHomeWithoutHOME(t *testing.T) {
	for name, unset := range map[string]bool{"HOME unset": true, "HOME empty": false} {
		t.Run(name, func(t *testing.T) {
			account := standInAccountHome(t, unset)
			for _, key := range []string{"TMT_HOME", "TMT_GO_HOME", "XDG_CONFIG_HOME"} {
				t.Setenv(key, "")
			}
			root, failure := adapterRoot()
			if failure != nil {
				t.Fatalf("root = %+v", failure)
			}
			if relative, err := filepath.Rel(account, root.Dir); err != nil || !filepath.IsLocal(relative) || relative == "." {
				t.Fatalf("root %q is not below the process home %q", root.Dir, account)
			}
		})
	}
}

// Paths in human output read from ~ below the process home when HOME is
// unset or empty, as native's value::home_path(path, env::home_dir()) at
// its display sites (config_command.rs :401, storage_command.rs :229).
func TestDisplayedPathsReadFromTheProcessHomeWithoutHOME(t *testing.T) {
	for name, unset := range map[string]bool{"HOME unset": true, "HOME empty": false} {
		t.Run(name, func(t *testing.T) {
			account := standInAccountHome(t, unset)
			var out bytes.Buffer
			report := configShow{paths: map[string]string{"global": filepath.Join(account, ".config", "tmt", "config.json"), "local": "/elsewhere/tmt.json"}}
			if err := report.Human(&out); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), "~/.config/tmt/config.json") || strings.Contains(out.String(), account) {
				t.Fatalf("config show = %q; want the global path read from ~", out.String())
			}
		})
	}
}
