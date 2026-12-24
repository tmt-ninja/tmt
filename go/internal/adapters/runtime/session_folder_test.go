//go:build darwin || linux

package runtime

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func TestSessionFolder(t *testing.T) {
	const session = "44444444-4444-4444-8444-444444444444"
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, other, link := filepath.Join(world, "my.project_1"), filepath.Join(world, "other"), filepath.Join(world, "link")
	config := filepath.Join(world, "claude")
	project := filepath.Join(config, "projects", claudeProject(home))
	for _, dir := range []string{home, other, project, filepath.Join(config, "projects", claudeProject(other))} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(project, session+".jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(home, link); err != nil {
		t.Fatal(err)
	}
	lookup := func(name string) (string, bool) { return config, name == "CLAUDE_CONFIG_DIR" }
	for _, test := range []struct {
		name, folder string
		driver       core.DriverName
		want         SessionPresence
	}{
		{"its own folder", home, core.DriverClaude, SessionPresent},
		{"a link to it", link, core.DriverClaude, SessionPresent},
		{"another project", other, core.DriverClaude, SessionMissing},
		{"a folder that Claude does not know", world, core.DriverClaude, SessionMissing},
		{"a relative folder", "my.project_1", core.DriverClaude, SessionUnknown},
		{"a name that Claude shortens", "/" + strings.Repeat("x", 300), core.DriverClaude, SessionUnknown},
		{"another tool", home, core.DriverCodex, SessionUnknown},
	} {
		if got := SessionFolder(t.Context(), test.driver, session, test.folder, lookup); got != test.want {
			t.Errorf("%s: %v, want %v", test.name, got, test.want)
		}
	}
	// A folder that is gone still names its conversation.
	if err := os.Remove(home); err != nil {
		t.Fatal(err)
	}
	if got := SessionFolder(t.Context(), core.DriverClaude, session, home, lookup); got != SessionPresent {
		t.Errorf("a folder that is gone: %v", got)
	}
}
