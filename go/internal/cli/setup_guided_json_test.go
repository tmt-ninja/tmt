package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func TestGuidedSetupCurrentJSONProjection(t *testing.T) {
	empty := guidedSetupCurrentDocument(install.GuidedSetupHooks{}, nil, nil)
	assertGuidedJSON(t, empty, `{"detectedProviders":[],"integrations":[],"agents":[],"plan":[],"kept":[],"applied":false,"skipped":[],"extensions":[],"guidance":{"actions":[]}}`)

	plan := install.GuidedSetupHooks{
		Detections: []install.GuidedSetupProvider{
			{Provider: "claude", State: install.GuidedSetupProviderPresent},
			{Provider: "codex", State: install.GuidedSetupProviderBroken},
			{Provider: "gemini", State: install.GuidedSetupProviderConfigOnly},
			{Provider: "pi", State: install.GuidedSetupProviderAbsent},
		},
		CoreSkills: []install.GuidedCoreSkill{
			{Provider: "claude", Path: "/private/current", State: install.GuidedCoreSkillCurrent},
			{Provider: "gemini", Path: "/private/bundled", State: install.GuidedCoreSkillForeign, PriorSource: "/private/prior"},
		},
		OwnedSkills: []install.GuidedOwnedSkill{{Path: "/private/owned"}},
		Allowance:   &install.GuidedSetupAllowance{Path: "/private/mod", Step: install.GuidedAllowanceInstall},
		Kept:        []install.GuidedSetupKept{{Path: "/private/settings.json", Reason: "kept"}},
	}
	refusal := bindingFailure("EXTENSION_INSTALLATION_INVALID", "invalid receipt", 1)
	extensions := guidedExtensionPlan{
		{product: "ops", selected: true, version: new("1.2.3"), skillsCurrent: true},
		{product: "remote"},
		{product: "colab", selected: true, failure: refusal},
		{product: "digest", failure: refusal},
	}
	guidance := []extensionAction{{"setup", "use", []string{"tmt", "setup"}, "Set up agents and optional features"}}
	document := guidedSetupCurrentDocument(plan, extensions, guidance)
	if len(document.Plan) != 3 || document.Plan[2].Note != "Usage appears once a Claude session starts with the mod: run /reload-plugins in any Claude session, or start a new one. One session per account is enough." {
		t.Fatalf("planned allowance: %+v", document.Plan)
	}
	assertGuidedJSON(t, document, `{
  "detectedProviders":["claude","gemini"],
  "integrations":[],
  "agents":[{"name":"claude","state":"present"},{"name":"codex","state":"broken"},{"name":"gemini","state":"configOnly"},{"name":"pi","state":"absent"}],
  "plan":[{"kind":"skill","driver":"gemini","path":"/private/bundled","replaces":"/private/prior"},{"kind":"skill","driver":null,"path":"/private/owned"},{"kind":"mod","driver":"claude","path":"/private/mod","note":"Usage appears once a Claude session starts with the mod: run /reload-plugins in any Claude session, or start a new one. One session per account is enough."}],
  "kept":[{"path":"/private/settings.json","reason":"kept"}],
  "applied":false,"skipped":[],
  "extensions":[
    {"extension":"ops","selected":true,"installed":true,"version":"1.2.3","status":"current","skills":{"status":"current"}},
    {"extension":"remote","selected":false,"installed":false,"version":null,"status":"not_selected","skills":{"status":"pending"}},
    {"extension":"colab","selected":true,"status":"failed","error":{"code":"EXTENSION_INSTALLATION_INVALID","message":"invalid receipt"}},
    {"extension":"digest","selected":false,"status":"not_selected","error":{"code":"EXTENSION_INSTALLATION_INVALID","message":"invalid receipt"}}
  ],
  "guidance":{"actions":[{"id":"setup","kind":"use","argv":["tmt","setup"],"description":"Set up agents and optional features"}]}
}`)

	plan.Allowance.Step = install.GuidedAllowanceRemove
	document = guidedSetupCurrentDocument(plan, nil, nil)
	assertGuidedJSON(t, document.Plan[2], `{"kind":"mod","driver":"claude","path":"/private/mod"}`)
	plan.Allowance.Step = install.GuidedAllowanceBlocked
	if got := guidedSetupCurrentDocument(plan, nil, nil); len(got.Plan) != 2 {
		t.Fatalf("blocked allowance leaked into plan: %+v", got.Plan)
	}
}

func TestGuidedSetupCurrentJSONIntegrationsAndWarnings(t *testing.T) {
	world := t.TempDir()
	userHome := filepath.Join(world, "home")
	bin := filepath.Join(world, "bin")
	backups := filepath.Join(userHome, ".codex", ".tmt-setup-backups")
	for _, dir := range []string{bin, backups} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	launcher := filepath.Join(bin, flavor.Binary)
	for _, path := range []string{launcher, filepath.Join(bin, "codex"), filepath.Join(bin, "pi")} {
		if err := os.WriteFile(path, []byte("fixture, never executed"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	writeBackup := func(index int) {
		t.Helper()
		name := fmt.Sprintf("settings.tmt-backup-%02d.json", index)
		if err := os.WriteFile(filepath.Join(backups, name), []byte("fixture, never read"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for index := range 32 {
		writeBackup(index)
	}
	root := home.Root{Dir: filepath.Join(world, "core")}
	plan, err := install.PlanGuidedSetupHooks(root, userHome, world, []string{bin}, func(string) string { return "" }, new(false))
	if err != nil {
		t.Fatal(err)
	}
	first := guidedSetupCurrentDocument(plan, nil, nil)
	if len(first.Warnings) != 0 {
		t.Fatalf("exactly 32 backups: %v", first.Warnings)
	}
	settings := filepath.Join(userHome, ".codex", "hooks.json")
	assertGuidedJSON(t, first.Integrations, fmt.Sprintf(`[
  {"provider":"codex","current":false,"settingsPath":%q,"launcher":%q,"usage":false,"diagnostic":%q},
  {"provider":"pi","current":false,"perLaunch":true,"usage":false,"diagnostic":%q}
]`, settings, launcher, "codex: consumption collection is off; enable it with: "+flavor.Binary+" setup codex --usage",
		"pi: consumption collection is off; enable it with: "+flavor.Binary+" setup pi --usage"))
	assertGuidedJSON(t, first.Plan[len(first.Plan)-2:], fmt.Sprintf(`[
  {"kind":"hooks","driver":"codex","path":%q},{"kind":"usage","driver":"pi","usage":false}
]`, settings))
	writeBackup(32)
	second := guidedSetupCurrentDocument(plan, nil, nil)
	assertGuidedJSON(t, second.Warnings, fmt.Sprintf(`[%q]`, "More than 32 settings backups in "+backups+
		". Review recovery copies and manually remove only those you no longer need; TMT never deletes or migrates backups automatically."))
}

func TestGuidedSetupCurrentJSONMatchesNative(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (setup): they write provider or installation state, so they run only in GitHub Actions")
	}
	if !flavor.NativeCompatible {
		t.Skip("shared installation targets require merged nativecompat")
	}
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native == "" {
		t.Skip("native setup oracle unavailable")
	}
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	userHome := filepath.Join(world, "home")
	root := home.Root{Dir: filepath.Join(userHome, "core")}
	prefix := filepath.Join(userHome, ".local")
	bin := filepath.Join(world, "private-bin")
	skillRoot := filepath.Join(userHome, ".pi", "agent", "skills")
	search := strings.Join([]string{bin, filepath.Join(prefix, "bin")}, string(os.PathListSeparator))
	env := map[string]string{
		"HOME": userHome, "XDG_CONFIG_HOME": filepath.Join(userHome, "xdg"), "PATH": search,
		"PI_CODING_AGENT_DIR": filepath.Dir(skillRoot),
	}
	setPairedInstallFixtureRoot(env, root.Dir, false)
	for key, value := range env {
		t.Setenv(key, value)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{bin, root.Dir, skillRoot} {
		must(os.MkdirAll(dir, 0700))
	}
	fake := []byte("#!/bin/sh\n: > unexpected-exec\n")
	for _, name := range []string{"tmt", flavor.Binary, "pi"} {
		must(os.WriteFile(filepath.Join(bin, name), fake, 0700))
	}
	for _, product := range officialExtensions {
		binary := "tmt-" + product.name
		writeExtensionPlanRelease(t, prefix, product.name, binary, "", fake)
		must(os.WriteFile(filepath.Join(prefix, "lib", binary, "install.lock"), nil, 0600))
	}
	// Current Pi consent gives a nonempty integration without native file-hook
	// adoption. All release locks and exact skill links already exist.
	must(os.WriteFile(filepath.Join(root.Dir, "setup-record.json"),
		[]byte(`{"version":1,"hooks":[],"perLaunch":[{"driver":"pi","usage":true}]}`), 0600))
	source, err := skills.BundledSourceRoot(root)
	must(err)
	for _, name := range skills.Names() {
		must(os.Symlink(filepath.Join(source, name), filepath.Join(skillRoot, name)))
	}
	before := snapshotInstallFixture(t, world)
	plan, err := install.PlanGuidedSetupHooks(root, userHome, world, filepath.SplitList(search), func(key string) string { return env[key] }, nil)
	must(err)
	extensions := readGuidedExtensionPlan(root, prefix)
	listing, ok := (application{}).listExtensions(t.Context(), invocation{}, search).(extensionListReport)
	if !ok {
		t.Fatal("fixed-prefix extension listing failed")
	}
	document := guidedSetupCurrentDocument(plan, extensions, listing.Guidance.Actions)
	if !extensions.current() || len(document.Plan) != 0 || len(document.Integrations) != 1 ||
		len(plan.Files) != 0 || !document.Integrations[0].Current {
		t.Fatalf("fixture should already be current without file-hook adoption: %+v", document)
	}
	var stdout, stderr bytes.Buffer
	app := application{extensionAcquire: unexpectedGuidedAcquisition(t)}
	if status := app.run(t.Context(), []string{"setup", "--json"}, &stdout, &stderr); status != 0 || stderr.Len() != 0 {
		t.Fatalf("Go current report: exit=%d stdout=%q stderr=%q", status, &stdout, &stderr)
	}
	assertGuidedJSON(t, document, stdout.String())
	if after := snapshotInstallFixture(t, world); !reflect.DeepEqual(before, after) {
		t.Fatal("Go current setup changed the private fixture")
	}
	if !flavor.NativeCompatible {
		// The isolated flavor renders different launcher and home names into
		// its bundled guidance. Give native its own exact generation links.
		digest := sha256.New()
		for _, name := range skills.Names() {
			body, err := os.ReadFile(filepath.Join("..", "..", "..", "skills", name, "SKILL.md"))
			must(err)
			digest.Write(binary.BigEndian.AppendUint64(nil, uint64(len(body))))
			digest.Write(body)
		}
		for _, name := range skills.Names() {
			target := filepath.Join(skillRoot, name)
			must(os.Remove(target))
			must(os.Symlink(filepath.Join(root.Dir, "skill-assets", fmt.Sprintf("%x", digest.Sum(nil)), name), target))
		}
	}
	setPairedInstallFixtureRoot(env, root.Dir, true)
	environment := make([]string, 0, len(env))
	for key, value := range env {
		environment = append(environment, key+"="+value)
	}
	before = snapshotInstallFixture(t, world)
	out, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
		Path: native, Args: []string{"setup", "--json"}, Env: environment, Dir: world, Timeout: 10 * time.Second, MaxOut: 64 << 10,
	})
	if err != nil || out.ExitCode != 0 || out.Truncated || len(out.Stderr) != 0 {
		t.Fatalf("native current report: exit=%d stdout=%q stderr=%q error=%v", out.ExitCode, out.Stdout, out.Stderr, err)
	}
	if after := snapshotInstallFixture(t, world); !reflect.DeepEqual(before, after) {
		t.Fatal("native current report changed the private fixture")
	}
	want := strings.ReplaceAll(string(out.Stdout), `"argv":["tmt",`, `"argv":["`+flavor.Binary+`",`)
	assertGuidedJSON(t, document, want)
}

func assertGuidedJSON(t *testing.T, value any, want string) {
	t.Helper()
	got, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(want)); err != nil {
		t.Fatal(err)
	}
	if string(got) != compact.String() {
		t.Fatalf("Go JSON differs\ngot:  %s\nwant: %s", got, compact.String())
	}
}
