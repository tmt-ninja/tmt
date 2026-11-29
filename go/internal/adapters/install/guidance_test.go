package install

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestInstallGuidanceRefusesResolvedSourceOverlapBeforeLock(t *testing.T) {
	world := t.TempDir()
	root := home.Root{Dir: filepath.Join(world, "go")}
	assetRoot := filepath.Join(root.Dir, "skill-assets")
	if err := os.MkdirAll(assetRoot, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(world, "alias")
	if err := os.Symlink(assetRoot, alias); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallGuidance(root, alias); err == nil || !strings.Contains(err.Error(), "Skill target overlaps bundled source") {
		t.Fatalf("overlap = %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root.Dir, "skill-install.lock")); !os.IsNotExist(err) {
		t.Fatalf("overlap created lock: %v", err)
	}
}

func TestInstallGuidanceReplacesOnlyCatalogLeaves(t *testing.T) {
	world := t.TempDir()
	root := home.Root{Dir: filepath.Join(world, "go")}
	target := filepath.Join(world, "skills")
	foreign := filepath.Join(world, "unrelated")
	for _, directory := range []string{target, foreign} {
		if err := os.Mkdir(directory, 0700); err != nil {
			t.Fatal(err)
		}
	}
	foreignFile := filepath.Join(foreign, "SKILL.md")
	if err := os.WriteFile(foreignFile, []byte("private fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(foreign, filepath.Join(target, "tmt")); err != nil {
		t.Fatal(err)
	}
	report, err := InstallGuidance(root, target)
	if err != nil || len(report.Installed) != 2 || !report.Installed[0].Changed {
		t.Fatalf("publication = %+v, %v", report, err)
	}
	if actual, err := os.ReadFile(foreignFile); err != nil || string(actual) != "private fixture" {
		t.Fatalf("changed the old symlink destination: %s, %v", actual, err)
	}
	source, err := os.Readlink(filepath.Join(target, "tmt"))
	if err != nil || source == foreign || filepath.Base(source) != skills.Names()[0] {
		t.Fatalf("published link = %s, %v", source, err)
	}
}

func TestInstallGuidancePreservesExistingBinaryAndBinaryLink(t *testing.T) {
	for _, link := range []bool{false, true} {
		world := t.TempDir()
		root := home.Root{Dir: filepath.Join(world, "go")}
		target := filepath.Join(world, "prefix", "bin")
		if err := os.MkdirAll(target, 0700); err != nil {
			t.Fatal(err)
		}
		leaf := filepath.Join(target, "tmt")
		binary := leaf
		if link {
			binary = filepath.Join(world, "native-executable")
		}
		if err := os.WriteFile(binary, []byte("native fixture"), 0700); err != nil {
			t.Fatal(err)
		}
		if link {
			if err := os.Symlink(binary, leaf); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := InstallGuidance(root, target); err == nil || !strings.Contains(err.Error(), "Skill target is a file") {
			t.Fatalf("binary link=%v: %v", link, err)
		}
		if body, err := os.ReadFile(leaf); err != nil || string(body) != "native fixture" {
			t.Fatalf("native binary changed: %s %v", body, err)
		}
		if _, err := os.Lstat(root.Dir); !os.IsNotExist(err) {
			t.Fatalf("refused target created state: %v", err)
		}
	}
}

func TestInstallRetirementPreservesChangedFormerAndForeignSuccessor(t *testing.T) {
	for _, scenario := range []string{"changed former bytes", "unmanaged former directory", "foreign successor"} {
		t.Run(scenario, func(t *testing.T) {
			world := t.TempDir()
			root := home.Root{Dir: filepath.Join(world, "state")}
			target := filepath.Join(world, "fake-claude-home", "skills")
			body := []byte("prior managed guidance\n")
			source := filepath.Join(root.Dir, "skill-assets", fmt.Sprintf("%x", sha256.Sum256(body)), "tmux-team")
			if err := os.MkdirAll(source, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(target, 0700); err != nil {
				t.Fatal(err)
			}
			former := filepath.Join(target, "tmux-team")
			main := filepath.Join(target, "tmt")
			if scenario == "unmanaged former directory" {
				if err := os.Mkdir(former, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(former, "SKILL.md"), body, 0600); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Symlink(source, former); err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "changed former bytes":
				body = []byte("user edits\n")
			case "foreign successor":
				if err := os.Mkdir(main, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(main, "SKILL.md"), []byte("keep this\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(source, "SKILL.md"), body, 0600); err != nil {
				t.Fatal(err)
			}
			report, err := InstallGuidance(root, target)
			if err == nil || !strings.Contains(err.Error(), "former skill targets were preserved") || len(report.Installed) != 0 {
				t.Fatalf("expected retirement refusal, report %+v, error %v", report, err)
			}
			if scenario == "unmanaged former directory" {
				if data, err := os.ReadFile(filepath.Join(former, "SKILL.md")); err != nil || string(data) != string(body) {
					t.Fatalf("unmanaged former guidance changed: %q (%v)", data, err)
				}
			} else if link, err := os.Readlink(former); err != nil || link != source {
				t.Fatalf("former link changed: %s (%v)", link, err)
			}
			if scenario == "foreign successor" {
				if data, err := os.ReadFile(filepath.Join(main, "SKILL.md")); err != nil || string(data) != "keep this\n" {
					t.Fatalf("foreign guidance was replaced: %q (%v)", data, err)
				}
			} else if _, err := os.Lstat(main); !os.IsNotExist(err) {
				t.Fatalf("changed former source created a successor: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(target, "tmt-inbox")); !os.IsNotExist(err) {
				t.Fatalf("refused retirement added sibling guidance: %v", err)
			}
		})
	}
}
