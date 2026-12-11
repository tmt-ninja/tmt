package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// Uninstall through a Claude configuration directory that is a link (a
// dotfiles-managed ~/.claude), with TMT's hooks and its mod behind the
// link: native removes the hooks, the mod, the record entry and the lock
// (setup/removal.rs remove_hooks :108-125, remove_mod :135-140), and so does
// Go since Ben's answer on the four linked places. Each arm sets up Claude
// with usage on in its own world, whose CLAUDE_CONFIG_DIR is a link that
// stays inside that world (the one variable clitest admits so), then runs
// the uninstall preview, uninstall --yes and its repeat. Every row compares
// the status, stdout, stderr and the world tree; only the world root, the
// launcher and the binary name are masked.
func TestUninstallThroughALinkedClaudeDirectoryMatchesNative(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (setup, uninstall): they write provider or installation state, so they run only in GitHub Actions")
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
	sequence := func(t *testing.T, json bool, run arm, binary string) []string {
		t.Helper()
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		env := installProviderFixture(t, root)
		env["TMT_HOME"] = filepath.Join(env["HOME"], "state", "tmt")
		env["TMT_GO_HOME"] = filepath.Join(env["HOME"], "state-go", "tmt")
		prefix := filepath.Join(root, "prefix-under-test")
		// The world guard wants Herdr's configuration named inside the
		// world, as the model does: a user's own file and a check that
		// accepts any existing one. No Herdr key is installed here.
		env["HERDR_CONFIG_PATH"] = filepath.Join(root, "herdr.toml")
		if err := os.WriteFile(env["HERDR_CONFIG_PATH"], []byte("[ui]\ntheme = \"dark\"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		check := "#!/bin/sh\n[ \"$1\" = config ] && [ \"$2\" = check ] && [ -f \"$HERDR_CONFIG_PATH\" ] || exit 95\n"
		if err := os.WriteFile(filepath.Join(env["PATH"], "herdr"), []byte(check), 0700); err != nil {
			t.Fatal(err)
		}
		launcher := filepath.Join(env["PATH"], "tmt")
		if err := os.WriteFile(launcher, []byte("#!/bin/sh\nexit 97\n"), 0700); err != nil {
			t.Fatal(err)
		}
		// The configuration directory is a link to a directory beside it.
		dotfiles := filepath.Join(root, "dotfiles-claude")
		if err := os.Mkdir(dotfiles, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dotfiles, env["CLAUDE_CONFIG_DIR"]); err != nil {
			t.Fatal(err)
		}
		settings := filepath.Join(dotfiles, "settings.json")
		if err := os.WriteFile(settings, []byte("{\"theme\":\"dark\"}\n"), 0600); err != nil {
			t.Fatal(err)
		}
		mod := filepath.Join(dotfiles, "skills", "tmt-allowance")
		call := run(t, root, env)
		uninstallWorldGuard(t, root, realHome, env, prefix, filepath.Join(env["CLAUDE_CONFIG_DIR"], "settings.json"), settings,
			filepath.Join(env["HOME"], ".codex", "hooks.json"), filepath.Join(env["HOME"], ".gemini", "config", "hooks.json"))
		if status, stdout, stderr := call("setup", "claude", "--usage", "--yes"); status != 0 {
			t.Fatalf("seed setup claude = %d %s %s", status, stdout, stderr)
		}
		// The seed wrote through the link: the hooks and the mod are behind it.
		if body, err := os.ReadFile(settings); err != nil || !strings.Contains(string(body), "__hook") {
			t.Fatalf("settings behind the link after setup = %q (%v)", body, err)
		}
		if info, err := os.Lstat(mod); err != nil || !info.IsDir() {
			t.Fatalf("the mod behind the link after setup: %v", err)
		}
		mask := backupMask{strings.NewReplacer(launcher, "<tmt>", root, "<world>", "run "+binary+" ", "run <tmt> ", "Usage: "+binary+" ", "Usage: <tmt> ")}
		var rows []string
		step := func(args ...string) {
			args = append([]string{"uninstall", "--prefix", prefix}, args...)
			if json {
				args = append(args, "--json")
			}
			status, stdout, stderr := call(args...)
			tree := installMatrixTree(t, root)
			for _, dir := range []string{"home/state", "home/state-go"} {
				_, err := os.Lstat(filepath.Join(root, dir, "tmt"))
				tree += fmt.Sprintf("\n%s exists=%t", dir, err == nil)
			}
			rows = append(rows, fmt.Sprintf("%s -> %d stdout=%q stderr=%q\n%s", strings.Join(args[3:], " "), status,
				mask.Replace(stdout), mask.Replace(stderr), mask.Replace(tree)))
		}
		step()
		step("--yes")
		// What TMT put behind the link is gone, the user's own settings and
		// the link itself stay.
		if _, err := os.Lstat(mod); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the mod behind the link after uninstall: %v", err)
		}
		if body, err := os.ReadFile(settings); err != nil || !strings.Contains(string(body), `"theme":"dark"`) ||
			strings.Contains(string(body), "__hook") {
			t.Fatalf("settings behind the link after uninstall = %q (%v)", body, err)
		}
		if target, err := os.Readlink(env["CLAUDE_CONFIG_DIR"]); err != nil || target != dotfiles {
			t.Fatalf("the linked configuration directory after uninstall = %q, %v", target, err)
		}
		step("--yes")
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
	results := map[string]map[bool][]string{"go": {}, "native": {}}
	for _, json := range []bool{false, true} {
		results["go"][json] = sequence(t, json, goArm, flavor.Binary)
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
		results["native"][json] = sequence(t, json, nativeArm, "tmt")
	}
	if after := realGuidanceSnapshot(realHome); after != before {
		t.Fatalf("the native arm changed the real home's guidance targets:\nbefore %s\nafter  %s", before, after)
	}
	for _, json := range []bool{false, true} {
		for i, goRow := range results["go"][json] {
			if nativeRow := results["native"][json][i]; goRow != nativeRow {
				t.Errorf("json=%t row %d differs\n    go: %s\nnative: %s", json, i, goRow, nativeRow)
			}
		}
	}
}
