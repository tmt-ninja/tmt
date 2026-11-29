package install

import (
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
