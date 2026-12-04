package install

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestGuidedSetupAgentWritersUseOnlyPlannedTargets(t *testing.T) {
	world, userHome, bin, root := guidedAgentFixture(t, "claude", "codex", "pi")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	claude := filepath.Join(userHome, ".claude", "skills")
	shared := filepath.Join(userHome, ".agents", "skills")
	pi := filepath.Join(userHome, ".pi", "agent", "skills")
	must(os.MkdirAll(filepath.Join(claude, "tmt"), 0700))
	foreignPath := filepath.Join(world, "do-not-touch")
	foreignBytes := []byte("outside the selected skill leaf")
	must(os.WriteFile(foreignPath, foreignBytes, 0600))
	must(os.Symlink(foreignPath, filepath.Join(claude, "tmt", "linked")))
	must(os.MkdirAll(root.Dir, 0700))
	body := []byte("recorded private skill")
	digest := ownedSkillDigest("example", []SkillFile{{Path: "SKILL.md", Content: string(body)}})
	ownedSource := ownedSkillPath(filepath.Join(root.Dir, skillAssetDir), "ops", digest, "example")
	must(os.MkdirAll(ownedSource, 0700))
	must(os.WriteFile(filepath.Join(ownedSource, "SKILL.md"), body, 0600))
	owners, err := skills.EncodeOwners(map[string]skills.OwnerRecord{
		"example": {Owner: "ops", Digest: digest, Targets: []string{}},
	})
	must(err)
	must(os.WriteFile(filepath.Join(root.Dir, skills.OwnersFile), owners, 0600))
	plan, err := PlanGuidedSetupHooks(root, userHome, world, []string{bin}, func(string) string { return "" }, nil)
	must(err)
	generation, err := skills.BundledSourceRoot(root)
	must(err)
	current := filepath.Join(claude, "tmt-inbox")
	must(os.Symlink(filepath.Join(generation, "tmt-inbox"), current))
	must(os.MkdirAll(shared, 0700))
	occupied := filepath.Join(shared, "example")
	must(os.Symlink("private-dangling", occupied))

	report := plan.ApplyAgents()
	wantDone := []string{"Installed 5 skill(s)", "Linked 2 extension skill(s)", "Configured claude hooks",
		"Configured codex hooks", "Configured pi usage consent", "Installed the claude mod"}
	if len(report.Errors) != 0 || !reflect.DeepEqual(report.Done, wantDone) ||
		!reflect.DeepEqual(report.Skipped, []string{current}) || len(report.Notes) != 1 {
		t.Fatalf("guided agent publication: %+v", report)
	}
	for path, want := range map[string]string{
		filepath.Join(claude, "tmt"):     filepath.Join(generation, "tmt"),
		filepath.Join(claude, "example"): ownedSource, filepath.Join(pi, "example"): ownedSource,
		occupied: "private-dangling",
	} {
		got, err := os.Readlink(path)
		if err != nil || got != want {
			t.Fatalf("link %s = %s, want %s (%v)", path, got, want, err)
		}
	}
	if got, err := os.ReadFile(foreignPath); err != nil || !bytes.Equal(got, foreignBytes) {
		t.Fatalf("unrelated nested target changed: %q (%v)", got, err)
	}
	ledger, err := skills.ReadOwners(root.Dir)
	must(err)
	if !reflect.DeepEqual(ledger["example"].Targets, []string{filepath.Join(claude, "example"), filepath.Join(pi, "example")}) {
		t.Fatalf("ledger widened beyond newly linked targets: %+v", ledger)
	}
	record, err := usage.ReadSetupRecord(root)
	must(err)
	if len(record.Hooks) != 2 || record.Hooks[0].Driver != "claude" || record.Hooks[1].Driver != "codex" ||
		!reflect.DeepEqual(record.PerLaunch, []usage.SetupLaunchConsent{{Driver: "pi", Usage: true}}) {
		t.Fatalf("record = %+v", record)
	}
}

func TestGuidedSetupAgentWritersKeepIndependentSuccessAndAdoptExactHooks(t *testing.T) {
	world, userHome, bin, root := guidedAgentFixture(t, "codex", "pi")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	target := filepath.Join(userHome, ".agents", "skills", "tmt")
	must(os.MkdirAll(filepath.Dir(target), 0700))
	must(os.WriteFile(target, []byte("existing regular file"), 0600))
	newPlan := func() GuidedSetupHooks {
		t.Helper()
		plan, err := PlanGuidedSetupHooks(root, userHome, world, []string{bin}, func(string) string { return "" }, nil)
		must(err)
		return plan
	}
	report := newPlan().ApplyAgents()
	if len(report.Errors) != 1 || !strings.Contains(report.Errors[0].Error(), "Core agent skills could not be set up") ||
		!reflect.DeepEqual(report.Done, []string{"Configured codex hooks", "Configured pi usage consent"}) {
		t.Fatalf("independent agent effects: %+v", report)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "existing regular file" {
		t.Fatalf("regular catalog leaf = %q (%v)", got, err)
	}

	settings := filepath.Join(userHome, ".codex", "hooks.json")
	current, err := os.ReadFile(settings)
	must(err)
	must(os.Remove(filepath.Join(root.Dir, setupRecordName)))
	plan := newPlan()
	if len(plan.Files) != 1 || plan.Files[0].Preview().Changed {
		t.Fatalf("expected a current Codex hook plan: %+v", plan.Files)
	}
	must(os.WriteFile(settings, []byte("{}"), 0600))
	if err := plan.AdoptCurrentHooks(); !errors.Is(err, setupInputChanged) {
		t.Fatalf("adoption accepted settings drift: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root.Dir, setupRecordName)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("drifted adoption wrote the record: %v", err)
	}
	must(os.WriteFile(settings, current, 0600))
	before := snapshotExtensionPrefix(t, userHome)
	must(plan.AdoptCurrentHooks())
	after := snapshotExtensionPrefix(t, userHome)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("record-only adoption changed the provider fixture")
	}
	record, err := usage.ReadSetupRecord(root)
	must(err)
	if len(record.Hooks) != 1 || record.Hooks[0].Driver != "codex" ||
		record.Hooks[0].Settings != settings || record.Hooks[0].Usage == nil || !*record.Hooks[0].Usage {
		t.Fatalf("adopted exact hook = %+v", record.Hooks)
	}
}

func guidedAgentFixture(t *testing.T, providers ...string) (world, userHome, bin string, root home.Root) {
	t.Helper()
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	userHome = filepath.Join(world, "home")
	root = home.Root{Dir: filepath.Join(world, "core")}
	bin = filepath.Join(world, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range append(providers, flavor.Binary) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("fixture, never executed"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	return world, userHome, bin, root
}
