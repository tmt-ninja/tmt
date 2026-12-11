//go:build nativecompat && digestparity

package digestcmd

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/test/clitest"
)

type executableResult struct {
	code           int
	stdout, stderr string
}

func TestDigestExecutableOfflineMatchesNative(t *testing.T) {
	rust, goDigest := os.Getenv("TMT_GO_PARITY_DIGEST_NATIVE"), os.Getenv("TMT_GO_PARITY_DIGEST_GO")
	if !filepath.IsAbs(rust) || !filepath.IsAbs(goDigest) {
		t.Fatal("Digest parity requires both verified absolute executable paths")
	}
	wantSkill, err := os.ReadFile("../../../extensions/tmt-digest/skills/tmt-digest/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, arm := range []struct{ name, binary string }{{"native", rust}, {"go", goDigest}} {
		t.Run(arm.name, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			env := []string{"HOME=" + root, "TMT_HOME=" + filepath.Join(root, "native"),
				"TMT_GO_HOME=" + filepath.Join(root, "go"), "NO_COLOR=1",
				"TMT_EXECUTABLE=relative", "LC_ALL=C"}
			run := func(args ...string) executableResult {
				return runDigestExecutable(t, root, env, arm.binary, args...)
			}
			if got := run("skill"); got != (executableResult{stdout: string(wantSkill)}) {
				t.Fatalf("skill exit = %d, stderr = %q, canonical bytes = %t", got.code, got.stderr, got.stdout == string(wantSkill))
			}
			help := run("--help")
			for _, phrase := range []string{"Usage: tmt digest", "default to remove it", "Run tmt digest tick once a minute", "Examples:"} {
				if help.code != 0 || help.stderr != "" || !strings.Contains(help.stdout, phrase) {
					t.Fatalf("help missing %q: %+v", phrase, help)
				}
			}
			for _, args := range [][]string{nil, {"-h"}, {"help"}} {
				if got := run(args...); got != help {
					t.Fatalf("help alias %q differs from --help", args)
				}
			}
			for _, args := range [][]string{
				{"worker", "0s"}, {"global", "1s", "--max-count", "101"},
				{"tick", "--component-lease", "token"}, {"status"},
				{"status", "--window", "lifetime", "--max-buckets", "1", "--json"},
				{"decisions", "--recompute", "20m", "--json"},
				{"usage", "report", "--json", "--csv", "usage"},
			} {
				if got := run(args...); got.code != 2 || got.stdout != "" || !strings.Contains(got.stderr, "error:") {
					t.Fatalf("invalid arguments %q = %+v", args, got)
				}
			}
			expected := executableResult{code: 1, stdout: "{\"version\":1,\"error\":{\"code\":\"CORE_UNAVAILABLE\",\"message\":\"TMT_EXECUTABLE must be absolute\"}}\n"}
			for _, args := range [][]string{{"status", "--json"}, {"decisions", "--json"}, {"usage", "report", "--json"}} {
				if got := run(args...); got != expected {
					t.Fatalf("Core discovery %q = %+v, want %+v", args, got, expected)
				}
			}
			entries, err := os.ReadDir(root)
			if err != nil || len(entries) != 0 {
				t.Fatalf("offline commands changed fixture root: %v, %v", entries, err)
			}

			core := filepath.Join(root, "core-fixture")
			script := "#!/bin/sh\nprintf '%s\n' \"$*\"\nprintf forwarded > \"$HOME/forwarded\"\nexit 17\n"
			if err := os.WriteFile(core, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			got := runDigestExecutable(t, root, append(env, "TMT_EXECUTABLE="+core), arm.binary, "tick")
			if got != (executableResult{code: 17, stdout: "tick\n"}) {
				t.Fatalf("tick forwarding = %+v", got)
			}
			if marker, err := os.ReadFile(filepath.Join(root, "forwarded")); err != nil || string(marker) != "forwarded" {
				t.Fatalf("tick did not execute the private Core: %q, %v", marker, err)
			}
		})
	}
}

func runDigestExecutable(t *testing.T, root string, env []string, executable string, args ...string) executableResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Env, cmd.Dir = env, root
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := clitest.Run(cmd)
	var exit *exec.ExitError
	switch {
	case err == nil:
		return executableResult{stdout: stdout.String(), stderr: stderr.String()}
	case errors.As(err, &exit) && ctx.Err() == nil:
		return executableResult{exit.ExitCode(), stdout.String(), stderr.String()}
	default:
		t.Fatalf("run %s %q: %v (%s)", executable, args, err, stderr.String())
		return executableResult{}
	}
}
