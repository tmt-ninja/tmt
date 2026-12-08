package install

import (
	"os"
	"path/filepath"
	"testing"
)

// Native creates an owner's skill directory with the process default mode
// (skill_installation/owned.rs :431-445, fs::create_dir_all: 0755 under the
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
	// The umask of the host applies to both: compare with a directory made
	// 0755 here, which is drwxr-xr-x under the usual umask.
	if err := state.Mkdir("reference", 0755); err != nil {
		t.Fatal(err)
	}
	reference, err := state.Lstat("reference")
	if err != nil {
		t.Fatal(err)
	}
	info, err := state.Lstat(filepath.Join(skillAssetDir, "owners", "ops", "abc", "ops-test"))
	if err != nil || info.Mode().Perm() != reference.Mode().Perm() {
		t.Fatalf("%v %v, want %v", info.Mode(), err, reference.Mode())
	}
}
