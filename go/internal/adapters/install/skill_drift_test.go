package install

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// TestInspectLocalDriftMatchesNativeReadOnlyScan pins native
// skill_installation/drift.rs
// missing_and_current_targets_are_quiet_while_legacy_and_modified_links_are_reported_once:
// missing and current targets are quiet, corrupt intents are never read, and
// a legacy target plus a modified shared link are each reported once, in
// provider order, without any write.
func TestInspectLocalDriftMatchesNativeReadOnlyScan(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	userHome := filepath.Join(base, "home")
	if err := os.Mkdir(userHome, 0o700); err != nil {
		t.Fatal(err)
	}
	root := home.Root{Dir: filepath.Join(base, "global")}
	getenv := func(string) string { return "" }
	inspect := func() []string {
		t.Helper()
		drift, err := InspectLocalDrift(root, userHome, base, getenv)
		if err != nil {
			t.Fatal(err)
		}
		return drift
	}
	if drift := inspect(); len(drift) != 0 {
		t.Fatalf("missing targets drift = %q", drift)
	}
	if _, err := os.Lstat(root.Dir); !os.IsNotExist(err) {
		t.Fatalf("inspection created the global directory: %v", err)
	}

	if err := os.Mkdir(root.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	generation, err := skills.Install(root)
	if err != nil {
		t.Fatal(err)
	}
	claudeSkills := filepath.Join(userHome, ".claude", "skills")
	shared := filepath.Join(userHome, ".agents", "skills")
	for _, directory := range []string{claudeSkills, shared} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, name := range skills.Names() {
			if err := os.Symlink(filepath.Join(generation, name), filepath.Join(directory, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if drift := inspect(); len(drift) != 0 {
		t.Fatalf("current links drift = %q", drift)
	}

	// Deliberately corrupt intents: passive inspection must not read them.
	intents := filepath.Join(root.Dir, intentName)
	if err := os.WriteFile(intents, []byte("invalid"), 0o600); err != nil {
		t.Fatal(err)
	}
	modified := filepath.Join(shared, skills.Names()[0])
	if err := os.Remove(modified); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(userHome, "missing"), modified); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(userHome, ".claude", "commands", "team.md")
	if err := os.MkdirAll(filepath.Dir(legacy), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte("legacy user content"), 0o600); err != nil {
		t.Fatal(err)
	}
	if drift := inspect(); !slices.Equal(drift, []string{legacy, modified}) {
		t.Fatalf("drift = %q, want legacy then modified once", drift)
	}
	if data, _ := os.ReadFile(legacy); string(data) != "legacy user content" {
		t.Fatalf("legacy content changed: %q", data)
	}
	if link, _ := os.Readlink(modified); link != filepath.Join(userHome, "missing") {
		t.Fatalf("modified link changed: %q", link)
	}
	if data, _ := os.ReadFile(intents); string(data) != "invalid" {
		t.Fatalf("intents changed: %q", data)
	}
}
