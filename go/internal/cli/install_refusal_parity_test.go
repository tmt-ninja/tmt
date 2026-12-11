package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/nativeguidance"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// TestInstallLockRefusalsAndFileLeavesMatchNative pairs, in human and JSON
// form and each in its own fresh world, the skill installation lock's
// refusal of a directory at its path (a held lock is paired in
// adapters/install, where the test may take one) and publication over a regular file and over a link to one at a skill target
// (native files.rs replace_link). Every row compares the status, stdout,
// stderr and the tree written; only the world root is masked.
func TestInstallLockDirectoryAndFileLeavesMatchNative(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (install): they write provider or installation state, so they run only in GitHub Actions")
	}
	if !flavor.NativeCompatible || flavor.Trial {
		t.Skip("only the merged build publishes over an occupied skill target")
	}
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	type row struct{ status, stdout, stderr, tree string }
	scenarios := []struct {
		name    string
		prepare func(t *testing.T, world string) (release func())
	}{
		{"a directory at the lock path", func(t *testing.T, world string) func() {
			if err := os.MkdirAll(filepath.Join(world, "state", "skill-install.lock"), 0700); err != nil {
				t.Fatal(err)
			}
			return func() {}
		}},
		{"a regular file at the target", func(t *testing.T, world string) func() {
			if err := os.Mkdir(filepath.Join(world, "skills"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(world, "skills", "tmt"), []byte("a file of the user\n"), 0700); err != nil {
				t.Fatal(err)
			}
			return func() {}
		}},
		{"a link to a regular file at the target", func(t *testing.T, world string) func() {
			if err := os.Mkdir(filepath.Join(world, "skills"), 0700); err != nil {
				t.Fatal(err)
			}
			kept := filepath.Join(world, "kept-file")
			if err := os.WriteFile(kept, []byte("a file of the user\n"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(kept, filepath.Join(world, "skills", "tmt")); err != nil {
				t.Fatal(err)
			}
			return func() {}
		}},
	}
	for _, scenario := range scenarios {
		for _, json := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s json=%t", scenario.name, json), func(t *testing.T) {
				arm := func(executable string) row {
					world := t.TempDir()
					env := installProviderFixture(t, world)
					release := scenario.prepare(t, world)
					defer release()
					args := []string{"install", "--dir", filepath.Join(world, "skills")}
					if json {
						args = append(args, "--json")
					}
					var stdout, stderr bytes.Buffer
					status := 0
					if executable == "" {
						for name, value := range env {
							t.Setenv(name, value)
						}
						t.Setenv(flavor.EnvHome, filepath.Join(world, "state"))
						t.Setenv("TMT_GO_HOME", filepath.Join(world, "state-go"))
						status = systemApplication().run(t.Context(), args, &stdout, &stderr)
					} else {
						ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
						defer cancel()
						cmd := exec.CommandContext(ctx, executable, args...)
						cmd.Dir, cmd.Env = world, append(tmuxtest.GuardEnv(), "TMT_GO_HOME="+filepath.Join(world, "state-go"))
						for name, value := range env {
							cmd.Env = append(cmd.Env, name+"="+value)
						}
						cmd.Stdout, cmd.Stderr = &stdout, &stderr
						err := clitest.Run(cmd)
						if exit, ok := err.(*exec.ExitError); ok {
							status = exit.ExitCode()
						} else if err != nil {
							t.Fatalf("native %v: %v", args, err)
						}
					}
					mask := strings.NewReplacer(world, "<world>")
					return row{fmt.Sprint(status), mask.Replace(stdout.String()), mask.Replace(stderr.String()), installMatrixTree(t, world)}
				}
				got := arm("")
				if native == "" {
					t.Logf("go: %+v", got)
					return
				}
				// The skills tree is the guidance's source of truth; the rest is native's.
				guidance := nativeguidance.Replacer(t, native)
				want := arm(native)
				want.stdout, want.stderr, want.tree = guidance.Replace(want.stdout), guidance.Replace(want.stderr), guidance.Replace(want.tree)
				if got != want {
					t.Fatalf("differs\n    go: %+v\nnative: %+v", got, want)
				}
			})
		}
	}
}
