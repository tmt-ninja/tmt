//go:build darwin || linux

package install

import (
	"os"
	"path/filepath"
	"testing"
)

// Native captures PATH once (skill_installation/providers.rs capture
// :39-41): env::split_paths over the value when PATH is set, no entry when it
// is not. A PATH that is set and empty is one empty entry, which find_command
// (:188-193) resolves against the working directory. So with PATH= a provider
// command in the working directory is detected.
func TestAnEmptyPathIsTheWorkingDirectoryAsNative(t *testing.T) {
	for _, name := range []string{
		"CLAUDE_CONFIG_DIR", "CODEX_HOME", "ANTIGRAVITY_APP_DATA_DIR", "PI_CODING_AGENT_DIR", "XDG_CONFIG_HOME", "OPENCODE_CONFIG_DIR",
	} {
		t.Setenv(name, "")
	}
	userHome, cwd := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "cursor-agent"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(userHome, ".agents", "skills")

	t.Setenv("PATH", "")
	if agent := detectedOwnedSkillRoots(userHome, cwd)[shared]; agent == nil || *agent != "cursor-agent" {
		t.Errorf("PATH set and empty: %v, want cursor-agent found in the working directory", agent)
	}
	t.Setenv("PATH", t.TempDir())
	if agent := detectedOwnedSkillRoots(userHome, cwd)[shared]; agent != nil {
		t.Errorf("PATH naming another directory: %v, want no provider", *agent)
	}
}
