package install

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestGuidedSetupCoreSkillsMatchNative(t *testing.T) {
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fakeHome := filepath.Join(world, "home")
	bin := filepath.Join(world, "private-bin")
	root := home.Root{Dir: filepath.Join(fakeHome, "core")}
	paths := map[string]string{
		"HOME": fakeHome, "XDG_CONFIG_HOME": filepath.Join(fakeHome, "xdg"), "PATH": bin,
		"TMT_HOME": root.Dir, "TMT_GO_HOME": root.Dir,
	}
	claude := filepath.Join(fakeHome, ".claude", "skills")
	shared := filepath.Join(fakeHome, ".agents", "skills")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{bin, claude, shared, filepath.Join(fakeHome, ".gemini")} {
		must(os.MkdirAll(dir, 0700))
	}
	for _, name := range []string{"tmt", flavor.Binary, "codex"} {
		must(os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n: > unexpected-exec\n"), 0700))
	}
	must(os.WriteFile(filepath.Join(bin, "agy"), []byte("not executable"), 0600))
	must(os.WriteFile(filepath.Join(shared, "tmt"), []byte("private occupied file"), 0600))
	foreign := filepath.Join("prior", "skill-assets", "old", "tmt-inbox")
	must(os.Symlink(filepath.Join("..", "..", foreign), filepath.Join(claude, "tmt-inbox")))
	source, err := skills.BundledSourceRoot(root)
	must(err)
	current := filepath.Join(shared, "tmt-inbox")
	goLink := filepath.Join(source, "tmt-inbox")
	must(os.Symlink(goLink, current))
	before := snapshotExtensionPrefix(t, world)
	plan, err := PlanGuidedSetupHooks(root, fakeHome, world, []string{bin}, func(key string) string { return paths[key] }, nil)
	want := []GuidedCoreSkill{
		{Provider: "claude", Name: "tmt", Path: filepath.Join(claude, "tmt"), State: GuidedCoreSkillMissing},
		{Provider: "claude", Name: "tmt-inbox", Path: filepath.Join(claude, "tmt-inbox"),
			State: GuidedCoreSkillForeign, PriorSource: filepath.Join(fakeHome, foreign)},
		{Provider: "codex", Name: "tmt", Path: filepath.Join(shared, "tmt"), State: GuidedCoreSkillOccupied},
		{Provider: "codex", Name: "tmt-inbox", Path: current, State: GuidedCoreSkillCurrent},
	}
	if err != nil || !reflect.DeepEqual(plan.CoreSkills, want) {
		t.Fatalf("guided Core skills = %+v, want %+v (%v)", plan.CoreSkills, want, err)
	}
	if after := snapshotExtensionPrefix(t, world); !reflect.DeepEqual(before, after) {
		t.Fatal("Go skill preview changed the private namespace")
	}

	t.Run("native", func(t *testing.T) {
		if os.Getenv("TMT_GO_PARITY_NATIVE") == "" {
			t.Skip("native setup preview executable unavailable")
		}
		// Each flavor sees its own exact dangling current link. The isolated
		// Go build embeds guidance with a different binary and home env name.
		nativeLink := filepath.Join(root.Dir, "skill-assets", nativeGuidedCoreBundle(t), "tmt-inbox")
		if nativeLink != goLink {
			if err := os.Remove(current); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(nativeLink, current); err != nil {
				t.Fatal(err)
			}
		}
		before := snapshotExtensionPrefix(t, world)
		stdout, stderr := runNativeGuidedSetupPreview(t, world, paths, nil)
		var rows [][]string
		for line := range strings.Lines(stdout) {
			fields := strings.Fields(line)
			if len(fields) != 0 && fields[0] == "skill" {
				rows = append(rows, fields[1:])
			}
		}
		wantRows := [][]string{
			{"~/.claude/skills/tmt", "claude"},
			{"~/.claude/skills/tmt-inbox", "claude;", "replaces", "an", "older", "TMT", "skill", "from", "~/" + foreign},
			{"~/.agents/skills/tmt", "codex"},
		}
		if !strings.Contains(stderr, "pass --yes to apply the plan") || !reflect.DeepEqual(rows, wantRows) {
			t.Fatalf("native skill rows = %v, want %v\nstdout=%q\nstderr=%q", rows, wantRows, stdout, stderr)
		}
		if after := snapshotExtensionPrefix(t, world); !reflect.DeepEqual(before, after) {
			t.Fatal("native skill preview changed the private namespace")
		}
	})
}

func nativeGuidedCoreBundle(t *testing.T) string {
	t.Helper()
	digest := sha256.New()
	for _, name := range skills.Names() {
		body, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "skills", name, "SKILL.md"))
		if err != nil {
			t.Fatal(err)
		}
		digest.Write(binary.BigEndian.AppendUint64(nil, uint64(len(body))))
		digest.Write(body)
	}
	return fmt.Sprintf("%x", digest.Sum(nil))
}
