package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// TestIsolatedUninstallLeavesNativeIntegrations seeds what a native
// installation owns outside its prefix and data root: a TMT hook in each
// provider's settings, the Claude allowance mod, a marked Pi extension, the
// Herdr key block and a skill link. The isolated flavor refuses every setup
// and install that writes those places, so it owns none of them, and its
// uninstall must leave each one byte for byte, with and without --purge,
// while it deletes its own data root on --purge.
//
// The merged build runs the same seeds as the control: there uninstall is
// native's and removes the Claude and Codex hooks, the Pi extension and the
// Herdr block (run 47855815953), which shows those seeds are in the form
// uninstall recognises. The Antigravity hooks are in native's form too: its
// named hooks live under the container key "tmt", not "hooks"
// (setup/document.rs container_key), SessionStart as a flat command entry
// and PreToolUse grouped under the ask_question matcher
// (setup/shipped_hooks.rs); an earlier seed under "hooks" was owned by no
// arm, which is why run 47855815953 did not plan it. Two seeds are
// bystanders the control does not prove: the Claude mod, and the skill link,
// which uninstall removes only through the root's owner record, and none is
// seeded.
//
// Without --purge and with no managed release in the prefix the isolated plan
// is empty, so that pass exercises the planner; the --purge pass applies.
//
// HOSTED CI ONLY. This row executes the code that deletes provider hooks.
// Never run it on a developer or team host, not even by name: the guards
// below are a second line, not a licence.
// nativeAgyHooks is an Antigravity hooks.json as native's setup leaves it:
// the user's own key, then TMT's named hooks under "tmt".
func nativeAgyHooks(entry string) string {
	return fmt.Sprintf("{\n  \"userKey\": \"kept\",\n  \"tmt\": {\"SessionStart\": [%s], "+
		"\"PreToolUse\": [{\"matcher\": \"ask_question\", \"hooks\": [%s]}]}\n}\n", entry, entry)
}

func TestIsolatedUninstallLeavesNativeIntegrations(t *testing.T) {
	if flavor.Trial {
		t.Skip("the trial build is not uninstalled through this path")
	}
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted CI only: this row runs uninstall --yes against seeded provider settings")
	}
	build := cachedFixtureBuild(t.Context(), "../../cmd/tmt-go")
	if build.err != nil {
		t.Fatal(build.err)
	}
	realHome, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env := installProviderFixture(t, world)
	// Both flavors delete a data directory only when it carries their name.
	root := filepath.Join(env["HOME"], "state", flavor.Binary)
	env["TMT_HOME"], env["TMT_GO_HOME"] = root, filepath.Join(env["HOME"], "unused-go", "tmt-go")
	if !flavor.NativeCompatible {
		env["TMT_HOME"], env["TMT_GO_HOME"] = filepath.Join(env["HOME"], "native-state", "tmt"), root
	}
	env["HERDR_CONFIG_PATH"] = filepath.Join(world, "herdr.toml")
	prefix := env["PREFIX"]

	// The seeds, in the form native writes them.
	launcher := filepath.Join(world, "native-prefix", "bin", "tmt")
	hook := func(provider string) string {
		return fmt.Sprintf(`{"type":"command","command":%q,"timeout":3}`, core.CommandWord(launcher)+" __hook "+provider)
	}
	grouped := func(provider string) string {
		return fmt.Sprintf("{\n  \"theme\": \"dark\",\n  \"hooks\": {\"SessionStart\": [{\"hooks\": [%s]}]}\n}\n", hook(provider))
	}
	claudeSettings := filepath.Join(env["CLAUDE_CONFIG_DIR"], "settings.json")
	codexHooks := filepath.Join(env["CODEX_HOME"], "hooks.json")
	agyHooks := filepath.Join(env["HOME"], ".gemini", "config", "hooks.json")
	mod := filepath.Join(env["CLAUDE_CONFIG_DIR"], "tmt-allowance")
	pi := filepath.Join(env["PI_CODING_AGENT_DIR"], "extensions", "tmt")
	skill := filepath.Join(env["CLAUDE_CONFIG_DIR"], "skills", "tmt")
	store := filepath.Join(world, "native-skill-store", "tmt")
	const marker = `{"owner":"tmt","digest":"0000000000000000000000000000000000000000000000000000000000000000"}`
	herdr := "[ui]\ntheme = \"dark\"\n# BEGIN tmt herdr keys (managed by tmt install herdr)\n" +
		"[keys]\n# END tmt herdr keys\n"
	files := map[string]string{
		claudeSettings:                          grouped("claude"),
		codexHooks:                              grouped("codex"),
		agyHooks:                                nativeAgyHooks(hook("agy")),
		filepath.Join(mod, ".tmt-managed.json"): marker,
		filepath.Join(mod, "hooks", "hooks.json"):        "{}\n",
		filepath.Join(pi, ".tmt-managed.json"):           marker,
		filepath.Join(pi, "index.js"):                    "// native's Pi extension\n",
		env["HERDR_CONFIG_PATH"]:                         herdr,
		filepath.Join(store, "SKILL.md"):                 "native's skill\n",
		filepath.Join(root, "notes", "kept-until.md"):    "the flavor's own data\n",
		filepath.Join(env["TMT_HOME"], "placeholder"):    "",
		filepath.Join(env["TMT_GO_HOME"], "placeholder"): "",
	}

	// Before anything is written or run: every location the planner can
	// reach resolves under this test's temporary directory and away from the
	// real home.
	settings := []string{claudeSettings, codexHooks, agyHooks, filepath.Join(env["HOME"], ".codex", "hooks.json"),
		mod, pi, skill, store, env["HERDR_CONFIG_PATH"], root, launcher,
		filepath.Join(env["HOME"], ".agents", "skills"), filepath.Join(env["HOME"], ".pi"),
		filepath.Join(env["HOME"], ".config", "herdr", "config.toml")}
	uninstallWorldGuard(t, world, realHome, env, prefix, settings...)
	for name, value := range env {
		if !strings.HasPrefix(value, world+string(filepath.Separator)) {
			t.Fatalf("%s=%s is outside the test world %s", name, value, world)
		}
	}
	guard := realGuidanceSnapshot(realHome)

	for path, body := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(skill), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(store, skill); err != nil {
		t.Fatal(err)
	}
	// Herdr's own config check, for the merged control: any existing file.
	check := "#!/bin/sh\n[ \"$1\" = config ] && [ \"$2\" = check ] && [ -f \"$HERDR_CONFIG_PATH\" ] || exit 95\n"
	if err := os.WriteFile(filepath.Join(env["PATH"], "herdr"), []byte(check), 0700); err != nil {
		t.Fatal(err)
	}

	var child []string
	for name, value := range env {
		child = append(child, name+"="+value)
	}
	slices.Sort(child)
	child = append(child, "NO_COLOR=1", "LC_ALL=C")
	run := func(args ...string) (int, string) {
		t.Helper()
		result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
			Path: build.path, Args: args, Dir: world, Env: child, Timeout: 30 * time.Second, MaxOut: 256 << 10,
		})
		text := "stdout " + string(result.Stdout) + " stderr " + string(result.Stderr)
		if err != nil || result.Truncated {
			t.Fatalf("%q did not complete: %v, %s", args, err, text)
		}
		if strings.Contains(text, realHome) {
			t.Fatalf("%q names the real home: %s", args, text)
		}
		fmt.Fprintf(os.Stdout, "ISOLATED_UNINSTALL flavor=%s args=%q exit=%d %s\n", flavor.Binary, args, result.ExitCode, text)
		return result.ExitCode, text
	}
	// outside is everything in the world except the flavor's own data root.
	outside := func() map[string]installFixtureEntry {
		entries := snapshotInstallFixture(t, world)
		for path := range entries {
			if path == root || strings.HasPrefix(path, root+string(filepath.Separator)) {
				delete(entries, path)
			}
		}
		return entries
	}
	differences := func(before, after map[string]installFixtureEntry) []string {
		var changed []string
		for path, entry := range after {
			if previous, existed := before[path]; !existed {
				changed = append(changed, "added "+strings.TrimPrefix(path, world))
			} else if !reflect.DeepEqual(previous, entry) {
				changed = append(changed, "changed "+strings.TrimPrefix(path, world))
			}
		}
		for path := range before {
			if _, kept := after[path]; !kept {
				changed = append(changed, "removed "+strings.TrimPrefix(path, world))
			}
		}
		slices.Sort(changed)
		return changed
	}
	before := outside()
	defer func() {
		if after := realGuidanceSnapshot(realHome); after != guard {
			t.Errorf("the real home's guidance directories changed:\n%s\nwas:\n%s", after, guard)
		}
	}()

	// The preview alone changes nothing in either flavor, and without consent
	// nothing is removed. The isolated preview says in one line whose the
	// integrations are.
	status, text := run("uninstall", "--prefix", prefix, "--purge")
	if status != 1 || !strings.Contains(text, "explicit --yes") {
		t.Fatalf("preview without consent: exit %d, %s", status, text)
	}
	const untouched = "integrations belong to the native tmt installation and are untouched"
	if strings.Contains(text, untouched) == flavor.NativeCompatible {
		t.Errorf("preview note present = %t in the %s build: %s", !flavor.NativeCompatible, flavor.Binary, text)
	}
	if changed := differences(before, outside()); len(changed) != 0 {
		t.Fatalf("the preview changed the world: %q", changed)
	}
	if _, err := os.Lstat(root); err != nil {
		t.Fatalf("the preview removed the data root: %v", err)
	}

	if flavor.NativeCompatible {
		// Control: the merged build's uninstall is native's and removes them.
		if status, text := run("uninstall", "--prefix", prefix, "--yes", "--json"); status != 0 {
			t.Fatalf("merged uninstall: exit %d, %s", status, text)
		}
		for _, path := range []string{claudeSettings, codexHooks} {
			if body, err := os.ReadFile(path); err != nil || strings.Contains(string(body), "__hook") {
				t.Errorf("the control kept the hook in %s: %q, %v", path, body, err)
			}
		}
		if body, err := os.ReadFile(agyHooks); err != nil || strings.Contains(string(body), "__hook") ||
			!strings.Contains(string(body), `"userKey"`) {
			t.Errorf("the control kept the Antigravity hooks or dropped the user's key in %s: %q, %v", agyHooks, body, err)
		}
		if _, err := os.Lstat(pi); !os.IsNotExist(err) {
			t.Errorf("the control kept the marked Pi extension: %v", err)
		}
		if body, err := os.ReadFile(env["HERDR_CONFIG_PATH"]); err != nil || strings.Contains(string(body), "tmt herdr keys") {
			t.Errorf("the control kept the Herdr block: %q, %v", body, err)
		}
		fmt.Fprintf(os.Stdout, "ISOLATED_UNINSTALL control differences=%q\n", differences(before, outside()))
		return
	}

	for _, args := range [][]string{
		{"uninstall", "--prefix", prefix, "--yes", "--json"},
		{"uninstall", "--prefix", prefix, "--purge", "--yes", "--json"},
	} {
		status, text := run(args...)
		if status != 0 {
			t.Errorf("%q: exit %d, %s", args, status, text)
		}
		if changed := differences(before, outside()); len(changed) != 0 {
			t.Errorf("%q changed what the native installation owns: %q", args, changed)
		}
	}
	if _, err := os.Lstat(root); !os.IsNotExist(err) {
		t.Errorf("--purge left the isolated data root: %v", err)
	}
}

// TestUninstallRemovesProviderHooksMatchesNative pairs the merged build's
// uninstall with native's on the provider hooks: a private provider world
// per arm with a TMT hook in Claude's and Codex's grouped form and
// Antigravity's named form, each beside the user's own key. The row is the
// exit status, the --json document (the removed and kept lists; world and
// backup ids masked) and the three settings files afterwards.
//
// HOSTED CI ONLY, as the row above: it runs uninstall --yes against seeded
// provider settings.
func TestUninstallRemovesProviderHooksMatchesNative(t *testing.T) {
	if !flavor.NativeCompatible || flavor.Trial {
		t.Skip("the merged build's uninstall is the one native's is paired with")
	}
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted CI only: this row runs uninstall --yes against seeded provider settings")
	}
	build := cachedFixtureBuild(t.Context(), "../../cmd/tmt-go")
	if build.err != nil {
		t.Fatal(build.err)
	}
	realHome, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	guard := realGuidanceSnapshot(realHome)
	defer func() {
		if after := realGuidanceSnapshot(realHome); after != guard {
			t.Errorf("the real home's guidance directories changed:\n%s\nwas:\n%s", after, guard)
		}
	}()
	backup := regexp.MustCompile(`tmt-backup-[0-9a-f-]{36}`)
	arm := func(name, executable string) string {
		t.Helper()
		world, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		env := installProviderFixture(t, world)
		root := filepath.Join(env["HOME"], "state", "tmt")
		env["TMT_HOME"], env["TMT_GO_HOME"] = root, filepath.Join(env["HOME"], "unused-go", "tmt-go")
		env["HERDR_CONFIG_PATH"] = filepath.Join(world, "herdr.toml")
		prefix := env["PREFIX"]
		launcher := filepath.Join(world, "native-prefix", "bin", "tmt")
		hook := func(provider string) string {
			return fmt.Sprintf(`{"type":"command","command":%q,"timeout":3}`, core.CommandWord(launcher)+" __hook "+provider)
		}
		grouped := func(provider string) string {
			return fmt.Sprintf("{\n  \"userKey\": \"kept\",\n  \"hooks\": {\"SessionStart\": [{\"hooks\": [%s]}]}\n}\n", hook(provider))
		}
		settings := []struct{ provider, path, body string }{
			{"claude", filepath.Join(env["CLAUDE_CONFIG_DIR"], "settings.json"), grouped("claude")},
			{"codex", filepath.Join(env["CODEX_HOME"], "hooks.json"), grouped("codex")},
			{"agy", filepath.Join(env["HOME"], ".gemini", "config", "hooks.json"), nativeAgyHooks(hook("agy"))},
		}
		guarded := []string{root, launcher, env["HERDR_CONFIG_PATH"], filepath.Join(env["HOME"], ".codex", "hooks.json"),
			filepath.Join(env["HOME"], ".agents", "skills"), filepath.Join(env["HOME"], ".pi"),
			filepath.Join(env["HOME"], ".config", "herdr", "config.toml")}
		for _, file := range settings {
			guarded = append(guarded, file.path)
		}
		uninstallWorldGuard(t, world, realHome, env, prefix, guarded...)
		for key, value := range env {
			if !strings.HasPrefix(value, world+string(filepath.Separator)) {
				t.Fatalf("%s=%s is outside the test world %s", key, value, world)
			}
		}
		for _, file := range settings {
			if err := os.MkdirAll(filepath.Dir(file.path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file.path, []byte(file.body), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.MkdirAll(root, 0700); err != nil {
			t.Fatal(err)
		}
		var child []string
		for key, value := range env {
			child = append(child, key+"="+value)
		}
		slices.Sort(child)
		child = append(child, "NO_COLOR=1", "LC_ALL=C")
		result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
			Path: executable, Args: []string{"uninstall", "--prefix", prefix, "--yes", "--json"}, Dir: world, Env: child,
			Timeout: 30 * time.Second, MaxOut: 256 << 10,
		})
		if err != nil || result.Truncated {
			t.Fatalf("%s uninstall did not complete: %v, stdout %q stderr %q", name, err, result.Stdout, result.Stderr)
		}
		mask := func(text string) string {
			return backup.ReplaceAllString(strings.ReplaceAll(text, world, "<world>"), "tmt-backup-<id>")
		}
		row := fmt.Sprintf("exit=%d stdout=%q stderr=%q", result.ExitCode, mask(string(result.Stdout)), mask(string(result.Stderr)))
		if strings.Contains(row, realHome) {
			t.Fatalf("%s names the real home: %s", name, row)
		}
		for _, file := range settings {
			body, err := os.ReadFile(file.path)
			row += fmt.Sprintf(" %s=%q(%v)", file.provider, mask(string(body)), err)
			if err != nil || strings.Contains(string(body), "__hook") || !strings.Contains(string(body), `"userKey"`) {
				t.Errorf("%s: %s kept a TMT hook or lost the user's key: %q, %v", name, file.provider, body, err)
			}
		}
		t.Logf("UNINSTALL_PROVIDER_HOOKS arm=%s %s", name, row)
		return row
	}
	goRow := arm("go", build.path)
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native == "" {
		return
	}
	if nativeRow := arm("native", native); nativeRow != goRow {
		t.Errorf("uninstall of the provider hooks differs\n    go: %s\nnative: %s", goRow, nativeRow)
	}
}
