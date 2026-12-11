package cli

import (
	"bytes"
	"context"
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
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// TestExtensionLifecycleHumanMatchesNative pairs the human form of an
// official extension's lifecycle in one private prefix: a local-archive
// install with skills, its repeat, ls, rm without --yes, rm --yes, ls and
// the rm repeat. Every row compares the status, stdout, stderr and the
// world tree. Only the world root, the launcher and the runtime's own
// executable are masked. ls never runs --check, and a loopback-only proxy
// fails any network use. The world guard runs before the first write, the
// real-home stat guard after each arm.
func TestExtensionLifecycleHumanMatchesNative(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (extension install --skills, extension rm): they write provider or installation state, so they run only in GitHub Actions")
	}
	if !flavor.NativeCompatible {
		t.Skip("shared installation targets require merged nativecompat")
	}
	if flavor.Trial {
		t.Skip("trial extension installation is covered separately")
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
	sequence := func(t *testing.T, run arm, executable string) []string {
		t.Helper()
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		env := installProviderFixture(t, root)
		env["TMT_HOME"] = filepath.Join(env["HOME"], "state", "tmt")
		env["TMT_GO_HOME"] = filepath.Join(env["HOME"], "state-go", "tmt")
		env["HERDR_CONFIG_PATH"] = filepath.Join(root, "herdr.toml")
		env["HTTPS_PROXY"], env["HTTP_PROXY"] = "http://127.0.0.1:1", "http://127.0.0.1:1"
		prefix := filepath.Join(root, "prefix-under-test")
		launcher := filepath.Join(env["PATH"], "tmt")
		if err := os.WriteFile(launcher, []byte("#!/bin/sh\nexit 97\n"), 0700); err != nil {
			t.Fatal(err)
		}
		invoke := run(t, root, env)
		uninstallWorldGuard(t, root, realHome, env, prefix)
		name := "tmt-ops-" + target + ".tar.gz"
		manifest, archive := privateExtensionArchive(t, "ops", name, target, "1.2.3-alpha.4", "",
			map[string]string{"skills/ops-test/SKILL.md": "private bundled skill\n"})
		manifestPath, archivePath := filepath.Join(root, "manifest.json"), filepath.Join(root, name)
		for path, body := range map[string][]byte{manifestPath: manifest, archivePath: archive} {
			if err := os.WriteFile(path, body, 0600); err != nil {
				t.Fatal(err)
			}
		}
		mask := backupMask{strings.NewReplacer(launcher, "<tmt>", executable, "<tmt>", root, "<world>")}
		var rows []string
		step := func(args ...string) {
			status, stdout, stderr := invoke(args...)
			tree := installMatrixTree(t, root, launcher, "<tmt>", executable, "<tmt>")
			rows = append(rows, fmt.Sprintf("%s -> %d stdout=%q stderr=%q\n%s", mask.Replace(strings.Join(args, " ")), status,
				mask.Replace(stdout), mask.Replace(stderr), mask.Replace(tree)))
		}
		install := []string{"extension", "install", "ops", "--prefix", prefix, "--archive", archivePath,
			"--manifest", manifestPath, "--skills", "--yes"}
		step(install...)
		step(install...)
		step("extension", "ls", "--prefix", prefix)
		step("extension", "rm", "ops", "--prefix", prefix)
		step("extension", "rm", "ops", "--prefix", prefix, "--yes")
		step("extension", "ls", "--prefix", prefix)
		step("extension", "rm", "ops", "--prefix", prefix, "--yes")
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
	goRows := sequence(t, goArm, goExecutable)
	if after := realGuidanceSnapshot(realHome); after != before {
		t.Fatalf("the Go arm changed the real home's guidance targets:\nbefore %s\nafter  %s", before, after)
	}
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native == "" {
		for _, row := range goRows {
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
	nativeRows := sequence(t, nativeArm, native)
	if after := realGuidanceSnapshot(realHome); after != before {
		t.Fatalf("the native arm changed the real home's guidance targets:\nbefore %s\nafter  %s", before, after)
	}
	for i, goRow := range goRows {
		if goRow != nativeRows[i] {
			t.Errorf("row %d differs\n    go: %s\nnative: %s", i, goRow, nativeRows[i])
		}
	}
}
