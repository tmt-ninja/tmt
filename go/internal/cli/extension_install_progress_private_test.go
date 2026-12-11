package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// TestLocalExtensionInstallPlainOutputMatchesNative pins what a person sees
// when the install is not on a terminal: native native_progress.rs
// (observed_install_and_upgrade_share_bounded_plain_frames) draws plain,
// escape-free progress and the human result. A verified local archive makes
// every counter deterministic, so stdout and stderr are compared whole, each
// arm in its own world with its paths reduced to placeholders.
func TestLocalExtensionInstallPlainOutputMatchesNative(t *testing.T) {
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported archive target")
	}
	const version = "1.2.3-alpha.4"
	name := "tmt-ops-" + target + ".tar.gz"
	manifest, archive := privateExtensionArchive(t, "ops", name, target, version, "")
	arm := func(t *testing.T, native string) string {
		t.Helper()
		world, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		env := installProviderFixture(t, world)
		env["TMT_HOME"] = filepath.Join(env["HOME"], "state")
		env["TMT_GO_HOME"] = filepath.Join(world, "go-state")
		env["TMUX_TMPDIR"] = filepath.Join(world, "tmux")
		if native == "" {
			env["TMT_HOME"] = filepath.Join(world, "native-state")
			env[flavor.EnvHome] = filepath.Join(env["HOME"], "state")
		}
		manifestPath, archivePath := filepath.Join(world, "manifest.json"), filepath.Join(world, name)
		for path, data := range map[string][]byte{manifestPath: manifest, archivePath: archive} {
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		prefix := filepath.Join(world, "fresh-prefix")
		args := []string{"extension", "install", "ops", "--prefix", prefix, "--archive", archivePath,
			"--manifest", manifestPath, "--yes"}
		var status int
		var stdout, stderr []byte
		if native == "" {
			for key, value := range env {
				t.Setenv(key, value)
			}
			// The in-process arm must not carry the host tmux server
			// (the repository's host tmux safety rule): restore on cleanup, then unset.
			for _, key := range []string{"TMUX", "TMUX_PANE"} {
				t.Setenv(key, "")
				if err := os.Unsetenv(key); err != nil {
					t.Fatal(err)
				}
			}
			var out, errs bytes.Buffer
			status = (application{}).run(t.Context(), args, &out, &errs)
			stdout, stderr = out.Bytes(), errs.Bytes()
		} else {
			var processEnv []string
			for key, value := range env {
				processEnv = append(processEnv, key+"="+value)
			}
			result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
				Path: native, Dir: world, Timeout: 8 * time.Second, MaxOut: 64 << 10, Env: processEnv, Args: args})
			if err != nil {
				t.Fatal(err)
			}
			status, stdout, stderr = result.ExitCode, result.Stdout, result.Stderr
		}
		if _, err := os.Lstat(filepath.Join(prefix, "bin", "tmt-ops")); err != nil {
			t.Fatalf("no command was installed: %v\nstdout: %s\nstderr: %s", err, stdout, stderr)
		}
		reduce := func(data []byte) string {
			return strings.ReplaceAll(strings.ReplaceAll(string(data), prefix, "<prefix>"), world, "<world>")
		}
		return "status=" + string(rune('0'+status)) + "\nstdout:\n" + reduce(stdout) + "stderr:\n" + reduce(stderr)
	}
	got := arm(t, "")
	t.Logf("Go:\n%s", got)
	if !strings.HasPrefix(got, "status=0\n") || strings.Contains(got, "\x1b") {
		t.Fatalf("Go plain install output:\n%q", got)
	}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && !flavor.Trial && native != "" {
		if want := arm(t, native); want != got {
			t.Fatalf("plain install output differs\nGo:\n%q\nnative:\n%q", got, want)
		}
	}
}
