package install

import (
	"os"
	"path/filepath"
	"testing"
)

// Native creates an owner's skill directory with the process default mode
// (skill_installation/assets.rs :244-249, fs::create_dir: 0755 under the
// usual umask). Run 47970902515 showed Go's as drwx------ and native's as
// drwxr-xr-x in the same world.
func TestOwnedSkillSnapshotDirectoryIsWorldReadableAsNative(t *testing.T) {
	state, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	skill := OwnedSkill{Name: "ops-test", Files: []SkillFile{{Path: "SKILL.md", Content: "x"}}}
	if err := materializeOwnedSkill(state, "ops", "abc", skill); err != nil {
		t.Fatal(err)
	}
	info, err := state.Lstat(filepath.Join(skillAssetDir, "owners", "ops", "abc", "ops-test"))
	if err != nil || info.Mode().Perm() != 0755 {
		t.Fatalf("%v %v, want drwxr-xr-x", info.Mode(), err)
	}
}
