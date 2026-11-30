package install

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestRecordedIntegrationPreflightPreservesFilesAndLegacyUsageChoice(t *testing.T) {
	world := integrationPlanFixture(t)
	root := home.Root{Dir: filepath.Join(world, "state")}
	plans, err := PlanRecordedIntegrations(root)
	if err != nil || len(plans) != 0 {
		t.Fatalf("absent record = %v, %v", plans, err)
	}
	if _, err := os.Lstat(root.Dir); !os.IsNotExist(err) {
		t.Fatalf("preflight provisioned an absent root: %v", err)
	}

	entry := usage.SetupHookConsent{
		Driver: "claude", Settings: filepath.Join(world, "fake-claude", "settings.json"),
		Launcher: filepath.Join(world, "launcher", "tmt"),
	}
	opaque := []byte(`"user" : {"number":1e999, "text":"keep exactly"}`)
	before, _, err := planSetupDocument(append(append([]byte{'{'}, opaque...), '}'), entry.Driver, entry.Launcher, false, true)
	if err != nil {
		t.Fatal(err)
	}
	writeIntegrationFixture(t, entry.Settings, before)
	record := writeIntegrationRecord(t, root, entry, entry)
	plans, err = PlanRecordedIntegrations(root)
	if err != nil || len(plans) != 1 {
		t.Fatalf("legacy duplicated record = %+v, %v", plans, err)
	}
	plan := plans[0]
	if plan.refusal != nil || plan.file == nil || plan.usage || plan.file.stopBefore ||
		plan.consent != entry || plan.file.target != entry.Settings || !plan.file.strictPaths ||
		!bytes.Contains(plan.file.after, []byte(`"Stop"`)) || !bytes.Contains(plan.file.after, opaque) {
		t.Fatalf("legacy preflight = %+v", plan)
	}
	assertIntegrationFixture(t, entry.Settings, before)
	assertIntegrationFixture(t, filepath.Join(root.Dir, setupRecordName), record)
	for _, dir := range []string{root.Dir, filepath.Dir(entry.Settings)} {
		if contents, err := os.ReadDir(dir); err != nil || len(contents) != 1 {
			t.Fatalf("preflight created a lock, stage or backup under %s: %v, %v", dir, contents, err)
		}
	}
}

func TestRecordedIntegrationPreflightRefusesUnapprovedSettings(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		status       integrationRefreshStatus
	}{
		{"missing", "missing_settings", integrationNeedsApproval},
		{"unowned", "unowned_settings", integrationNeedsApproval},
		{"wrong launcher", "edited_hook", integrationNeedsApproval},
		{"edited hook", "edited_hook", integrationNeedsApproval},
		{"malformed", "invalid_settings", integrationNeedsApproval},
		{"leaf link", "settings_unavailable", integrationSkipped},
		{"parent link", "settings_unavailable", integrationSkipped},
		{"other basename", "settings_unavailable", integrationSkipped},
		{"unsupported driver", "unsupported_driver", integrationSkipped},
	} {
		t.Run(tc.name, func(t *testing.T) {
			world := integrationPlanFixture(t)
			root := home.Root{Dir: filepath.Join(world, "state")}
			entry := usage.SetupHookConsent{
				Driver: "codex", Settings: filepath.Join(world, "fake-codex", "hooks.json"),
				Launcher: filepath.Join(world, "launcher", "tmt"),
			}
			path := entry.Settings
			var before []byte
			switch tc.name {
			case "unowned":
				before = []byte(`{"hooks":{}}`)
			case "wrong launcher", "edited hook":
				launcher := entry.Launcher
				if tc.name == "wrong launcher" {
					launcher = filepath.Join(world, "other", "tmt")
				}
				var err error
				before, _, err = planSetupDocument(nil, entry.Driver, launcher, false, false)
				if err != nil {
					t.Fatal(err)
				}
				if tc.name == "edited hook" {
					before = bytes.ReplaceAll(before, []byte(`"timeout":3`), []byte(`"timeout":30`))
				}
			case "malformed":
				before = []byte("{invalid")
			case "leaf link", "parent link":
				path = filepath.Join(world, "outside", "hooks.json")
				before = []byte("linked file sentinel")
			case "other basename":
				entry.Settings = filepath.Join(world, "fake-codex", "other.json")
				path, before = entry.Settings, []byte("unapproved file sentinel")
			case "unsupported driver":
				entry.Driver = "pi"
				before = []byte("unsupported file sentinel")
			}
			if before != nil {
				writeIntegrationFixture(t, path, before)
			}
			switch tc.name {
			case "leaf link":
				if err := os.Mkdir(filepath.Dir(entry.Settings), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(path, entry.Settings); err != nil {
					t.Fatal(err)
				}
			case "parent link":
				if err := os.Symlink(filepath.Dir(path), filepath.Dir(entry.Settings)); err != nil {
					t.Fatal(err)
				}
			}
			record := writeIntegrationRecord(t, root, entry)
			plans, err := PlanRecordedIntegrations(root)
			if err != nil || len(plans) != 1 || plans[0].file != nil || plans[0].refusal == nil ||
				plans[0].refusal.Status != tc.status || plans[0].refusal.Reason != tc.reason {
				t.Fatalf("refused preflight = %+v, %v", plans, err)
			}
			if before != nil {
				assertIntegrationFixture(t, path, before)
			} else if _, err := os.Lstat(entry.Settings); !os.IsNotExist(err) {
				t.Fatalf("missing settings were created: %v", err)
			}
			assertIntegrationFixture(t, filepath.Join(root.Dir, setupRecordName), record)
		})
	}
}

func integrationPlanFixture(t *testing.T) string {
	t.Helper()
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return world
}

func writeIntegrationRecord(t *testing.T, root home.Root, consent ...usage.SetupHookConsent) []byte {
	t.Helper()
	data, err := json.Marshal(struct {
		Version int                      `json:"version"`
		Hooks   []usage.SetupHookConsent `json:"hooks"`
	}{1, consent})
	if err != nil {
		t.Fatal(err)
	}
	writeIntegrationFixture(t, filepath.Join(root.Dir, setupRecordName), data)
	return data
}

func writeIntegrationFixture(t *testing.T, path string, body []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
}

func assertIntegrationFixture(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("private fixture %s changed: %v", path, err)
	}
}

func TestRecordedIntegrationPreflightRetainsExplicitUsageAndRefusesInvalidRecord(t *testing.T) {
	world := integrationPlanFixture(t)
	root := home.Root{Dir: filepath.Join(world, "state")}
	entry := usage.SetupHookConsent{
		Driver: "codex", Settings: filepath.Join(world, "fake-codex", "hooks.json"),
		Launcher: filepath.Join(world, "launcher", "tmt"),
	}
	before, _, err := planSetupDocument(nil, entry.Driver, entry.Launcher, false, false)
	if err != nil {
		t.Fatal(err)
	}
	writeIntegrationFixture(t, entry.Settings, before)
	for _, enabled := range []bool{false, true} {
		entry.Usage = &enabled
		record := writeIntegrationRecord(t, root, entry)
		plans, err := PlanRecordedIntegrations(root)
		if err != nil || len(plans) != 1 || plans[0].file == nil || plans[0].usage != enabled ||
			!bytes.Equal(plans[0].file.after, before) {
			t.Fatalf("recorded usage %t = %+v, %v", enabled, plans, err)
		}
		assertIntegrationFixture(t, filepath.Join(root.Dir, setupRecordName), record)
	}
	invalid := []byte("invalid consent record")
	writeIntegrationFixture(t, filepath.Join(root.Dir, setupRecordName), invalid)
	if plans, err := PlanRecordedIntegrations(root); err == nil || len(plans) != 0 {
		t.Fatalf("invalid record = %+v, %v", plans, err)
	}
	assertIntegrationFixture(t, filepath.Join(root.Dir, setupRecordName), invalid)
	assertIntegrationFixture(t, entry.Settings, before)
}
