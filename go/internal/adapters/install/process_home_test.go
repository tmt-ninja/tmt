package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
