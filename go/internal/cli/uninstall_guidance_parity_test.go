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
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/nativeguidance"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// uninstallWorldGuard refuses, before any uninstall row runs, a world whose
// HOME, XDG_*, TMT_HOME, TMT_GO_HOME, provider directories or prefix does
// not resolve under the world's own temp directory, or that equals or
// contains the real home. uninstall --yes deletes, so this prevents damage
// that the later mtime guard could only detect.
func uninstallWorldGuard(t *testing.T, world, realHome string, env map[string]string, prefix string, settings ...string) {
	t.Helper()
	resolve := func(path string) string {
		// An absent path resolves through its nearest existing ancestor.
		suffix := ""
		for {
			resolved, err := filepath.EvalSymlinks(path)
			if err == nil {
				return filepath.Join(resolved, suffix)
			}
			if !errors.Is(err, os.ErrNotExist) || filepath.Dir(path) == path {
				t.Fatalf("uninstall guard: cannot resolve %s: %v", path, err)
			}
			suffix = filepath.Join(filepath.Base(path), suffix)
			path = filepath.Dir(path)
		}
	}
	base, home := resolve(world), resolve(realHome)
	under := func(path, root string) bool {
		relative, err := filepath.Rel(root, path)
		return err == nil && relative != ".." && !strings.HasPrefix(relative, "../")
	}
	checked := map[string]string{"--prefix": prefix}
	for _, path := range settings {
		checked["settings "+path] = path
	}
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME",
		"TMT_HOME", "TMT_GO_HOME", "CLAUDE_CONFIG_DIR", "CODEX_HOME", "GEMINI_CLI_HOME", "PI_CODING_AGENT_DIR",
		"OPENCODE_CONFIG_DIR", "ANTIGRAVITY_APP_DATA_DIR", "HERDR_CONFIG_PATH"} {
		value, ok := env[name]
		if !ok || value == "" {
			t.Fatalf("uninstall guard: %s is not set to a private path", name)
		}
		checked[name] = value
	}
	for name, value := range checked {
		path := resolve(value)
		if !under(path, base) || path == base || under(home, path) || under(path, home) {
			t.Fatalf("uninstall guard: %s=%s (%s) is not private to %s or touches the real home %s", name, value, path, base, home)
		}
	}
}

// TestUninstallInstalledGuidanceMatchesNative pairs uninstall where there
// is something to remove. Each runtime's world is seeded by its own
// "install all" and one identity, and --prefix names a private prefix
// that holds only the test's own extension install, never the CLI. Rows,
// in human and in JSON form: uninstall without --yes, uninstall --yes,
// its repeat, and in a new world uninstall --purge --yes. Every row
// compares the status, stdout, stderr and the world tree after it (the
// data directories by existence). Only the world root and the binary name
// are masked. The world guard runs before any row, the real-home stat
// guard after each arm. The seed sets up Claude and Codex hooks in both
// worlds. The first world adds TMT's Pi extension, the Herdr back key and
// an extension (installed into the uninstall prefix) that owns a skill.
// The purge world adds the keeps: an edited Codex hook, an unparsable Agy
// file, a recorded hook for an unknown driver and a foreign Pi extension.
func TestUninstallInstalledGuidanceMatchesNative(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (install, setup, extension install --skills, uninstall): they write provider or installation state, so they run only in GitHub Actions")
	}
	if !flavor.NativeCompatible {
		t.Skip("shared installation targets require merged nativecompat")
	}
	realHome, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	before := realGuidanceSnapshot(realHome)
	type invoker func(args ...string) (int, string, string)
	type arm func(t *testing.T, world string, env map[string]string) invoker
	tree := func(world, executable string) string {
		// A managed Herdr block names the runtime's own executable.
		masks := []string{filepath.Join(world, "fake-bin", "tmt"), "<tmt>", executable, "<tmt>"}
		// The Pi marker's digest covers index.js's raw bytes, which name this
		// world's launcher: it is masked only as the digest recomputed from
		// index.js, so a wrong digest still differs.
		if body, err := os.ReadFile(filepath.Join(world, "pi", "extensions", "tmt", "index.js")); err == nil {
			hash := sha256.New()
			fmt.Fprintf(hash, "index.js\x00%d\x00", len(body))
			hash.Write(body)
			masks = append(masks, fmt.Sprintf("%x", hash.Sum(nil)), "<pi-mod-digest>")
		}
		lines := strings.NewReplacer(masks...).Replace(installMatrixTree(t, world, masks...))
		for _, dir := range []string{"home/state", "home/state-go"} {
			_, err := os.Lstat(filepath.Join(world, dir, "tmt"))
			lines += fmt.Sprintf("\n%s exists=%t", dir, err == nil)
		}
		return lines
	}
	sequence := func(t *testing.T, json bool, run arm, binary, executable string) []string {
		t.Helper()
		var rows []string
		world := func(purge bool) {
			// Claude setup refuses a linked path, and macOS links /var.
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			env := installProviderFixture(t, root)
			// Both runtimes delete a data directory only when it is named
			// tmt, and publish extension skills only from a store in HOME.
			env["TMT_HOME"] = filepath.Join(env["HOME"], "state", "tmt")
			env["TMT_GO_HOME"] = filepath.Join(env["HOME"], "state-go", "tmt")
			// The uninstall prefix holds only an extension the test installs
			// into it; the CLI itself is never installed there.
			prefix := filepath.Join(root, "prefix-under-test")
			// Herdr's config check is a fixture that accepts any existing file.
			env["HERDR_CONFIG_PATH"] = filepath.Join(root, "herdr.toml")
			if err := os.WriteFile(env["HERDR_CONFIG_PATH"], []byte("[ui]\ntheme = \"dark\"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			check := "#!/bin/sh\n[ \"$1\" = config ] && [ \"$2\" = check ] && [ -f \"$HERDR_CONFIG_PATH\" ] || exit 95\n"
			if err := os.WriteFile(filepath.Join(env["PATH"], "herdr"), []byte(check), 0700); err != nil {
				t.Fatal(err)
			}
			// Setup needs a stable launcher on PATH. It only records the
			// path; a stub that refuses to run keeps any stray call inert
			// (the Go arm's own executable is the test binary).
			launcher := filepath.Join(env["PATH"], "tmt")
			if err := os.WriteFile(launcher, []byte("#!/bin/sh\nexit 97\n"), 0700); err != nil {
				t.Fatal(err)
			}
			claudeSettings := filepath.Join(env["CLAUDE_CONFIG_DIR"], "settings.json")
			codexHooks := filepath.Join(env["CODEX_HOME"], "hooks.json")
			if err := os.MkdirAll(env["CLAUDE_CONFIG_DIR"], 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(claudeSettings, []byte("{\"theme\":\"dark\"}\n"), 0600); err != nil {
				t.Fatal(err)
			}
			invoke := run(t, root, env)
			// Every settings path setup writes is checked before setup runs.
			uninstallWorldGuard(t, root, realHome, env, prefix, claudeSettings, codexHooks,
				filepath.Join(env["HOME"], ".codex", "hooks.json"), filepath.Join(env["HOME"], ".gemini", "config", "hooks.json"))
			// The first world gets TMT's Pi extension, the purge world a
			// foreign directory at its path, which uninstall must keep.
			seeds := [][]string{{"install", "all"}, {"identity", "create", "Keeper"},
				{"setup", "claude", "--yes"}, {"setup", "codex", "--yes"}}
			if !purge {
				// An extension that owns a skill, through the real local
				// extension install path into its own private prefix.
				target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
				if !ok {
					t.Fatal("unsupported archive target")
				}
				name := "tmt-ops-" + target + ".tar.gz"
				manifest, archive := privateExtensionArchive(t, "ops", name, target, "1.2.3-alpha.4", "",
					map[string]string{"skills/ops-test/SKILL.md": "private bundled skill\n"})
				manifestPath, archivePath := filepath.Join(root, "manifest.json"), filepath.Join(root, name)
				for path, body := range map[string][]byte{manifestPath: manifest, archivePath: archive} {
					if err := os.WriteFile(path, body, 0600); err != nil {
						t.Fatal(err)
					}
				}
				seeds = append(seeds, []string{"install", "pi", "--extension", "--yes"}, []string{"install", "herdr", "--yes"},
					[]string{"extension", "install", "ops", "--prefix", prefix,
						"--archive", archivePath, "--manifest", manifestPath, "--skills", "--yes"})
			} else if err := os.MkdirAll(filepath.Join(env["PI_CODING_AGENT_DIR"], "extensions", "tmt"), 0700); err != nil {
				t.Fatal(err)
			}
			for _, seed := range seeds {
				if status, stdout, stderr := invoke(seed...); status != 0 {
					t.Fatalf("seed %v = %d %s %s", seed, status, stdout, stderr)
				}
			}
			if purge {
				// A duplicated TMT hook reads as edited, which uninstall keeps;
				// so are an unparsable settings file and a recorded hook for a
				// driver this TMT does not know.
				duplicateFirstSetupHook(t, codexHooks)
				agyHooks := filepath.Join(env["HOME"], ".gemini", "config", "hooks.json")
				if err := os.MkdirAll(filepath.Dir(agyHooks), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(agyHooks, []byte("{"), 0600); err != nil {
					t.Fatal(err)
				}
				recordUnknownSetupDriver(t, filepath.Join(env["TMT_HOME"], "setup-record.json"), filepath.Join(root, "zed", "settings.json"), launcher)
			}
			replacer := strings.NewReplacer(launcher, "<tmt>", root, "<world>", "run "+binary+" ", "run <tmt> ", "Usage: "+binary+" ", "Usage: <tmt> ")
			mask := backupMask{replacer}
			step := func(args ...string) {
				args = append([]string{"uninstall", "--prefix", prefix}, args...)
				if json {
					args = append(args, "--json")
				}
				status, stdout, stderr := invoke(args...)
				rows = append(rows, fmt.Sprintf("%s -> %d stdout=%q stderr=%q\n%s", strings.Join(args[3:], " "), status,
					mask.Replace(stdout), mask.Replace(stderr), mask.Replace(tree(root, executable))))
			}
			if purge {
				step("--purge", "--yes")
				return
			}
			step()
			step("--yes")
			// A file that held only TMT's hooks is deleted; one with the
			// user's own settings stays with them.
			if _, err := os.Lstat(codexHooks); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("codex hooks file left after uninstall: %v", err)
			}
			if body, err := os.ReadFile(claudeSettings); err != nil || !strings.Contains(string(body), `"theme":"dark"`) ||
				strings.Contains(string(body), "__hook") {
				t.Fatalf("claude settings after uninstall = %q (%v)", body, err)
			}
			// The extension's command and files go with TMT, as native
			// removes every product in the prefix before the CLI.
			for _, path := range []string{filepath.Join(prefix, "bin", "tmt-ops"), filepath.Join(prefix, "lib", "tmt-ops")} {
				if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("extension product left after uninstall: %s (%v)", path, err)
				}
			}
			// The extension's own skill link goes with TMT's.
			if _, err := os.Lstat(filepath.Join(env["CLAUDE_CONFIG_DIR"], "skills", "ops-test")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("extension-owned skill left after uninstall: %v", err)
			}
			// Removing the back key restores the user's own bytes exactly.
			if body, err := os.ReadFile(env["HERDR_CONFIG_PATH"]); err != nil || string(body) != "[ui]\ntheme = \"dark\"\n" {
				t.Fatalf("Herdr config after uninstall = %q (%v)", body, err)
			}
			step("--yes")
		}
		world(false)
		world(true)
		return rows
	}
	goArm := func(t *testing.T, world string, env map[string]string) invoker {
		for name, value := range env {
			t.Setenv(name, value)
		}
		if home, err := invoke.UserHomeDir(); err != nil || home != env["HOME"] {
			t.Fatalf("Go would resolve the user home to %q (%v), not the world's %q", home, err, env["HOME"])
		}
		return func(args ...string) (int, string, string) {
			var stdout, stderr bytes.Buffer
			app := application{hookFlusherExecutable: filepath.Join(world, "unmanaged")}
			status := app.run(t.Context(), args, &stdout, &stderr)
			return status, stdout.String(), stderr.String()
		}
	}
	goExecutable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	results := map[string]map[bool][]string{"go": {}, "native": {}}
	for _, json := range []bool{false, true} {
		results["go"][json] = sequence(t, json, goArm, flavor.Binary, goExecutable)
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
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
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
		results["native"][json] = sequence(t, json, nativeArm, "tmt", native)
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

// backupMask also masks the random id in settings backup names.
type backupMask struct{ *strings.Replacer }

var settingsBackupName = regexp.MustCompile(`settings\.tmt-backup-[0-9A-Za-z-]+\.json`)

func (m backupMask) Replace(text string) string {
	return settingsBackupName.ReplaceAllString(m.Replacer.Replace(text), "settings.tmt-backup-<id>.json")
}

// duplicateFirstSetupHook repeats the first entry of the first event in a
// settings file's hooks object, the shape setup reads as an edited hook.
func duplicateFirstSetupHook(t *testing.T, path string) {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal(body, &document); err != nil {
		t.Fatal(err)
	}
	hooks, _ := document["hooks"].(map[string]any)
	events := make([]string, 0, len(hooks))
	for name := range hooks {
		events = append(events, name)
	}
	slices.Sort(events)
	for _, name := range events {
		if entries, ok := hooks[name].([]any); ok && len(entries) != 0 {
			hooks[name] = append(entries, entries[0])
			edited, err := json.Marshal(document)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, edited, 0600); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatalf("no setup hook to duplicate in %s: %s", path, body)
}

// recordUnknownSetupDriver adds a setup record entry for a driver no TMT
// build knows, keeping the record's other fields.
func recordUnknownSetupDriver(t *testing.T, path, settings, launcher string) {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var record map[string]any
	if err := json.Unmarshal(body, &record); err != nil {
		t.Fatal(err)
	}
	hooks, _ := record["hooks"].([]any)
	record["hooks"] = append(hooks, map[string]any{"driver": "zed", "settings": settings, "launcher": launcher})
	edited, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, edited, 0600); err != nil {
		t.Fatal(err)
	}
}
