package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestGuidanceRefreshWorkerMatchesNativeOnPrivateHomes(t *testing.T) {
	if !flavor.NativeCompatible {
		t.Skip("native compatibility flavor only")
	}
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native == "" {
		t.Skip("set TMT_GO_PARITY_NATIVE to the main-derived Rust binary")
	}
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runFixture := func(side, executable string) []string {
		t.Helper()
		dir := filepath.Join(world, side)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		env := installProviderFixture(t, dir)
		if executable == "" {
			for key, value := range env {
				t.Setenv(key, value)
			}
		}
		run := func(args ...string) []byte {
			t.Helper()
			return runSetupFixtureCommand(t, dir, env, executable, 0, args...)
		}
		worker := func() string {
			return strings.ReplaceAll(string(run("__native-refresh-skills", "--json")), dir, "<fixture>")
		}
		empty := worker()
		if _, err := os.Lstat(env[home.EnvHome]); !os.IsNotExist(err) {
			t.Fatalf("empty refresh provisioned state: %v", err)
		}
		parent := filepath.Join(env["CLAUDE_CONFIG_DIR"], "skills")
		run("install", "--dir", parent, "--json")
		target := filepath.Join(parent, "tmt")
		current, err := os.Readlink(target)
		if err != nil {
			t.Fatal(err)
		}
		priorBody := []byte("older bundled guide")
		prior := filepath.Join(env[home.EnvHome], "skill-assets", fmt.Sprintf("%x", sha256.Sum256(priorBody)), "tmt")
		if err := os.MkdirAll(prior, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(prior, "SKILL.md"), priorBody, 0600); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{target, filepath.Join(parent, "tmt-inbox")} {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(prior, target); err != nil {
			t.Fatal(err)
		}
		refreshed := worker()
		if got, err := os.Readlink(target); err != nil || got != current {
			t.Fatalf("active bundled source = %q, %v", got, err)
		}
		if _, err := os.Lstat(filepath.Join(parent, "tmt-inbox")); !os.IsNotExist(err) {
			t.Fatalf("refresh installed a missing target: %v", err)
		}
		return []string{empty, refreshed, worker()}
	}
	want := runFixture("rust", native)
	got := runFixture("go", "")
	if !slices.Equal(got, want) {
		t.Fatalf("refresh documents differ\nGo: %q\nRust: %q", got, want)
	}
}

func TestUpgradeSkillsValidatesTheBoundedActivatedWorker(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	active := filepath.Join(root.Dir, "active")
	for _, tc := range []struct {
		name, body, status string
		code               int
		stderr             string
	}{
		{"current", `{"refreshed":[{"target":"/fixture","changed":true}],"skipped":[],"conflicts":[]}`, "current", 0, ""},
		{"conflict", `{"refreshed":[],"skipped":[],"conflicts":["/fixture"],"error":{"code":"SKILL_REFRESH_FAILED","message":"kept"}}`, "warning", 1, ""},
		{"invalid boolean", `{"refreshed":[{"target":"/fixture","changed":null}],"skipped":[],"conflicts":[]}`, "warning", 0, ""},
		{"stderr", `{"refreshed":[],"skipped":[],"conflicts":[]}`, "warning", 0, "extra"},
		{"unproved conflict", `{"refreshed":[],"skipped":[],"conflicts":["/fixture"]}`, "warning", 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			worker := upgradeCompactionWorker(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				if spec.Path != active || !slices.Equal(spec.Args, []string{"__native-refresh-skills", "--managed", "--json"}) ||
					spec.Timeout != 30*time.Second || spec.MaxOut != 4<<20 || !slices.Contains(spec.Env, home.EnvHome+"="+root.Dir) {
					t.Fatalf("refresh spec = %+v", spec)
				}
				return ports.Bounded{Stdout: []byte(tc.body), Stderr: []byte(tc.stderr), ExitCode: tc.code}, nil
			})
			report := runUpgradeSkills(t.Context(), worker, root, active)
			if report.Status != tc.status {
				t.Fatalf("refresh report = %+v", report)
			}
			if tc.name == "conflict" && (!slices.Equal(report.Conflicts, []string{"/fixture"}) ||
				!strings.Contains(report.Warning["message"], "kept")) {
				t.Fatalf("refused report lost worker evidence: %+v", report)
			}
		})
	}
}

func TestGuidanceRefreshWorkerRefusesLinkedProviderPaths(t *testing.T) {
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env := installProviderFixture(t, world)
	if !flavor.NativeCompatible {
		env[home.EnvHome] = filepath.Join(world, "go-state")
	}
	for key, value := range env {
		t.Setenv(key, value)
	}
	parent := filepath.Join(env["CLAUDE_CONFIG_DIR"], "skills")
	runSetupFixtureCommand(t, world, env, "", 0, "install", "--dir", parent, "--json")
	moved := filepath.Join(world, "moved")
	if err := os.Rename(parent, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, parent); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(moved, "tmt")
	before, err := os.Readlink(target)
	if err != nil {
		t.Fatal(err)
	}
	result := runSetupFixtureCommand(t, world, env, "", 1, "__native-refresh-skills", "--json")
	if !bytes.Contains(result, []byte(`"code":"SKILL_REFRESH_FAILED"`)) ||
		!bytes.Contains(result, []byte(filepath.Join(parent, "tmt"))) {
		t.Fatalf("linked path refusal = %s", result)
	}
	if after, err := os.Readlink(target); err != nil || after != before {
		t.Fatalf("refusal changed the linked provider: %q %v", after, err)
	}
}
