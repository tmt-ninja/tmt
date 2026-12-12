package codex

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestManagedCodexLeavesSandboxAndUserRootsAlone(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config.toml")
	const settings = "sandbox_mode='workspace-write'\n[profiles.reader]\nsandbox_mode='read-only'\n"
	writePermissionFixture(t, config, settings)
	for _, executable := range []string{"codex", "wrapper"} {
		for _, args := range [][]string{
			nil, {"-p", "reader"}, {"--profile=missing"}, {"-c", "sandbox_mode='workspace-write'"},
			{"--sandbox", "workspace-write"}, {"--approve-for-me"}, {"-sread-only"},
			{"--sandbox=danger-full-access"}, {"--sandbox=future"}, {"--add-dir", "/user-root"},
			{"--", "--remote"}, {"-m", "--remote"}, {"prompt", "--sandbox", "workspace-write"},
		} {
			command := ports.ProcessSpec{Path: filepath.Join(dir, executable), Env: []string{"CODEX_HOME=" + dir}, Args: slices.Clone(args)}
			got := PrepareManagedLaunch(command, false)
			if !slices.Equal(got.Args, append([]string{"--no-daemon"}, args...)) || !slices.Equal(command.Args, args) {
				t.Errorf("%s %q produced %q", executable, args, got.Args)
			}
		}
	}
	if data, err := os.ReadFile(config); err != nil || string(data) != settings {
		t.Fatalf("settings changed: %q, %v", data, err)
	}
}

func TestManagedCodexPreservesEmbeddedResumeAndRemoteModes(t *testing.T) {
	for _, args := range [][]string{{"resume", "thread", "--no-daemon"}, {"--remote", "endpoint"}, {"app-server"}, {"--no-daemon"}} {
		cmd := ports.ProcessSpec{Path: "codex", Args: slices.Clone(args)}
		if got := PrepareManagedLaunch(cmd, args[0] == "resume"); !slices.Equal(got.Args, args) {
			t.Errorf("prepare %q = %q", args, got.Args)
		}
	}
}

func writePermissionFixture(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestCodexHomeFallsBackToInvocationHome(t *testing.T) {
	invocationHome := t.TempDir()
	cwd := t.TempDir()
	t.Setenv("HOME", invocationHome)
	for _, row := range []struct {
		name string
		env  []string
		want string
	}{
		{"unset HOME", nil, filepath.Join(invocationHome, ".codex")},
		{"empty HOME", []string{"HOME="}, filepath.Join(invocationHome, ".codex")},
		{"child HOME", []string{"HOME=" + cwd}, filepath.Join(cwd, ".codex")},
		{"explicit Codex home", []string{"HOME=", "CODEX_HOME=selected"}, filepath.Join(cwd, "selected")},
	} {
		t.Run(row.name, func(t *testing.T) {
			lookup := func(key string) (string, bool) { return invoke.EnvValue(row.env, key) }
			paths, err := providerPathsFromEnv(cwd, lookup)
			if err != nil || paths.home != row.want {
				t.Errorf("settings home = %q, %v, want %q", paths.home, err, row.want)
			}
			if got := codexLaunchHome(ports.ProcessSpec{Dir: cwd, Env: row.env}); got != row.want {
				t.Errorf("launch home = %q, want %q", got, row.want)
			}
		})
	}
	t.Run("guarded account fallback", func(t *testing.T) {
		t.Setenv("HOME", "")
		t.Setenv("CODEX_HOME", "")
		t.Setenv(invoke.TmuxGuardEnv, "1")
		if _, err := currentProviderPaths(); err == nil {
			t.Fatal("guarded settings discovered an account home")
		}
	})
}
