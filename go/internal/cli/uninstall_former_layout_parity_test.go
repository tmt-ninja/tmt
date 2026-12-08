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
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// stageFormerCLIRelease writes one CLI release under lib/<namespace> of
// prefix and selects it, as an installer left it: the payload, its receipt
// and the current pointer. Nothing in it is run.
func stageFormerCLIRelease(t *testing.T, prefix, namespace, id string) {
	t.Helper()
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported fixture target")
	}
	directory := filepath.Join(prefix, "lib", namespace, "releases", id)
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	digests := map[string]string{}
	for name, mode := range map[string]os.FileMode{"tmt": 0755, "LICENSE": 0644, "NATIVE-INSTALL.md": 0644, "THIRD-PARTY-NOTICES.txt": 0644} {
		body := []byte("fixture " + name)
		if err := os.WriteFile(filepath.Join(directory, name), body, mode); err != nil {
			t.Fatal(err)
		}
		digests[name] = fmt.Sprintf("%x", sha256.Sum256(body))
	}
	receipt, err := json.Marshal(map[string]any{
		"schema_version": 1, "release_id": id, "prefix": prefix, "version": "1.2.3-alpha.4", "channel": "alpha",
		"pinned_version": nil, "archive": "tmt-cli-" + target + ".tar.gz", "archive_sha256": strings.Repeat("0", 64),
		"target": target, "file_sha256": digests, "source": "local-archive",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "receipt.json"), receipt, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("releases", id), filepath.Join(prefix, "lib", namespace, "current")); err != nil {
		t.Fatal(err)
	}
}

// TestUninstallFormerCLILayoutMatchesNative pairs `uninstall` over a prefix
// that holds the CLI's FORMER layout (native_install/remove.rs): the plan
// without --yes, uninstall --yes and its repeat, in human and in JSON form,
// comparing status, stdout, stderr and the whole world tree after each row
// on both arms. Worlds:
//   - a verified former installation under lib/tmux-team with both command
//     links on the former target: native lists and removes the links and
//     the directory;
//   - command links on the managed and the former target with no
//     installation behind them: native removes the links;
//   - a lib/tmux-team that only has the name, and one with releases and no
//     activation: native refuses the uninstall, each with its own sentence,
//     and removes nothing.
//
// The prefix is private to the world, holds no extension and is never
// installed into by a command; the world guard runs before any row and the
// real-home guard after each arm. A moved installation with its former one
// retained is held by the install package's plan rows only: its current
// release must be a Go executable for Go's reader.
func TestUninstallFormerCLILayoutMatchesNative(t *testing.T) {
	if !flavor.NativeCompatible || flavor.Trial {
		t.Skip("shared installation targets require merged nativecompat")
	}
	// The Go arm calls the application in this process, so clitest's
	// hosted-only guard, which reads a command's argv, never sees these
	// uninstall rows. This is the same refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (uninstall): they remove installation state, so they run only in GitHub Actions")
	}
	realHome, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	before := realGuidanceSnapshot(realHome)
	type invoker func(args ...string) (int, string, string)
	type arm func(t *testing.T, world string, env map[string]string) invoker
	const former = "0c3d2a54-7e0f-4c0b-9d6e-0d2a4f6f1b11"
	formerTarget := filepath.Join("..", "lib", "tmux-team", "current", "tmt")
	managedTarget := filepath.Join("..", "lib", "tmt", "current", "tmt")
	worlds := []struct {
		name  string
		stage func(t *testing.T, prefix string)
		links map[string]string
	}{
		{"a verified former installation", func(t *testing.T, prefix string) { stageFormerCLIRelease(t, prefix, "tmux-team", former) },
			map[string]string{"tmt": formerTarget, "tmux-team": formerTarget}},
		{"links without an installation", func(t *testing.T, prefix string) {},
			map[string]string{"tmt": managedTarget, "tmux-team": formerTarget}},
		{"a lib/tmux-team that only has the name", func(t *testing.T, prefix string) {
			if err := os.MkdirAll(filepath.Join(prefix, "lib", "tmux-team"), 0700); err != nil {
				t.Fatal(err)
			}
		}, map[string]string{}},
		{"a lib/tmux-team with releases and no activation", func(t *testing.T, prefix string) {
			if err := os.MkdirAll(filepath.Join(prefix, "lib", "tmux-team", "releases"), 0700); err != nil {
				t.Fatal(err)
			}
		}, map[string]string{}},
	}
	sequence := func(t *testing.T, asJSON bool, run arm, binary string) []string {
		t.Helper()
		var rows []string
		for _, world := range worlds {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			env := installProviderFixture(t, root)
			env["TMT_HOME"] = filepath.Join(env["HOME"], "state", "tmt")
			env["TMT_GO_HOME"] = filepath.Join(env["HOME"], "state-go", "tmt")
			env["HERDR_CONFIG_PATH"] = filepath.Join(root, "herdr.toml")
			prefix := filepath.Join(root, "prefix-under-test")
			if err := os.MkdirAll(filepath.Join(prefix, "bin"), 0700); err != nil {
				t.Fatal(err)
			}
			world.stage(t, prefix)
			for name, target := range world.links {
				if err := os.Symlink(target, filepath.Join(prefix, "bin", name)); err != nil {
					t.Fatal(err)
				}
			}
			invoke := run(t, root, env)
			uninstallWorldGuard(t, root, realHome, env, prefix)
			mask := strings.NewReplacer(root, "<world>", "run "+binary+" ", "run <tmt> ", "Usage: "+binary+" ", "Usage: <tmt> ")
			for _, extra := range [][]string{{}, {"--yes"}, {"--yes"}} {
				args := append([]string{"uninstall", "--prefix", prefix}, extra...)
				if asJSON {
					args = append(args, "--json")
				}
				status, stdout, stderr := invoke(args...)
				rows = append(rows, fmt.Sprintf("%s: %s -> %d stdout=%q stderr=%q\n%s", world.name, strings.Join(args[3:], " "), status,
					mask.Replace(stdout), mask.Replace(stderr), mask.Replace(installMatrixTree(t, root))))
			}
		}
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
	for _, asJSON := range []bool{false, true} {
		results["go"][asJSON] = sequence(t, asJSON, goArm, flavor.Binary)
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
	for _, asJSON := range []bool{false, true} {
		results["native"][asJSON] = sequence(t, asJSON, nativeArm, "tmt")
	}
	if after := realGuidanceSnapshot(realHome); after != before {
		t.Fatalf("the native arm changed the real home's guidance targets:\nbefore %s\nafter  %s", before, after)
	}
	for _, asJSON := range []bool{false, true} {
		for i, goRow := range results["go"][asJSON] {
			if nativeRow := results["native"][asJSON][i]; goRow != nativeRow {
				t.Errorf("json=%t row %d differs\n    go: %s\nnative: %s", asJSON, i, goRow, nativeRow)
			}
		}
	}
}
