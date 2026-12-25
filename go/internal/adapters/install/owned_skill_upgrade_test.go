package install

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
)

// An upgrade to a release without reference files. The roots and the store are
// given, so nothing here reads HOME or reaches a provider's folder.
func TestAReleaseTakesOldSkillFilesAwayOnlyWhereNobodyChangedThem(t *testing.T) {
	const owner, name, mine = "ops", "tmt-ops", "my own words\n"
	before := OwnedSkill{Name: name, Files: []SkillFile{
		{Path: "SKILL.md", Content: "long\n"}, {Path: "references/cron.md", Content: "cron\n"}, {Path: "references/keys.md", Content: "keys\n"},
	}}
	after := OwnedSkill{Name: name, Files: []SkillFile{{Path: "SKILL.md", Content: "short\n"}}}
	write := func(t *testing.T, path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, test := range []struct {
		name   string
		change func(t *testing.T, target string)
		kept   string // a file in the kept copy that has to hold the person's words
	}{
		{"unchanged", func(*testing.T, string) {}, ""},
		{"an edited reference", func(t *testing.T, target string) { write(t, filepath.Join(target, "references/cron.md"), mine) }, "references/cron.md"},
		{"an added file", func(t *testing.T, target string) { write(t, filepath.Join(target, "references/team.md"), mine) }, "references/team.md"},
		{"a folder of their own", func(t *testing.T, target string) {
			if err := os.Remove(target); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(target, "references/cron.md"), mine)
		}, "references/cron.md"},
	} {
		t.Run(test.name, func(t *testing.T) {
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			store, root := filepath.Join(world, "state"), filepath.Join(world, "agent", "skills")
			assets, target := filepath.Join(store, skillAssetDir), filepath.Join(root, name)
			for _, dir := range []string{store, root} {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			state, err := os.OpenRoot(store)
			if err != nil {
				t.Fatal(err)
			}
			defer state.Close()
			owners := map[string]skills.OwnerRecord{}
			install := func(skill OwnedSkill) OwnedPublication {
				t.Helper()
				plan, err := planOwnedSkills(map[string]*string{root: nil}, assets, owners, owner, []OwnedSkill{skill}, ownedSkillRelease)
				if err != nil || len(plan) != 1 {
					t.Fatalf("plan = %+v, %v", plan, err)
				}
				digest := ownedSkillDigest(name, skill.Files)
				if err := materializeOwnedSkill(state, owner, digest, skill); err != nil {
					t.Fatal(err)
				}
				owners[name] = skills.OwnerRecord{Owner: owner, Digest: digest, Targets: []string{target}}
				published, err := publishOwnedSkill(plan[0], ownedSkillPath(assets, owner, digest, name), assets, ownedSkillRelease)
				if err != nil || !published.Changed {
					t.Fatalf("published = %+v, %v", published, err)
				}
				return published
			}
			if first := install(before); first.Backup != nil {
				t.Fatalf("a first install kept %s", *first.Backup)
			}
			test.change(t, target)
			published := install(after)
			if body, err := os.ReadFile(filepath.Join(target, "SKILL.md")); err != nil || string(body) != "short\n" {
				t.Fatalf("the new skill = %q, %v", body, err)
			}
			if _, err := os.Lstat(filepath.Join(target, "references")); !os.IsNotExist(err) {
				t.Fatalf("the installed skill still has references: %v", err)
			}
			if test.kept == "" {
				if published.Backup != nil {
					t.Fatalf("an unchanged copy was named: %s", *published.Backup)
				}
				return
			}
			if published.Backup == nil {
				t.Fatal("the changed copy is not named")
			}
			if body, err := os.ReadFile(filepath.Join(*published.Backup, test.kept)); err != nil || string(body) != mine {
				t.Fatalf("the kept copy has %q, %v", body, err)
			}
			if again := install2(t, assets, root, owners, after); again.Changed || again.Backup != nil {
				t.Fatalf("a repeated install = %+v", again)
			}
			if err := fs.WalkDir(os.DirFS(root), ".", func(path string, entry fs.DirEntry, err error) error {
				if err == nil && path != "." && path != name {
					t.Errorf("an agent would find %s", path)
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Without a place for the backup the person's folder stays, and the error names it.
func TestAReleaseLeavesAFolderItCannotKeep(t *testing.T) {
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(world, "agent", "skills")
	words := filepath.Join(root, "tmt-ops", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(words), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{words, filepath.Join(world, "agent", ".tmt-skill-backups")} {
		if err := os.WriteFile(file, []byte("mine"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	assets, skill := filepath.Join(world, "state", skillAssetDir), OwnedSkill{Name: "tmt-ops", Files: []SkillFile{{Path: "SKILL.md", Content: "short"}}}
	plan, err := planOwnedSkills(map[string]*string{root: nil}, assets, map[string]skills.OwnerRecord{}, "ops", []OwnedSkill{skill}, ownedSkillRelease)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := publishOwnedSkill(plan[0], ownedSkillPath(assets, "ops", "digest", "tmt-ops"), assets, ownedSkillRelease); err == nil || !strings.Contains(err.Error(), filepath.Dir(words)) {
		t.Fatalf("the error does not name the folder: %v", err)
	}
	if body, err := os.ReadFile(words); err != nil || string(body) != "mine" {
		t.Fatalf("the folder has %q, %v", body, err)
	}
}

func install2(t *testing.T, assets, root string, owners map[string]skills.OwnerRecord, skill OwnedSkill) OwnedPublication {
	t.Helper()
	plan, err := planOwnedSkills(map[string]*string{root: nil}, assets, owners, "ops", []OwnedSkill{skill}, ownedSkillRelease)
	if err != nil {
		t.Fatal(err)
	}
	published, err := publishOwnedSkill(plan[0], ownedSkillPath(assets, "ops", ownedSkillDigest(skill.Name, skill.Files), skill.Name), assets, ownedSkillRelease)
	if err != nil {
		t.Fatal(err)
	}
	return published
}
