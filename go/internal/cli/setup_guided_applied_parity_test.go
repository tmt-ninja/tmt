package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/nativeguidance"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// TestGuidedSetupAppliedMatchesNative pairs Ben's first-run path, the
// applied guided setup: 'setup --yes', its repeat and then 'setup --json',
// in human and in JSON form, each form in a fresh private world. Claude,
// Codex and Pi are on the world PATH, and Claude's settings already hold a
// user setting. Guided setup selects every official extension, so all four
// are installed first from local archives into the world's default prefix
// (HOME/.local) and --yes acquires nothing; a loopback-only proxy fails any
// acquisition loudly. Every row compares the status, stdout, stderr and the
// world tree. Only the world root, the launcher and backup ids are masked.
// The world guard runs before setup, the real-home stat guard after each arm.
func TestGuidedSetupAppliedMatchesNative(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (extension install --skills, setup): they write provider or installation state, so they run only in GitHub Actions")
	}
	if !flavor.NativeCompatible {
		t.Skip("shared installation targets require merged nativecompat")
	}
	if flavor.Trial {
		t.Skip("trial setup is covered separately")
	}
	realHome, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	before := realGuidanceSnapshot(realHome)
	goExecutable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported archive target")
	}
	type invoker func(args ...string) (int, string, string)
	type arm func(t *testing.T, world string, env map[string]string) invoker
	sequence := func(t *testing.T, asJSON bool, run arm, executable string) []string {
		t.Helper()
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		env := installProviderFixture(t, root)
		env["TMT_HOME"] = filepath.Join(env["HOME"], "state", "tmt")
		env["TMT_GO_HOME"] = filepath.Join(env["HOME"], "state-go", "tmt")
		env["HTTPS_PROXY"], env["HTTP_PROXY"] = "http://127.0.0.1:1", "http://127.0.0.1:1"
		env["HERDR_CONFIG_PATH"] = filepath.Join(root, "herdr.toml")
		prefix := filepath.Join(env["HOME"], ".local")
		launcher := filepath.Join(env["PATH"], "tmt")
		for _, name := range []string{"tmt", "claude", "codex", "pi"} {
			if err := os.WriteFile(filepath.Join(env["PATH"], name), []byte("#!/bin/sh\nexit 97\n"), 0700); err != nil {
				t.Fatal(err)
			}
		}
		claudeSettings := filepath.Join(env["CLAUDE_CONFIG_DIR"], "settings.json")
		if err := os.MkdirAll(env["CLAUDE_CONFIG_DIR"], 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(claudeSettings, []byte("{\"theme\":\"dark\"}\n"), 0600); err != nil {
			t.Fatal(err)
		}
		invoke := run(t, root, env)
		// Every path setup or the extension installs write is checked first.
		uninstallWorldGuard(t, root, realHome, env, prefix, claudeSettings, filepath.Join(env["CODEX_HOME"], "hooks.json"),
			filepath.Join(env["HOME"], ".codex", "hooks.json"), filepath.Join(env["HOME"], ".gemini", "config", "hooks.json"),
			filepath.Join(env["PI_CODING_AGENT_DIR"], "extensions"))
		for _, product := range uninstallExtensionProductNames {
			name := "tmt-" + product + "-" + target + ".tar.gz"
			manifest, archive := privateExtensionArchive(t, product, name, target, "1.2.3-alpha.4", "",
				map[string]string{"skills/" + product + "-test/SKILL.md": "private bundled skill\n"})
			manifestPath, archivePath := filepath.Join(root, product+"-manifest.json"), filepath.Join(root, name)
			for path, body := range map[string][]byte{manifestPath: manifest, archivePath: archive} {
				if err := os.WriteFile(path, body, 0600); err != nil {
					t.Fatal(err)
				}
			}
			args := []string{"extension", "install", product, "--prefix", prefix, "--archive", archivePath,
				"--manifest", manifestPath, "--skills", "--yes"}
			if status, stdout, stderr := invoke(args...); status != 0 {
				t.Fatalf("seed %v = %d %s %s", args, status, stdout, stderr)
			}
		}
		replacer := strings.NewReplacer(launcher, "<tmt>", root, "<world>")
		mask := backupMask{replacer}
		var rows []string
		step := func(args ...string) {
			status, stdout, stderr := invoke(args...)
			tree := installMatrixTree(t, root, launcher, "<tmt>", executable, "<tmt>")
			rows = append(rows, fmt.Sprintf("%s -> %d stdout=%q stderr=%q\n%s", strings.Join(args, " "), status,
				mask.Replace(stdout), mask.Replace(stderr), mask.Replace(tree)))
		}
		form := func(args ...string) []string {
			if asJSON {
				return append(args, "--json")
			}
			return args
		}
		step(form("setup", "--yes")...)
		// The user's own Claude setting stays beside TMT's hooks.
		if body, err := os.ReadFile(claudeSettings); err != nil || !strings.Contains(string(body), `"theme"`) ||
			!strings.Contains(string(body), "__hook") {
			t.Fatalf("claude settings after setup = %q (%v)", body, err)
		}
		step(form("setup", "--yes")...)
		step("setup", "--json")
		// A second Claude configuration directory beside the first, in the
		// same world: the record then holds two settings paths of one
		// driver whose order by path components (native sorts a PathBuf,
		// setup/record.rs :17-26, :186, :268) and as text differ, since
		// "claude-work/" sorts before "claude/" as text and after it by
		// components. The record lives under the Core root, which the tree
		// rows leave out, so its settings are a row of their own, in the
		// order the file holds them.
		work := maps.Clone(env)
		work["CLAUDE_CONFIG_DIR"] = env["CLAUDE_CONFIG_DIR"] + "-work"
		workSettings := filepath.Join(work["CLAUDE_CONFIG_DIR"], "settings.json")
		uninstallWorldGuard(t, root, realHome, work, prefix, workSettings)
		second := run(t, root, work)
		status, stdout, stderr := second(form("setup", "--yes")...)
		rows = append(rows, fmt.Sprintf("second Claude directory: setup --yes -> %d stdout=%q stderr=%q", status,
			mask.Replace(stdout), mask.Replace(stderr)))
		record, err := os.ReadFile(filepath.Join(env["TMT_HOME"], "setup-record.json"))
		if err != nil {
			t.Fatal(err)
		}
		var recorded []string
		for _, match := range regexp.MustCompile(`"settings"\s*:\s*"([^"]*)"`).FindAllSubmatch(record, -1) {
			recorded = append(recorded, string(match[1]))
		}
		if !slices.Contains(recorded, claudeSettings) || !slices.Contains(recorded, workSettings) {
			t.Fatalf("the setup record does not hold both Claude directories (%v): %s", recorded, record)
		}
		rows = append(rows, "recorded settings, in file order: "+mask.Replace(strings.Join(recorded, " ")))
		// Back to the first directory for the rows that follow.
		invoke = run(t, root, env)
		if asJSON {
			agyLink := filepath.Join(env["HOME"], ".gemini", "config", "hooks.json")
			agyTarget := filepath.Join(root, "shared-settings.json")
			uninstallWorldGuard(t, root, realHome, env, prefix, agyLink, agyTarget)
			if err := os.MkdirAll(filepath.Dir(agyLink), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(agyTarget, agyLink); err != nil {
				t.Fatal(err)
			}
			const fakeAgy = "#!/bin/sh\n: > \"$HOME/ran-agy\"\nexit 97\n"
			if err := os.WriteFile(filepath.Join(env["PATH"], "agy"), []byte(fakeAgy), 0700); err != nil {
				t.Fatal(err)
			}
			status, stdout, stderr := invoke("setup", "--yes", "--json")
			var dangling struct {
				Kept []struct{ Path, Reason string }
			}
			if err := json.Unmarshal([]byte(stdout), &dangling); err != nil || status != 0 ||
				len(dangling.Kept) != 1 || dangling.Kept[0].Path != agyLink || !strings.Contains(dangling.Kept[0].Reason, "symlink") {
				t.Fatalf("dangling Agy target: exit=%d stdout=%q stderr=%q (%v)", status, stdout, stderr, err)
			}
			if _, err := os.Stat(agyTarget); !os.IsNotExist(err) {
				t.Fatalf("dangling setup created the target: %v", err)
			}
			const original = `{"hooks":{"BeforeTool":[{"name":"g","command":"true"}]}}` + "\n"
			if err := os.WriteFile(agyTarget, []byte(original), 0600); err != nil {
				t.Fatal(err)
			}
			uninstallWorldGuard(t, root, realHome, env, prefix, agyLink, agyTarget)
			before := snapshotInstallFixture(t, root)
			status, stdout, stderr = invoke("setup")
			if status != 1 || !strings.Contains(stdout, "~/.gemini/config/hooks.json -> "+agyTarget) ||
				!strings.Contains(stderr, "pass --yes to apply the plan") {
				t.Fatalf("linked Agy preview: exit=%d stdout=%q stderr=%q", status, stdout, stderr)
			}
			if after := snapshotInstallFixture(t, root); !reflect.DeepEqual(before, after) {
				t.Fatal("linked Agy preview changed the private namespace")
			}
			status, stdout, stderr = invoke("setup", "--yes", "--json")
			var applied struct{ Applied bool }
			if err := json.Unmarshal([]byte(stdout), &applied); err != nil || status != 0 || !applied.Applied {
				t.Fatalf("linked Agy apply: exit=%d stdout=%q stderr=%q (%v)", status, stdout, stderr, err)
			}
			if target, err := os.Readlink(agyLink); err != nil || target != agyTarget {
				t.Fatalf("setup replaced the provider link: %q (%v)", target, err)
			}
			body, err := os.ReadFile(agyTarget)
			if err != nil || !bytes.Contains(body, []byte("__hook agy")) || !bytes.Contains(body, []byte(`"g"`)) {
				t.Fatalf("linked Agy target did not retain the user hook and gain TMT hooks: %q (%v)", body, err)
			}
			if _, err := os.Stat(filepath.Join(env["HOME"], "ran-agy")); !os.IsNotExist(err) {
				t.Fatalf("setup executed the fake Agy provider: %v", err)
			}
			rows = append(rows, "linked Agy target: "+mask.Replace(string(body)))
		}
		return rows
	}
	goArm := func(t *testing.T, world string, env map[string]string) invoker {
		for name, value := range env {
			t.Setenv(name, value)
		}
		return func(args ...string) (int, string, string) {
			var stdout, stderr bytes.Buffer
			app := application{hookFlusherExecutable: filepath.Join(world, "unmanaged")}
			status := app.run(t.Context(), args, &stdout, &stderr)
			return status, stdout.String(), stderr.String()
		}
	}
	results := map[string]map[bool][]string{"go": {}, "native": {}}
	for _, json := range []bool{false, true} {
		results["go"][json] = sequence(t, json, goArm, goExecutable)
	}
	if after := realGuidanceSnapshot(realHome); after != before {
		t.Fatalf("the Go arm changed the real home's guidance targets:\nbefore %s\nafter  %s", before, after)
	}
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native == "" {
		for _, row := range results["go"][false] {
			t.Logf("go: %s", strings.SplitN(row, "\n", 2)[0])
		}
		return
	}
	nativeArm := func(t *testing.T, world string, env map[string]string) invoker {
		list := tmuxtest.GuardEnv()
		for name, value := range env {
			list = append(list, name+"="+value)
		}
		return func(args ...string) (int, string, string) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, native, args...)
			cmd.Dir, cmd.Env = world, list
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			err := clitest.Run(cmd)
			status := 0
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				status = exit.ExitCode()
			} else if err != nil {
				t.Fatalf("native %v: %v", args, err)
			}
			return status, stdout.String(), stderr.String()
		}
	}
	for _, json := range []bool{false, true} {
		results["native"][json] = sequence(t, json, nativeArm, native)
	}
	if after := realGuidanceSnapshot(realHome); after != before {
		t.Fatalf("the native arm changed the real home's guidance targets:\nbefore %s\nafter  %s", before, after)
	}
	// The skills tree is the guidance's source of truth; the rest is native's.
	guidance := nativeguidance.Replacer(t, native)
	for _, json := range []bool{false, true} {
		for i, goRow := range results["go"][json] {
			if nativeRow := guidance.Replace(results["native"][json][i]); goRow != nativeRow {
				t.Errorf("json=%t row %d differs\n    go: %s\nnative: %s", json, i, goRow, nativeRow)
			}
		}
	}
}

// uninstallExtensionProductNames are the official extensions guided setup
// offers, in native's product order.
var uninstallExtensionProductNames = []string{"ops", "remote", "colab", "digest"}
