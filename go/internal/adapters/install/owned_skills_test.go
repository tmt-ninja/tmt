//go:build darwin || linux

package install

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestOwnedSkillForceBacksUpTheLinkAndRemovalKeepsChangedEntries(t *testing.T) {
	// This row runs in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees it. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (extension install --skills, extension rm): they write provider or installation state, so they run only in GitHub Actions")
	}
	world := t.TempDir()
	user := filepath.Join(world, "home")
	t.Setenv("HOME", user)
	t.Setenv("PATH", world)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("ANTIGRAVITY_APP_DATA_DIR", "")
	t.Setenv("OPENCODE_CONFIG_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "xdg"))
	root := home.Root{Dir: filepath.Join(world, "state")}

	skillsDir := filepath.Join(user, ".agents", "skills")
	if err := os.MkdirAll(skillsDir, 0700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(world, "unchanged.md")
	if err := os.WriteFile(outside, []byte("private fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(skillsDir, "owned")
	if err := os.Symlink(outside, target); err != nil {
		t.Fatal(err)
	}
	input := []OwnedSkill{{Name: "owned", Files: []SkillFile{
		{Path: "SKILL.md", Content: "owned skill"},
		{Path: "references/guide.md", Content: "owned reference"},
	}}}
	if published, err := InstallOwnedSkills(root, "addon", input, false); err == nil || len(published) != 0 {
		t.Fatalf("refused unmanaged link = %+v, %v", published, err)
	}
	published, err := InstallOwnedSkills(root, "addon", input, true)
	if err != nil || len(published) != 1 || published[0].Backup == nil || !published[0].Changed {
		t.Fatalf("forced publication = %+v, %v", published, err)
	}
	if backup, err := os.Readlink(*published[0].Backup); err != nil || backup != outside {
		t.Fatalf("backup link = %q, %v", backup, err)
	}
	if body, err := os.ReadFile(outside); err != nil || string(body) != "private fixture" {
		t.Fatalf("outside body = %q, %v", body, err)
	}
	link, err := os.Readlink(target)
	if err != nil {
		t.Fatal(err)
	}
	slices.Reverse(input[0].Files)
	if replay, err := InstallOwnedSkills(root, "addon", input, false); err != nil ||
		len(replay) != 1 || replay[0].Changed || replay[0].Backup != nil {
		t.Fatalf("replay = %+v, %v", replay, err)
	}
	if err := os.WriteFile(filepath.Join(link, "SKILL.md"), []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	removed, err := RemoveOwnedSkills(root, "addon", nil)
	if err != nil || len(removed.Removed) != 0 || !slices.Equal(removed.Kept, []string{target}) {
		t.Fatalf("removal of changed source = %+v, %v", removed, err)
	}
	if got, err := os.Readlink(target); err != nil || got != link {
		t.Fatalf("changed target = %q, %v", got, err)
	}
	if records, err := skills.ReadOwners(root.Dir); err != nil || len(records) != 0 {
		t.Fatalf("retired ownership = %+v, %v", records, err)
	}

	ledger := filepath.Join(root.Dir, skills.OwnersFile)
	if err := os.Remove(ledger); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, ledger); err != nil {
		t.Fatal(err)
	}
	if _, err := RemoveOwnedSkills(root, "addon", nil); err == nil {
		t.Fatal("accepted a linked owner registry")
	}
	if body, err := os.ReadFile(outside); err != nil || string(body) != "private fixture" {
		t.Fatalf("linked ledger body = %q, %v", body, err)
	}
}

func TestSkillPublicationRootsContainmentIsReadOnly(t *testing.T) {
	world := t.TempDir()
	user := filepath.Join(world, "home")
	if err := os.Mkdir(user, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(world, "alias")
	if err := os.Symlink(user, alias); err != nil {
		t.Fatal(err)
	}
	before := snapshotExtensionPrefix(t, world)
	for _, tc := range []struct {
		global string
		refuse bool
	}{
		{global: user},
		{global: filepath.Join(user, "absent", "state")},
		{global: filepath.Join(alias, "absent", "state")},
		{global: filepath.Join(world, "home-other", "state"), refuse: true},
	} {
		err := EnsureSkillPublicationRoots(tc.global, user)
		if (err != nil) != tc.refuse || err != nil && !strings.Contains(err.Error(), "outside HOME") {
			t.Fatalf("root %s refusal = %v, want %v", tc.global, err, tc.refuse)
		}
	}
	if after := snapshotExtensionPrefix(t, world); !reflect.DeepEqual(before, after) {
		t.Fatal("root preflight changed private files")
	}
}

func TestTrialReleaseSkillPublicationRefusesBeforeReadingThePrefix(t *testing.T) {
	// This row runs in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees it. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (extension install --skills, extension rm): they write provider or installation state, so they run only in GitHub Actions")
	}
	if !flavor.Trial {
		t.Skip("trial-only publication restriction")
	}
	world := t.TempDir()
	prefix := filepath.Join(world, "prefix")
	root := home.Root{Dir: filepath.Join(world, "state")}
	err := (LocalExtensionInstallation{}).WithPublishedActiveSkills(prefix, "ops", root, world,
		func([]OwnedSkill, []OwnedPublication, error) { t.Fatal("trial reached skill settlement") })
	if !errors.Is(err, ErrTrialInstallation) {
		t.Fatalf("trial publication refusal = %v", err)
	}
	for _, path := range []string{prefix, root.Dir} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("trial publication touched %s (%v)", path, err)
		}
	}
}
