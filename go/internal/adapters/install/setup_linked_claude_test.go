package install

import (
	"os"
	"path/filepath"
	"testing"
)

// A Claude configuration directory that is itself a link (a dotfiles-managed
// ~/.claude) refuses plain setup before anything is read or written. This is
// Go's guard from the authorization of provider setup writes, recorded in
// PORTING as a labelled divergence: native declines only a linked parent or
// target of the mod as foreign (setup/provider_mod.rs state_for_files) and
// refuses a settings FILE that is a link; a link higher up it follows.
func TestPlainClaudeSetupRefusesALinkedConfigurationDirectory(t *testing.T) {
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real, link := filepath.Join(world, "dotfiles-claude"), filepath.Join(world, ".claude")
	if err := os.Mkdir(real, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "settings.json"), []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	want := "Refusing linked Claude setup path: " + link
	if err := confirmClaudeSetupPaths(filepath.Join(link, "settings.json")); err == nil || err.Error() != want {
		t.Fatalf("linked configuration directory = %v, want %q", err, want)
	}
	// The same directory reached without the link is admitted.
	if err := confirmClaudeSetupPaths(filepath.Join(real, "settings.json")); err != nil {
		t.Fatalf("real configuration directory refused: %v", err)
	}
	if body, err := os.ReadFile(filepath.Join(real, "settings.json")); err != nil || string(body) != "{}\n" {
		t.Fatalf("settings changed: %q, %v", body, err)
	}
}
