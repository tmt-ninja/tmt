package install

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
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

func TestGuidedSetupOwnedSkillsMatchNative(t *testing.T) {
	for _, ledger := range []string{"valid", "empty", "missing", "malformed", "linked"} {
		t.Run(ledger, func(t *testing.T) {
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			userHome := filepath.Join(world, "home")
			bin := filepath.Join(world, "private-bin")
			root := home.Root{Dir: filepath.Join(userHome, "core")}
			env := map[string]string{
				"HOME": userHome, "XDG_CONFIG_HOME": filepath.Join(userHome, "xdg"), "PATH": bin,
				"TMT_HOME": root.Dir, "TMT_GO_HOME": root.Dir,
			}
			claude := filepath.Join(userHome, ".claude", "skills")
			shared := filepath.Join(userHome, ".agents", "skills")
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			for _, dir := range []string{bin, claude, shared, filepath.Join(userHome, ".codex")} {
				must(os.MkdirAll(dir, 0700))
			}
			for _, name := range []string{"tmt", flavor.Binary} {
				must(os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n: > unexpected-exec\n"), 0700))
			}
			ledgerPath := filepath.Join(root.Dir, skills.OwnersFile)
			if ledger != "missing" {
				must(os.MkdirAll(root.Dir, 0700))
			}
			var want []GuidedOwnedSkill
			switch ledger {
			case "valid", "empty":
				records := make(map[string]skills.OwnerRecord)
				if ledger == "valid" {
					digest := strings.Repeat("a", 64)
					for _, name := range []string{"delta", "charlie", "alpha", "bravo"} {
						records[name] = skills.OwnerRecord{
							Owner: "remote", Digest: digest, Targets: []string{filepath.Join(shared, name)},
						}
					}
					must(os.WriteFile(filepath.Join(claude, "bravo"), []byte("occupied file"), 0600))
					must(os.Mkdir(filepath.Join(shared, "charlie"), 0700))
					must(os.Mkdir(filepath.Join(claude, "delta"), 0700))
					must(os.Symlink("absent-target", filepath.Join(shared, "delta")))
					want = []GuidedOwnedSkill{
						{Name: "alpha", Path: filepath.Join(claude, "alpha")},
						{Name: "alpha", Path: filepath.Join(shared, "alpha")},
						{Name: "bravo", Path: filepath.Join(shared, "bravo")},
						{Name: "charlie", Path: filepath.Join(claude, "charlie")},
					}
				}
				body, err := skills.EncodeOwners(records)
				must(err)
				must(os.WriteFile(ledgerPath, body, 0600))
			case "malformed":
				must(os.WriteFile(ledgerPath, []byte("{"), 0600))
			case "linked":
				must(os.WriteFile(filepath.Join(root.Dir, "other.json"), []byte(`{"version":1,"skills":{}}`), 0600))
				must(os.Symlink("other.json", ledgerPath))
			}
			invalid := ledger == "malformed" || ledger == "linked"
			registryError := "Could not read skill owner registry " + ledgerPath + ": Invalid skill owner registry; preserve it for inspection"
			before := snapshotExtensionPrefix(t, world)
			plan, err := PlanGuidedSetupHooks(root, userHome, world, []string{bin}, func(key string) string { return env[key] }, nil)
			if invalid {
				if err == nil || err.Error() != registryError+"." || !reflect.DeepEqual(plan, GuidedSetupHooks{}) {
					t.Fatalf("guided invalid registry: plan=%+v error=%v", plan, err)
				}
			} else if err != nil || !reflect.DeepEqual(plan.OwnedSkills, want) {
				t.Fatalf("guided owned skills = %+v, want %+v (%v)", plan.OwnedSkills, want, err)
			}
			t.Run("native", func(t *testing.T) {
				stdout, stderr := runNativeGuidedSetupPreview(t, world, env, nil)
				if invalid {
					if stdout != "" || stderr != "error: "+registryError+"\n" {
						t.Fatalf("native invalid registry: %q / %q", stdout, stderr)
					}
					return
				}
				var rows, wantRows []string
				for line := range strings.Lines(stdout) {
					fields := strings.Fields(line)
					if len(fields) == 3 && fields[0] == "skill" && fields[2] == "extension" {
						rows = append(rows, fields[1])
					}
				}
				for _, skill := range want {
					wantRows = append(wantRows, "~"+strings.TrimPrefix(skill.Path, userHome))
				}
				if !strings.Contains(stderr, "pass --yes to apply the plan") || !reflect.DeepEqual(rows, wantRows) {
					t.Fatalf("native owned rows = %v, want %v\nstdout=%q\nstderr=%q", rows, wantRows, stdout, stderr)
				}
			})
			if after := snapshotExtensionPrefix(t, world); !reflect.DeepEqual(before, after) {
				t.Fatal("owned-skill preview changed the private namespace")
			}
		})
	}
}

func TestGuidedSetupOwnedSkillsPropagatesInspectionError(t *testing.T) {
	global := t.TempDir()
	body, err := skills.EncodeOwners(map[string]skills.OwnerRecord{
		"alpha": {Owner: "remote", Digest: strings.Repeat("a", 64), Targets: []string{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(global, skills.OwnersFile), body, 0600); err != nil {
		t.Fatal(err)
	}
	loop := filepath.Join(global, "loop")
	if err := os.Symlink("loop", loop); err != nil {
		t.Fatal(err)
	}
	_, statErr := os.Lstat(filepath.Join(loop, "alpha"))
	var pathErr *os.PathError
	if !errors.As(statErr, &pathErr) {
		t.Fatalf("private symlink loop did not produce a path error: %v", statErr)
	}
	plan, err := planGuidedOwnedSkills(global, []string{loop})
	if plan != nil || !errors.Is(err, pathErr.Err) {
		t.Fatalf("owned plan = %+v, error = %v, want %v", plan, err, pathErr.Err)
	}
}
