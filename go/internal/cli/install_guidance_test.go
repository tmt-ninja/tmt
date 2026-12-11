package cli

import (
	"bytes"
	"context"
	"crypto/sha256"

	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/nativeguidance"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestInstallExplicitGuidanceMatchesNativeTargetsAndRepeat(t *testing.T) {
	world := t.TempDir()
	t.Setenv("HOME", filepath.Join(world, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "xdg"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(world, "data"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(world, "state"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(world, "cache"))
	t.Setenv("CODEX_HOME", filepath.Join(world, "codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(world, "claude"))
	t.Setenv("GEMINI_CLI_HOME", filepath.Join(world, "gemini"))
	t.Setenv("TMT_HOME", filepath.Join(world, "unused-native"))
	goRoot := filepath.Join(world, "go")
	t.Setenv(flavor.EnvHome, goRoot)
	if err := os.Mkdir(filepath.Join(world, "home"), 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(world, "go skills")
	if !flavor.NativeCompatible {
		target = filepath.Join(goRoot, "go skills")
	}
	app := systemApplication()
	run := func(wantStatus int, args ...string) []byte {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if status := app.run(t.Context(), args, &stdout, &stderr); status != wantStatus || stderr.Len() != 0 {
			t.Fatalf("Go %v: status %d, %s %s", args, status, &stdout, &stderr)
		}
		return stdout.Bytes()
	}
	decode := func(body []byte) install.GuidanceReport {
		t.Helper()
		var r install.GuidanceReport
		if err := json.Unmarshal(body, &r); err != nil || len(r.Installed) != 2 {
			t.Fatalf("install report = %s (%v)", body, err)
		}
		return r
	}
	run(1, "install", "codex", "--dir", target, "--json")
	run(2, "install", "--extension", "--dir", target, "--json")
	if _, err := os.Lstat(goRoot); !os.IsNotExist(err) {
		t.Fatalf("refused arguments created install state: %v", err)
	}
	first := decode(run(0, "install", "--dir", target, "--json"))
	second := decode(run(0, "install", "--dir", target, "--json"))
	for i, skill := range skills.Names() {
		wantTarget := filepath.Join(target, skill)
		wantFirst := install.GuidePublication{Skill: skill, Target: wantTarget, Changed: true}
		wantSecond := install.GuidePublication{Skill: skill, Target: wantTarget, Changed: false}
		if !reflect.DeepEqual(first.Installed[i], wantFirst) || !reflect.DeepEqual(second.Installed[i], wantSecond) {
			t.Fatalf("target %d: %+v then %+v", i, first.Installed[i], second.Installed[i])
		}
		source, err := os.Readlink(wantTarget)
		if err != nil || filepath.Base(source) != skill ||
			filepath.Base(filepath.Dir(filepath.Dir(source))) != "skill-assets" {
			t.Fatalf("skill link %s = %s (%v)", wantTarget, source, err)
		}
		want, err := skills.ReadGuide(skill)
		body, readErr := os.ReadFile(filepath.Join(wantTarget, "SKILL.md"))
		if err != nil || readErr != nil || !bytes.Equal(body, want) {
			t.Fatalf("guide bytes at %s differ: %v, %v", wantTarget, err, readErr)
		}
	}
	goRegistry := readInstallRegistry(t, goRoot, target)
	if _, err := os.Lstat(filepath.Join(goRoot, flavor.DatabaseName)); !os.IsNotExist(err) {
		t.Fatalf("install opened SQLite: %v", err)
	}

	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native == "" {
		return
	}
	if !filepath.IsAbs(native) {
		t.Fatal("native oracle path must be absolute")
	}
	nativeRoot, nativeTarget := filepath.Join(world, "rust"), filepath.Join(world, "rust skills")
	call := func() install.GuidanceReport {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, native, "install", "--dir", nativeTarget, "--json")
		cmd.Dir = world
		cmd.Env = append(tmuxtest.GuardEnv(), "PATH=/usr/bin:/bin", "HOME="+filepath.Join(world, "home"),
			"TMT_HOME="+nativeRoot, "XDG_CONFIG_HOME="+filepath.Join(world, "native-xdg"),
			"XDG_DATA_HOME="+filepath.Join(world, "native-data"), "XDG_STATE_HOME="+filepath.Join(world, "native-state"),
			"XDG_CACHE_HOME="+filepath.Join(world, "native-cache"), "CODEX_HOME="+filepath.Join(world, "native-codex"),
			"CLAUDE_CONFIG_DIR="+filepath.Join(world, "native-claude"), "GEMINI_CLI_HOME="+filepath.Join(world, "native-gemini"))
		body, err := clitest.CombinedOutput(cmd)
		if err != nil {
			t.Fatalf("native install = %s (%v)", body, err)
		}
		r := decode(body)
		for i := range r.Installed {
			if filepath.Dir(r.Installed[i].Target) != nativeTarget {
				t.Fatalf("native published outside its explicit directory: %+v", r)
			}
			r.Installed[i].Target = filepath.Join(target, filepath.Base(r.Installed[i].Target))
		}
		return r
	}
	if rust := call(); !reflect.DeepEqual(rust, first) {
		t.Fatalf("initial report differs: Go %+v, native %+v", first, rust)
	}
	if rust := call(); !reflect.DeepEqual(rust, second) {
		t.Fatalf("repeat report differs: Go %+v, native %+v", second, rust)
	}
	if nativeRegistry := readInstallRegistry(t, nativeRoot, nativeTarget); !reflect.DeepEqual(nativeRegistry, goRegistry) {
		t.Fatalf("registry differs: Go %v, native %v", goRegistry, nativeRegistry)
	}
	if flavor.NativeCompatible {
		// The skills tree is the guidance's source of truth; the rest is native's.
		guidance := nativeguidance.Replacer(t, native)
		for _, name := range skills.Names() {
			goBytes, goErr := os.ReadFile(filepath.Join(target, name, "SKILL.md"))
			nativeBytes, nativeErr := os.ReadFile(filepath.Join(nativeTarget, name, "SKILL.md"))
			if goErr != nil || nativeErr != nil || !bytes.Equal(goBytes, []byte(guidance.Replace(string(nativeBytes)))) {
				t.Fatalf("installed %s bytes differ from main Rust: %v, %v", name, goErr, nativeErr)
			}
		}
	}
}

func readInstallRegistry(t *testing.T, state, target string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(state, "skill-installations.json"))
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Version int
		Targets []string
	}
	if json.Unmarshal(raw, &wire) != nil || wire.Version != 1 || len(wire.Targets) != 2 {
		t.Fatalf("registry = %s", raw)
	}
	for i := range wire.Targets {
		if filepath.Dir(wire.Targets[i]) != target {
			t.Fatalf("registry target outside fixture: %s", raw)
		}
		wire.Targets[i] = filepath.Base(wire.Targets[i])
	}
	return wire.Targets
}

func TestInstallAllRetainsProviderOrderForSharedTargets(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (install): they write provider or installation state, so they run only in GitHub Actions")
	}
	if !flavor.NativeCompatible {
		t.Skip("shared installation targets require merged nativecompat")
	}
	goWorld := t.TempDir()
	goEnv := installProviderFixture(t, goWorld)
	for name, value := range goEnv {
		t.Setenv(name, value)
	}
	t.Setenv(flavor.EnvHome, filepath.Join(goWorld, "go-state"))
	var stdout, stderr bytes.Buffer
	runGo := func() []install.GuidePublication {
		t.Helper()
		stdout.Reset()
		stderr.Reset()
		if status := systemApplication().run(t.Context(), []string{"install", "ALL", "--json"}, &stdout, &stderr); status != 0 || stderr.Len() != 0 {
			t.Fatalf("Go install all: status %d, stdout %s, stderr %s", status, &stdout, &stderr)
		}
		return normalizedInstallTargets(t, stdout.Bytes(), goWorld)
	}
	first, second := runGo(), runGo()
	providers := []struct{ name, dir string }{
		{"claude", "claude/skills"},
		{"codex", "home/.agents/skills"},
		{"gemini", "home/.agents/skills"},
		{"agy", "home/.gemini/config/skills"},
		{"pi", "pi/skills"},
		{"opencode", "home/.agents/skills"},
		{"muse", "home/.agents/skills"},
		{"cursor-agent", "home/.agents/skills"},
	}
	var wantFirst, wantSecond []install.GuidePublication
	seen := make(map[string]bool)
	for _, provider := range providers {
		for _, skill := range skills.Names() {
			item := install.GuidePublication{Agent: provider.name, Skill: skill, Target: filepath.Join(provider.dir, skill)}
			item.Changed = !seen[item.Target]
			wantFirst = append(wantFirst, item)
			item.Changed = false
			wantSecond = append(wantSecond, item)
			seen[item.Target] = true
		}
	}
	if !reflect.DeepEqual(first, wantFirst) || !reflect.DeepEqual(second, wantSecond) {
		t.Fatalf("all targets: first %+v, repeat %+v", first, second)
	}

	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native == "" {
		return
	}
	nativeWorld := t.TempDir()
	nativeEnv := installProviderFixture(t, nativeWorld)
	for i, want := range [][]install.GuidePublication{first, second} {
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		cmd := exec.CommandContext(ctx, native, "install", "ALL", "--json")
		cmd.Dir = nativeWorld
		cmd.Env = tmuxtest.GuardEnv()
		for name, value := range nativeEnv {
			cmd.Env = append(cmd.Env, name+"="+value)
		}
		body, err := clitest.CombinedOutput(cmd)
		cancel()
		if err != nil {
			t.Fatalf("native all %d: %v, %s", i, err, body)
		}
		if got := normalizedInstallTargets(t, body, nativeWorld); !reflect.DeepEqual(got, want) {
			t.Fatalf("native all %d differs: native %+v, Go %+v", i, got, want)
		}
	}
}

func TestInstallDetectsConfigAndPATHWithoutTreatingSharedRootAsProvider(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (install): they write provider or installation state, so they run only in GitHub Actions")
	}
	if !flavor.NativeCompatible {
		t.Skip("shared installation targets require merged nativecompat")
	}
	world := t.TempDir()
	env := installProviderFixture(t, world)
	env["CODEX_HOME"] = filepath.Join(env["HOME"], ".agents")
	for name, value := range env {
		t.Setenv(name, value)
	}
	t.Setenv(flavor.EnvHome, filepath.Join(world, "go-state"))
	if err := os.MkdirAll(env["CODEX_HOME"], 0700); err != nil {
		t.Fatal(err)
	}
	run := func() []install.GuidePublication {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if status := systemApplication().run(t.Context(), []string{"install", "--json"}, &stdout, &stderr); status != 0 || stderr.Len() != 0 {
			t.Fatalf("Go install: status %d, stdout %s, stderr %s", status, &stdout, &stderr)
		}
		return normalizedInstallTargets(t, stdout.Bytes(), world)
	}
	if got := run(); len(got) != 2 || got[0].Agent != "" || got[0].Target != "home/.agents/skills/tmt" {
		t.Fatalf("shared fallback: %+v", got)
	}
	if err := os.Mkdir(env["OPENCODE_CONFIG_DIR"], 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(env["PATH"], "cursor-agent"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if got := run(); len(got) != 4 || got[0].Agent != "opencode" || got[2].Agent != "cursor-agent" || got[0].Changed || got[2].Changed {
		t.Fatalf("detected targets: %+v", got)
	}
}

func installProviderFixture(t *testing.T, world string) map[string]string {
	t.Helper()
	env := map[string]string{
		"HOME": "home", "PATH": "fake-bin", "TMT_HOME": "state", "XDG_CONFIG_HOME": "xdg",
		"XDG_DATA_HOME": "xdg-data", "XDG_STATE_HOME": "xdg-state", "XDG_CACHE_HOME": "xdg-cache",
		"CLAUDE_CONFIG_DIR": "claude", "CODEX_HOME": "codex", "GEMINI_CLI_HOME": "gemini",
		"PI_CODING_AGENT_DIR": "pi", "OPENCODE_CONFIG_DIR": "opencode",
		"ANTIGRAVITY_APP_DATA_DIR": "agy", "PREFIX": "prefix",
	}
	for key, value := range env {
		env[key] = filepath.Join(world, value)
	}
	for _, key := range []string{"HOME", "PATH", "PREFIX"} {
		if err := os.Mkdir(env[key], 0700); err != nil {
			t.Fatal(err)
		}
	}
	return env
}

// setPairedInstallFixtureRoot gives the selected runtime the seeded root
// while keeping the other flavor's override private and disjoint.
func setPairedInstallFixtureRoot(env map[string]string, root string, native bool) {
	env["TMT_HOME"], env["TMT_GO_HOME"] = root, root+"-unused-go"
	if !native && !flavor.NativeCompatible {
		env["TMT_HOME"], env["TMT_GO_HOME"] = root+"-unused-native", root
	}
}

func TestPairedInstallFixtureRootIsAdmitted(t *testing.T) {
	world := t.TempDir()
	seed := filepath.Join(world, "seeded")
	env := map[string]string{"XDG_CONFIG_HOME": filepath.Join(world, "xdg")}
	setPairedInstallFixtureRoot(env, seed, false)
	root, err := home.Resolve(func(name string) (string, bool) { value, ok := env[name]; return value, ok }, world)
	if err != nil || root.Dir != seed || env["TMT_HOME"] == env["TMT_GO_HOME"] {
		t.Fatalf("Go fixture root = %q (%v), native override = %q, Go override = %q",
			root.Dir, err, env["TMT_HOME"], env["TMT_GO_HOME"])
	}
	setPairedInstallFixtureRoot(env, seed, true)
	if env["TMT_HOME"] != seed || env["TMT_GO_HOME"] == seed {
		t.Fatalf("native fixture root = %q, Go override = %q", env["TMT_HOME"], env["TMT_GO_HOME"])
	}
}

func normalizedInstallTargets(t *testing.T, body []byte, world string) []install.GuidePublication {
	t.Helper()
	var report install.GuidanceReport
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&report); err != nil {
		t.Fatalf("install report = %s (%v)", body, err)
	}
	for i, item := range report.Installed {
		relative, err := filepath.Rel(world, item.Target)
		if err != nil || relative == ".." || strings.HasPrefix(relative, "../") {
			t.Fatalf("target outside install fixture: %s", item.Target)
		}
		if _, err := os.Readlink(item.Target); err != nil {
			t.Fatalf("reported target is not a symlink: %s: %v", item.Target, err)
		}
		report.Installed[i].Target = relative
	}
	return report.Installed
}

func TestInstallRetiresOnlyProvenFormerGuidanceInSelectedAndRegisteredRoots(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (install): they write provider or installation state, so they run only in GitHub Actions")
	}
	if !flavor.NativeCompatible {
		t.Skip("shared installation targets require merged nativecompat")
	}
	setup := func(t *testing.T, world, root string) (string, string) {
		t.Helper()
		body := []byte("---\nname: tmux-team\n---\nEarlier managed guidance.\n")
		source := filepath.Join(root, "skill-assets", fmt.Sprintf("%x", sha256.Sum256(body)), "tmux-team")
		if err := os.MkdirAll(source, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(source, "SKILL.md"), body, 0600); err != nil {
			t.Fatal(err)
		}
		target, custom := filepath.Join(world, "selected"), filepath.Join(world, "registered")
		var old []string
		for _, dir := range []string{custom, target} {
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(dir, "tmux-team")
			if err := os.Symlink(source, link); err != nil {
				t.Fatal(err)
			}
			old = append(old, link)
		}
		registry, err := json.Marshal(map[string]any{"version": 1, "targets": old})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "skill-installations.json"), registry, 0600); err != nil {
			t.Fatal(err)
		}
		return target, custom
	}
	verify := func(t *testing.T, world, root, target, custom string, body []byte) []install.GuidePublication {
		t.Helper()
		for _, dir := range []string{custom, target} {
			old := filepath.Join(dir, "tmux-team")
			if _, err := os.Lstat(old); !os.IsNotExist(err) {
				t.Fatalf("former entry remains: %s: %v", old, err)
			}
		}
		registry, err := os.ReadFile(filepath.Join(root, "skill-installations.json"))
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			Version int
			Targets []string
		}
		want := []string{filepath.Join(custom, "tmt"), filepath.Join(target, "tmt"), filepath.Join(target, "tmt-inbox")}
		if err := json.Unmarshal(registry, &got); err != nil || got.Version != 1 || !reflect.DeepEqual(got.Targets, want) {
			t.Fatalf("intent = %s, want %v (%v)", registry, want, err)
		}
		return normalizedInstallTargets(t, body, world)
	}
	world := t.TempDir()
	env := installProviderFixture(t, world)
	for key, value := range env {
		t.Setenv(key, value)
	}
	root := filepath.Join(world, "go-state")
	t.Setenv(flavor.EnvHome, root)
	target, custom := setup(t, world, root)
	var stdout, stderr bytes.Buffer
	if status := systemApplication().run(t.Context(), []string{"install", "--dir", target, "--json"}, &stdout, &stderr); status != 0 {
		t.Fatalf("Go retirement: %d %s %s", status, &stdout, &stderr)
	}
	report := verify(t, world, root, target, custom, stdout.Bytes())
	want := []install.GuidePublication{
		{Skill: "tmt", Target: "registered/tmt", Changed: true},
		{Skill: "tmt", Target: "selected/tmt", Changed: true},
		{Skill: "tmt-inbox", Target: "selected/tmt-inbox", Changed: true},
	}
	if !reflect.DeepEqual(report, want) {
		t.Fatalf("replacement report = %+v; want %+v", report, want)
	}

	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); native != "" {
		nativeWorld := t.TempDir()
		nativeEnv := installProviderFixture(t, nativeWorld)
		nativeRoot := nativeEnv["TMT_HOME"]
		nativeTarget, nativeCustom := setup(t, nativeWorld, nativeRoot)
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, native, "install", "--dir", nativeTarget, "--json")
		cmd.Dir = nativeWorld
		cmd.Env = tmuxtest.GuardEnv()
		for key, value := range nativeEnv {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
		body, err := clitest.CombinedOutput(cmd)
		if err != nil {
			t.Fatalf("native retirement: %v %s", err, body)
		}
		if nativeReport := verify(t, nativeWorld, nativeRoot, nativeTarget, nativeCustom, body); !reflect.DeepEqual(report, nativeReport) {
			t.Fatalf("retirement reports differ: Go %+v, native %+v", report, nativeReport)
		}
	}
}

func TestInstallLegacyClaudeGuidanceKeepsOrBacksUpOnlyNativeTarget(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (install): they write provider or installation state, so they run only in GitHub Actions")
	}
	if !flavor.NativeCompatible {
		t.Skip("shared installation targets require merged nativecompat")
	}
	body := []byte("saved Claude command\n")
	seed := func(t *testing.T, config string) string {
		t.Helper()
		directory := filepath.Join(config, "commands")
		if err := os.MkdirAll(directory, 0700); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"team.md", "team-local.md"} {
			if err := os.WriteFile(filepath.Join(directory, name), body, 0600); err != nil {
				t.Fatal(err)
			}
		}
		return filepath.Join(directory, "team.md")
	}
	check := func(t *testing.T, response []byte, legacy, binary string, force bool) []install.GuidePublication {
		t.Helper()
		var report install.GuidanceReport
		if err := json.Unmarshal(response, &report); err != nil || len(report.Installed) != 2 {
			t.Fatalf("install output = %s (%v)", response, err)
		}
		backups := report.Installed[0].LegacyBackups
		if force {
			if len(report.Warnings) != 0 || len(backups) != 1 || len(report.Installed[1].LegacyBackups) != 0 {
				t.Fatalf("force report = %s", response)
			}
			wantDirectory := filepath.Join(filepath.Dir(filepath.Dir(legacy)), ".tmt-skill-backups")
			if filepath.Dir(backups[0]) != wantDirectory || !strings.HasPrefix(filepath.Base(backups[0]), "team.md.backup-") {
				t.Fatalf("backup outside the native location: %s", backups[0])
			}
			if data, err := os.ReadFile(backups[0]); err != nil || !bytes.Equal(data, body) {
				t.Fatalf("backup contents = %q (%v)", data, err)
			}
			if _, err := os.Lstat(legacy); !os.IsNotExist(err) {
				t.Fatalf("legacy entry still present after backup: %v", err)
			}
			report.Installed[0].LegacyBackups = []string{"<backup>"}
		} else {
			want := "Legacy claude guidance found at " + legacy + "; keeping it. Inspect before running " + binary + " install claude --force."
			if !reflect.DeepEqual(report.Warnings, []string{want}) || len(backups) != 0 {
				t.Fatalf("keep report = %s, want warning %q", response, want)
			}
			if data, err := os.ReadFile(legacy); err != nil || !bytes.Equal(data, body) {
				t.Fatalf("unforced legacy contents = %q (%v)", data, err)
			}
		}
		if data, err := os.ReadFile(filepath.Join(filepath.Dir(legacy), "team-local.md")); err != nil || !bytes.Equal(data, body) {
			t.Fatalf("neighbor contents = %q (%v)", data, err)
		}
		for i := range report.Installed {
			report.Installed[i].Target = filepath.Base(report.Installed[i].Target)
		}
		return report.Installed
	}
	world := t.TempDir()
	env := installProviderFixture(t, world)
	for key, value := range env {
		t.Setenv(key, value)
	}
	t.Setenv(flavor.EnvHome, filepath.Join(world, "go-state"))
	legacy := seed(t, env["CLAUDE_CONFIG_DIR"])
	args := []string{"install", "claude", "--json"}
	var stdout, stderr bytes.Buffer
	runGo := func(force bool) []install.GuidePublication {
		t.Helper()
		stdout.Reset()
		stderr.Reset()
		flags := args
		if force {
			flags = append(append([]string(nil), args...), "--force")
		}
		if status := systemApplication().run(t.Context(), flags, &stdout, &stderr); status != 0 || stderr.Len() != 0 {
			t.Fatalf("Go legacy install: %d %s %s", status, &stdout, &stderr)
		}
		return check(t, stdout.Bytes(), legacy, flavor.Binary, force)
	}
	first, second := runGo(false), runGo(true)
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native == "" {
		return
	}
	nativeWorld := filepath.Join(t.TempDir(), "native-fixture")
	if err := os.Mkdir(nativeWorld, 0700); err != nil {
		t.Fatal(err)
	}
	nativeEnv := installProviderFixture(t, nativeWorld)
	nativeLegacy := seed(t, nativeEnv["CLAUDE_CONFIG_DIR"])
	for i, expected := range [][]install.GuidePublication{first, second} {
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		flags := args
		if i != 0 {
			flags = append(append([]string(nil), args...), "--force")
		}
		cmd := exec.CommandContext(ctx, native, flags...)
		cmd.Dir = nativeWorld
		cmd.Env = tmuxtest.GuardEnv()
		for key, value := range nativeEnv {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
		response, err := clitest.CombinedOutput(cmd)
		cancel()
		if err != nil {
			t.Fatalf("native legacy install: %v %s", err, response)
		}
		if got := check(t, response, nativeLegacy, "tmt", i != 0); !reflect.DeepEqual(got, expected) {
			t.Fatalf("native legacy report %+v, Go %+v", got, expected)
		}
	}
}

func writePrivatePickerClaude(t *testing.T, directory string) {
	t.Helper()
	const fake = `#!/bin/sh
[ "$#" -eq 3 ] && [ "$1" = plugin ] && [ "$2" = list ] && [ "$3" = --json ] || exit 95
if [ -n "$TMT_FIXTURE_PICKER_LOG" ]; then
	printf '%s\n' "$*" >> "$TMT_FIXTURE_PICKER_LOG"
fi
if [ "$TMT_FIXTURE_PICKER_BODY" = oversized ]; then
	exec /usr/bin/awk 'BEGIN { print "[]"; for (i = 0; i <= 262144; i++) printf " " }'
fi
printf '%s\n' "${TMT_FIXTURE_PICKER_BODY-[]}"
exit "${TMT_FIXTURE_PICKER_EXIT:-0}"
`
	if err := os.WriteFile(filepath.Join(directory, "claude"), []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
}

func requirePrivatePickerClaude(t *testing.T, path, directory string) {
	t.Helper()
	if path != directory || !filepath.IsAbs(directory) {
		t.Fatalf("picker fixture PATH must name only its private bin, got %q", path)
	}
	resolved, found := invoke.FindExecutable("claude", path)
	actual, actualErr := filepath.EvalSymlinks(resolved)
	private, privateErr := filepath.EvalSymlinks(directory)
	if !found || actualErr != nil || privateErr != nil || actual != filepath.Join(private, "claude") {
		t.Fatalf("picker resolved Claude to %q instead of a private fixture under %q (%v, %v)", actual, private, actualErr, privateErr)
	}
}

func TestInstallClaudePickerHintUsesOnlyBoundedLocalList(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (install): they write provider or installation state, so they run only in GitHub Actions")
	}
	if !flavor.NativeCompatible {
		t.Skip("shared installation targets require merged nativecompat")
	}
	prepare := func(t *testing.T, world string) map[string]string {
		t.Helper()
		env := installProviderFixture(t, world)
		writePrivatePickerClaude(t, env["PATH"])
		requirePrivatePickerClaude(t, env["PATH"], filepath.Join(world, "fake-bin"))
		return env
	}
	hint := func(t *testing.T, body []byte) string {
		t.Helper()
		var report install.GuidanceReport
		if err := json.Unmarshal(body, &report); err != nil || len(report.Installed) != 2 {
			t.Fatalf("install report = %s (%v)", body, err)
		}
		return report.PickerHint
	}
	goWorld := t.TempDir()
	goEnv := prepare(t, goWorld)
	for key, value := range goEnv {
		t.Setenv(key, value)
	}
	t.Setenv(flavor.EnvHome, filepath.Join(goWorld, "go-state"))
	t.Setenv("TMT_FIXTURE_PICKER_LOG", "")
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	nativeWorld := t.TempDir()
	nativeEnv := prepare(t, nativeWorld)
	args := []string{"install", "claude", "--json"}
	const missing = "Claude Code is installed without the tmt-picker plugin. Add it: claude plugin marketplace add tmt-ninja/tmt && claude plugin install tmt-picker@tmt"
	for _, scenario := range []struct {
		name, body, status, hint string
	}{
		{"empty list", "[]", "0", missing},
		{"other plugin", `[{"id":"another@local"}]`, "0", missing},
		{"picker installed", `[{"id":"tmt-picker@tmt"}]`, "0", ""},
		{"unfamiliar shape", `[{"title":"not an id"}]`, "0", ""},
		{"failed query", "[]", "1", ""},
		{"output limit", "oversized", "0", ""},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Setenv("TMT_FIXTURE_PICKER_BODY", scenario.body)
			t.Setenv("TMT_FIXTURE_PICKER_EXIT", scenario.status)
			var stdout, stderr bytes.Buffer
			if status := systemApplication().run(t.Context(), args, &stdout, &stderr); status != 0 || stderr.Len() != 0 {
				t.Fatalf("Go install claude: %d %s %s", status, &stdout, &stderr)
			}
			if got := hint(t, stdout.Bytes()); got != scenario.hint {
				t.Fatalf("Go pickerHint = %q, want %q", got, scenario.hint)
			}
			if native == "" {
				return
			}
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, native, args...)
			cmd.Dir = nativeWorld
			cmd.Env = append(tmuxtest.GuardEnv(), "TMT_FIXTURE_PICKER_BODY="+scenario.body, "TMT_FIXTURE_PICKER_EXIT="+scenario.status)
			for key, value := range nativeEnv {
				cmd.Env = append(cmd.Env, key+"="+value)
			}
			body, err := clitest.CombinedOutput(cmd)
			if err != nil {
				t.Fatalf("native install claude: %v %s", err, body)
			}
			if got := hint(t, body); got != scenario.hint {
				t.Fatalf("native pickerHint = %q, want %q", got, scenario.hint)
			}
		})
	}
}

func TestInstallPiExtensionConsentAndNativeManagedBytes(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (install): they write provider or installation state, so they run only in GitHub Actions")
	}
	if !flavor.NativeCompatible {
		t.Skip("shared installation targets require merged nativecompat")
	}
	type fixture struct {
		world, entry string
		env          map[string]string
	}
	prepare := func(t *testing.T) fixture {
		t.Helper()
		world := t.TempDir()
		env := installProviderFixture(t, world)
		fake := "#!/bin/sh\n[ \"$#\" -eq 1 ] && [ \"$1\" = --version ] || exit 95\nprintf '%s\\n' \"$TMT_FIXTURE_PI_VERSION\"\n"
		if err := os.WriteFile(filepath.Join(env["PATH"], "pi"), []byte(fake), 0700); err != nil {
			t.Fatal(err)
		}
		// Native detect_launcher takes the first executable tmt on PATH; a pi
		// that cannot run is passed over by the spawn that asks its version.
		launcher := []byte("#!/bin/sh\nexit 95\n")
		if err := os.Mkdir(filepath.Join(world, "first"), 0700); err != nil {
			t.Fatal(err)
		}
		for path, mode := range map[string]os.FileMode{
			filepath.Join(env["PATH"], "tmt"): 0700, filepath.Join(world, "first", "pi"): 0600,
		} {
			if err := os.WriteFile(path, launcher, mode); err != nil {
				t.Fatal(err)
			}
		}
		return fixture{world, filepath.Join(env["PI_CODING_AGENT_DIR"], "extensions", "tmt", "index.js"), env}
	}
	goFixture := prepare(t)
	for key, value := range goFixture.env {
		t.Setenv(key, value)
	}
	t.Setenv(flavor.EnvHome, filepath.Join(goFixture.world, "go-state"))
	// The native arm runs in its world; a relative PATH entry needs the same here.
	t.Chdir(goFixture.world)
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	nativeFixture := prepare(t)

	run := func(t *testing.T, f fixture, executable, search, version string, wantStatus int, flags ...string) []byte {
		t.Helper()
		args := append([]string{"install", "pi", "--json"}, flags...)
		if executable == "" {
			t.Setenv("PATH", search)
			t.Setenv("TMT_FIXTURE_PI_VERSION", version)
			var stdout, stderr bytes.Buffer
			if status := systemApplication().run(t.Context(), args, &stdout, &stderr); status != wantStatus || stderr.Len() != 0 {
				t.Fatalf("Go Pi publication %v: status %d, stdout %q, stderr %q", args, status, &stdout, &stderr)
			}
			return stdout.Bytes()
		}
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, executable, args...)
		cmd.Dir = f.world
		cmd.Env = append(tmuxtest.GuardEnv(), "TMT_FIXTURE_PI_VERSION="+version)
		for key, value := range f.env {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
		cmd.Env = append(cmd.Env, "PATH="+search)
		body, err := clitest.Output(cmd)
		if err != nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != wantStatus {
				t.Fatalf("native %v: %v %s", args, err, body)
			}
		} else if wantStatus != 0 {
			t.Fatalf("native %v exited zero: %s", args, body)
		}
		return body
	}
	readInstalled := func(t *testing.T, f fixture, launcher string, ready bool) string {
		t.Helper()
		entry := f.entry
		body, err := os.ReadFile(entry)
		if err != nil {
			t.Fatal(err)
		}
		marker, err := os.ReadFile(filepath.Join(filepath.Dir(entry), ".tmt-managed.json"))
		if err != nil {
			t.Fatal(err)
		}
		hash := sha256.New()
		fmt.Fprintf(hash, "index.js\x00%d\x00", len(body))
		hash.Write(body)
		if want := fmt.Sprintf(`{"owner":"tmt","digest":"%x"}`, hash.Sum(nil)); string(marker) != want {
			t.Fatalf("marker = %q, want %s", marker, want)
		}
		// Only the world root is masked: the launcher line is compared as written.
		masked := strings.ReplaceAll(string(body), f.world, "<world>")
		want := "<world>/" + launcher
		if flavor.Trial {
			// The trial keeps the same-file rule: another build on PATH is
			// never written, so it names the running executable.
			running, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			want = running
		}
		if !strings.Contains(masked, fmt.Sprintf("const HOOK_BIN = %q;\n", want)) ||
			!bytes.Contains(body, []byte(fmt.Sprintf("const STARTUP_READY = %t;", ready))) {
			t.Fatalf("wrong Pi extension launcher or startup evidence for %s, want %s ready=%t", entry, launcher, ready)
		}
		return masked
	}
	fixtures := []struct {
		setup fixture
		exe   string
	}{{goFixture, ""}}
	// The trial keeps the same-file launcher rule, so its bytes differ from
	// native's by design: the merged build is the pair, the trial runs alone.
	if native != "" && !flavor.Trial {
		fixtures = append(fixtures, struct {
			setup fixture
			exe   string
		}{nativeFixture, native})
	}
	var expected []string
	for _, implementation := range fixtures {
		f, executable := implementation.setup, implementation.exe
		search := f.env["PATH"]
		decode := func(body []byte, status string) {
			t.Helper()
			var report struct {
				PiExtension *install.PiExtensionReport
				Error       *struct{ Code string }
			}
			if err := json.Unmarshal(body, &report); err != nil {
				t.Fatalf("Pi report = %s (%v)", body, err)
			}
			switch status {
			case "skipped":
				if report.PiExtension != nil || report.Error != nil {
					t.Fatalf("skip report = %s", body)
				}
			case "refused":
				if report.Error == nil || report.Error.Code != "PI_EXTENSION_CONSENT_REQUIRED" {
					t.Fatalf("refusal report = %s", body)
				}
			default:
				if report.PiExtension == nil || report.PiExtension.Status != status || report.PiExtension.Path != f.entry {
					t.Fatalf("Pi report = %s, want %s %s", body, status, f.entry)
				}
			}
		}
		decode(run(t, f, executable, search, "1.5.2", 0, "--yes"), "skipped")
		decode(run(t, f, executable, search, "1.5.2", 1, "--extension"), "refused")
		if _, err := os.Lstat(filepath.Dir(f.entry)); !os.IsNotExist(err) {
			t.Fatalf("without consent created Pi extension directory: %v", err)
		}

		if err := os.MkdirAll(filepath.Dir(f.entry), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f.entry, []byte("foreign"), 0600); err != nil {
			t.Fatal(err)
		}
		decode(run(t, f, executable, search, "1.5.2", 0, "--extension", "--yes"), "blocked")
		if prior, err := os.ReadFile(f.entry); err != nil || string(prior) != "foreign" {
			t.Fatalf("foreign file = %q (%v)", prior, err)
		}
		if err := os.RemoveAll(filepath.Dir(f.entry)); err != nil {
			t.Fatal(err)
		}
		decode(run(t, f, executable, search, "1.5.2", 0, "--extension", "--yes"), "installed")
		decode(run(t, f, executable, search, "1.5.2", 0), "current")
		published := []string{readInstalled(t, f, "fake-bin/tmt", true)}
		decode(run(t, f, executable, search, "1.5.2-pre.1", 0), "refreshed")
		published = append(published, readInstalled(t, f, "fake-bin/tmt", false))
		// A pi that cannot run comes first: the version is asked of the next one.
		decode(run(t, f, executable, filepath.Join(f.world, "first")+string(os.PathListSeparator)+search, "1.5.2", 0), "refreshed")
		published = append(published, readInstalled(t, f, "fake-bin/tmt", true))
		// More than 1024 bytes of version output fails the check.
		decode(run(t, f, executable, search, "1.6.0 "+strings.Repeat("x", 2000), 0), "refreshed")
		published = append(published, readInstalled(t, f, "fake-bin/tmt", false))
		if expected == nil {
			expected = published
		} else if !slices.Equal(published, expected) {
			t.Fatal("Go and main Rust published different Pi extension bytes")
		}
	}
}

func TestIsolatedSharedInstallRefusesBeforePlanning(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (setup, install, extension install --skills): they write provider or installation state, so they run only in GitHub Actions")
	}
	if flavor.NativeCompatible {
		t.Skip("shared installation admission is specific to the isolated flavor")
	}
	world := t.TempDir()
	env := installProviderFixture(t, world)
	root := filepath.Join(world, "isolated")
	setPairedInstallFixtureRoot(env, root, false)
	for key, value := range env {
		t.Setenv(key, value)
	}
	for _, path := range []string{filepath.Join(env["HOME"], ".local"), env["CLAUDE_CONFIG_DIR"],
		env["CODEX_HOME"], env["ANTIGRAVITY_APP_DATA_DIR"], env["PI_CODING_AGENT_DIR"]} {
		// A loop fails if planning attempts to read a shared path, and keeps
		// this fixture independent of providers on the test machine.
		if err := os.Symlink(filepath.Base(path), path); err != nil {
			t.Fatal(err)
		}
	}
	before := snapshotInstallFixture(t, world)
	app := application{extensionAcquire: unexpectedGuidedAcquisition(t)}
	for _, args := range [][]string{
		{"setup", "--yes"}, {"setup", "claude", "--yes"}, {"setup", "codex", "--yes", "--remove"},
		{"setup", "agy", "--yes"}, {"install"}, {"install", "all", "--force"}, {"install", "codex"},
		{"install", "herdr", "--yes"}, {"install", "pi", "--extension", "--yes"},
		{"extension", "install", "ops", "--yes", "--skills", "--prefix", env["PREFIX"]},
	} {
		var stdout, stderr bytes.Buffer
		status := app.run(t.Context(), append(args, "--json"), &stdout, &stderr)
		if status != 1 || stderr.Len() != 0 || !bytes.Contains(stdout.Bytes(), []byte("\"code\":\"ISOLATED_INSTALLATION_REFUSED\"")) {
			t.Errorf("%q: status=%d stdout=%q stderr=%q", args, status, &stdout, &stderr)
		}
	}
	if after := snapshotInstallFixture(t, world); !reflect.DeepEqual(before, after) {
		t.Fatal("refused shared installation changed the private fixture")
	}
}

func TestIsolatedGuidanceRejectsExternalAndLinkedTargets(t *testing.T) {
	if flavor.NativeCompatible {
		t.Skip("isolated install requires a private explicit destination")
	}
	world := t.TempDir()
	root := filepath.Join(world, "isolated")
	outside := filepath.Join(world, "provider")
	for _, path := range []string{root, outside} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	alias := filepath.Join(root, "linked")
	if err := os.Symlink(outside, alias); err != nil {
		t.Fatal(err)
	}
	before := snapshotInstallFixture(t, world)
	for _, path := range []string{root, outside, filepath.Join(alias, "missing")} {
		if _, err := install.InstallPrivateGuidance(home.Root{Dir: root}, path); err == nil ||
			!strings.Contains(err.Error(), "Choose a --dir inside the isolated data root.") {
			t.Errorf("explicit directory %q returned %v", path, err)
		}
	}
	// Setting the isolated root itself to a native install directory
	// cannot make that directory an allowed target.
	privateHome := filepath.Join(world, "home")
	t.Setenv("HOME", privateHome)
	nativeBin := filepath.Join(privateHome, ".local", "bin")
	if _, err := install.InstallPrivateGuidance(home.Root{Dir: nativeBin}, filepath.Join(nativeBin, "skills")); err == nil ||
		!strings.Contains(err.Error(), "overlaps a shared installation directory") {
		t.Fatalf("native state override returned %v", err)
	}
	if after := snapshotInstallFixture(t, world); !reflect.DeepEqual(before, after) {
		t.Fatal("refused skill destinations changed the private fixture")
	}
}
