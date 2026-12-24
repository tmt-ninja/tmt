//go:build darwin || linux

package install

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

type remoteStatusRunner func(context.Context, ports.ProcessSpec) (ports.Bounded, error)

func (run remoteStatusRunner) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	return run(ctx, spec)
}

func TestObserveRemoteUpgradeStatusUsesOnlyVerifiedPrivateRelease(t *testing.T) {
	if flavor.Trial {
		t.Skip("creating the private fixture requires ordinary extension installation")
	}
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{
		"HOME": filepath.Join(world, "home"), "XDG_CONFIG_HOME": filepath.Join(world, "xdg"), "PATH": world,
		"TMT_HOME": filepath.Join(world, "native-state"), "TMT_GO_HOME": filepath.Join(world, "go-state"),
		"TMUX_TMPDIR": filepath.Join(world, "tmux"), "GH_TOKEN": "private-placeholder", "GITHUB_TOKEN": "private-placeholder",
		"TMT_EXECUTABLE": "/untrusted-inherited-core",
	} {
		t.Setenv(name, value)
	}
	root := home.Root{Dir: filepath.Join(world, "companion-state")}
	prefix := filepath.Join(world, "prefix")
	script := `#!/bin/sh
[ "$#" = 2 ] && [ "$1" = status ] && [ "$2" = --json ] || exit 92
[ -z "$GH_TOKEN$GITHUB_TOKEN" ] && [ -n "$TMT_EXECUTABLE" ] || exit 93
printf '%s\n' '{"running":true,"origin":"http://127.0.0.1","path":"/fixture","additive":true}'
`
	archive, manifest := writeExtensionArchiveInputs(t, world, "tmt-remote", script)
	if _, err := InstallLocalExtension(t.Context(), "remote", prefix, archive, manifest, release.NativeAlpha, "1.2.3", nil); err != nil {
		t.Fatal(err)
	}
	current := filepath.Join(prefix, "lib", "tmt-remote", "current")
	target, err := os.Readlink(current)
	if err != nil {
		t.Fatal(err)
	}
	active := filepath.Join(filepath.Dir(current), target, "tmt-remote")
	callback, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	check := func(spec ports.ProcessSpec) {
		t.Helper()
		relative, err := filepath.Rel(prefix, spec.Path)
		if err != nil || !filepath.IsLocal(relative) || spec.Path != active || !filepath.IsAbs(spec.Path) {
			t.Fatalf("Remote status escaped exact fixture release: %q (%v)", spec.Path, err)
		}
		if !slices.Equal(spec.Args, []string{"status", "--json"}) || len(spec.Stdin) != 0 ||
			spec.Timeout != 2*time.Second || spec.MaxOut != 64<<10 {
			t.Fatalf("unexpected status invocation: %q, timeout %s, cap %d", spec.Args, spec.Timeout, spec.MaxOut)
		}
		if slices.ContainsFunc(spec.Env, func(entry string) bool {
			key, _, _ := strings.Cut(entry, "=")
			return key == "GH_TOKEN" || key == "GITHUB_TOKEN"
		}) || !slices.Contains(spec.Env, "TMT_EXECUTABLE="+callback) ||
			!slices.Contains(spec.Env, remoteChildHome(t, root)) {
			t.Fatal("status did not use the filtered Core callback environment")
		}
	}
	calls := 0
	guarded := remoteStatusRunner(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		calls++
		check(spec)
		spec.Dir = world
		return clitest.RunSpec(ctx, spec)
	})
	if got := ObserveRemoteUpgradeStatus(t.Context(), prefix, root, guarded); got != RemoteUpgradeRunning || calls != 1 {
		t.Fatalf("verified private status = %v, calls = %d", got, calls)
	}
	for _, tc := range []struct {
		name   string
		result ports.Bounded
		err    error
	}{
		{name: "unconfirmed cleanup", result: ports.Bounded{ExitCode: 1, Stdout: []byte(`{"error":{"code":"REMOTE_SERVE_OUTDATED"}}`)},
			err: process.ErrChildCleanupUnconfirmed},
		{name: "truncated", result: ports.Bounded{Truncated: true, Stdout: []byte(`{"running":false,"lastPort":null}`)}},
		{name: "deadline", err: context.DeadlineExceeded},
	} {
		injected := remoteStatusRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
			check(spec)
			return tc.result, tc.err
		})
		if got := ObserveRemoteUpgradeStatus(t.Context(), prefix, root, injected); got != RemoteUpgradeUnknown {
			t.Fatalf("%s status = %v, want unknown", tc.name, got)
		}
	}

	if err := os.WriteFile(active, []byte("#!/bin/sh\nexit 12\n"), 0755); err != nil {
		t.Fatal(err)
	}
	refused := remoteStatusRunner(func(_ context.Context, _ ports.ProcessSpec) (ports.Bounded, error) {
		t.Fatal("a damaged release must not start any process")
		return ports.Bounded{}, errors.New("unexpected status execution")
	})
	if got := ObserveRemoteUpgradeStatus(t.Context(), prefix, root, refused); got != RemoteUpgradeUnknown {
		t.Fatalf("damaged predecessor status = %v", got)
	}
}

func TestDecodeRemoteUpgradeStatusChecksNativeRequiredFields(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		exit       int
		want       RemoteUpgradeStatus
	}{
		{name: "running", body: `{"running":true,"origin":"https://example.invalid","path":"/remote/","extra":[]}`, want: RemoteUpgradeRunning},
		{name: "no path", body: `{"running":true,"origin":"https://example.invalid"}`},
		{name: "null origin", body: `{"running":true,"origin":null,"path":"/remote/"}`},
		{name: "no port", body: `{"running":false}`},
		{name: "nullable port", body: `{"running":false,"lastPort":null}`, want: RemoteUpgradeStopped},
		{name: "minimum port", body: `{"running":false,"lastPort":1}`, want: RemoteUpgradeStopped},
		{name: "maximum port", body: `{"running":false,"lastPort":65535}`, want: RemoteUpgradeStopped},
		{name: "zero port", body: `{"running":false,"lastPort":0}`},
		{name: "large port", body: `{"running":false,"lastPort":65536}`},
		{name: "string port", body: `{"running":false,"lastPort":"321"}`},
		{name: "fractional port", body: `{"running":false,"lastPort":321.5}`},
		{name: "nonboolean running", body: `{"running":"false","lastPort":null}`},
		{name: "legacy", exit: 1, body: `{"error":{"code":"REMOTE_SERVE_OUTDATED","message":"legacy"}}`, want: RemoteUpgradeLegacy},
		{name: "legacy code with successful exit", body: `{"error":{"code":"REMOTE_SERVE_OUTDATED"}}`},
		{name: "legacy code with different exit", exit: 2, body: `{"error":{"code":"REMOTE_SERVE_OUTDATED"}}`},
		{name: "signal", exit: -1, body: `{"error":{"code":"REMOTE_SERVE_OUTDATED"}}`},
		{name: "other error", exit: 1, body: `{"error":{"code":"REMOTE_UNAVAILABLE"}}`},
		{name: "trailing another document", body: `{"running":false,"lastPort":null}{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := decodeRemoteUpgradeStatus(tc.exit, []byte(tc.body)); got != tc.want {
				t.Fatalf("status = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCompleteRemoteUpgradeRunsOnlyExactPrivateReplacement(t *testing.T) {
	if flavor.Trial {
		t.Skip("creating the private fixture requires ordinary extension installation")
	}
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{
		"HOME": filepath.Join(world, "home"), "XDG_CONFIG_HOME": filepath.Join(world, "xdg"), "PATH": world,
		"TMT_HOME": filepath.Join(world, "native-state"), "TMT_GO_HOME": filepath.Join(world, "go-state"),
		"TMUX_TMPDIR": filepath.Join(world, "tmux"), "GH_TOKEN": "private-placeholder", "GITHUB_TOKEN": "private-placeholder",
	} {
		t.Setenv(name, value)
	}
	root := home.Root{Dir: filepath.Join(world, "companion-state")}
	prefix := filepath.Join(world, "prefix")
	const script = `#!/bin/sh
[ "$#" = 3 ] && [ "$1" = restart ] && [ "$2" = --json ] && [ "$3" = --no-open ] || exit 92
[ -z "$GH_TOKEN$GITHUB_TOKEN" ] && [ -n "$TMT_EXECUTABLE" ] || exit 93
printf '%s\n' '{"outcome":"restarted","reason":null}'
`
	installFixture := func(version, executable string) LocalExtensionInstallation {
		t.Helper()
		archive, manifest := writeVersionedExtensionInputs(t, t.TempDir(), "tmt-remote", version, executable)
		installed, err := InstallLocalExtension(t.Context(), "remote", prefix, archive, manifest, release.NativeAlpha, "1.2.3", nil)
		if err != nil || !installed.Changed {
			t.Fatalf("fixture installation = %+v (%v)", installed, err)
		}
		return installed
	}
	old := installFixture("1.2.3-alpha.1", "#!/bin/sh\nexit 91\n")
	installed := installFixture("1.2.3-alpha.2", script)
	callback, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	check := func(spec ports.ProcessSpec, args []string, budget time.Duration) {
		t.Helper()
		relative, err := filepath.Rel(prefix, spec.Path)
		if err != nil || !filepath.IsLocal(relative) || spec.Path != installed.activeExecutable || spec.Path == old.activeExecutable {
			t.Fatalf("restart escaped the exact private successor: %s (%v)", spec.Path, err)
		}
		if !slices.Equal(spec.Args, args) || len(spec.Stdin) != 0 || spec.Timeout != budget || spec.MaxOut != 64<<10 {
			t.Fatalf("command = %q %s %d", spec.Args, spec.Timeout, spec.MaxOut)
		}
		if slices.ContainsFunc(spec.Env, func(entry string) bool {
			key, _, _ := strings.Cut(entry, "=")
			return key == "GH_TOKEN" || key == "GITHUB_TOKEN"
		}) || !slices.Contains(spec.Env, "TMT_EXECUTABLE="+callback) ||
			!slices.Contains(spec.Env, remoteChildHome(t, root)) {
			t.Fatal("restart did not use the filtered Core callback environment")
		}
	}
	restartArgs := []string{"restart", "--json", "--no-open"}
	statusArgs := []string{"status", "--json"}
	guarded := remoteStatusRunner(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		calls++
		check(spec, restartArgs, 155*time.Second)
		spec.Dir = world
		return clitest.RunSpec(ctx, spec)
	})
	if hint := CompleteRemoteUpgrade(t.Context(), prefix, root, guarded, RemoteUpgradeRunning, installed); hint != remoteUpgradeRestartedHint || calls != 1 {
		t.Fatalf("private restart = %q, calls = %d", hint, calls)
	}

	for _, tc := range []struct {
		name, body, want string
		exit             int
		err              error
		probe            bool
	}{
		{name: "an entry kept", body: `{"outcome":"restarted","reason":null,"networkOrigin":"https://desk.example"}`, want: remoteUpgradeRestartedHint + " Its network entry is open again at https://desk.example."},
		{name: "no origin", body: `{"outcome":"restarted","reason":null,"networkOrigin":"https://desk.example/\u001b[2J"}`, want: remoteUpgradeRestartedHint},
		{name: "stopped concurrently", body: `{"outcome":"not-running","reason":null}`},
		{name: "busy", body: `{"outcome":"deferred","reason":"busy","extra":[]}`, want: remoteUpgradeRunningHint},
		{name: "foreground", body: `{"outcome":"deferred","reason":"foreground"}`, want: remoteUpgradeRunningHint},
		{name: "legacy", body: `{"outcome":"deferred","reason":"legacy"}`, want: remoteUpgradeLegacyHint},
		{name: "unconfirmed", body: `{"outcome":"unconfirmed","reason":"startup"}`, want: remoteUpgradeUnknownHint, probe: true},
		{name: "missing null", body: `{"outcome":"restarted"}`, want: remoteUpgradeUnknownHint, probe: true},
		{name: "nonzero exit", body: `{"outcome":"restarted","reason":null}`, exit: 1, want: remoteUpgradeUnknownHint, probe: true},
		{name: "unconfirmed cleanup", err: process.ErrChildCleanupUnconfirmed, want: remoteUpgradeUnknownHint, probe: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			runner := remoteStatusRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				calls++
				if calls == 1 {
					check(spec, restartArgs, 155*time.Second)
					return ports.Bounded{ExitCode: tc.exit, Stdout: []byte(tc.body)}, tc.err
				}
				if calls != 2 || !tc.probe {
					t.Fatal("unexpected restart retry or probe")
				}
				check(spec, statusArgs, 2*time.Second)
				return ports.Bounded{Stdout: []byte(`{"running":false,"lastPort":null}`)}, nil
			})
			wantCalls := 1
			if tc.probe {
				wantCalls++
			}
			if hint := CompleteRemoteUpgrade(t.Context(), prefix, root, runner, RemoteUpgradeRunning, installed); hint != tc.want || calls != wantCalls {
				t.Fatalf("hint = %q, calls = %d, want %q / %d", hint, calls, tc.want, wantCalls)
			}
		})
	}

	refuse := remoteStatusRunner(func(_ context.Context, _ ports.ProcessSpec) (ports.Bounded, error) {
		t.Fatal("ineligible upgrade started a process")
		return ports.Bounded{}, errors.New("unexpected execution")
	})
	metadataOnly := installed
	metadataOnly.previousVersion = installed.Version
	unchanged := installed
	unchanged.Changed = false
	for _, candidate := range []LocalExtensionInstallation{old, metadataOnly, unchanged} {
		if hint := CompleteRemoteUpgrade(t.Context(), prefix, root, refuse, RemoteUpgradeRunning, candidate); hint != "" {
			t.Fatalf("non-replacement returned %q", hint)
		}
	}
	for status, want := range map[RemoteUpgradeStatus]string{
		RemoteUpgradeStopped: "", RemoteUpgradeLegacy: remoteUpgradeLegacyHint, RemoteUpgradeUnknown: remoteUpgradeUnknownHint,
	} {
		if hint := CompleteRemoteUpgrade(t.Context(), prefix, root, refuse, status, installed); hint != want {
			t.Fatalf("predecessor status %v returned %q, want %q", status, hint, want)
		}
	}
	receipt := filepath.Join(filepath.Dir(installed.activeExecutable), nativeReceiptName)
	body, err := os.ReadFile(receipt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(receipt, append(body, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	if hint := CompleteRemoteUpgrade(t.Context(), prefix, root, refuse, RemoteUpgradeRunning, installed); hint != remoteUpgradeUnknownHint {
		t.Fatalf("changed receipt reported %q", hint)
	}
	installFixture("1.2.3-alpha.3", "#!/bin/sh\nexit 91\n")
	if hint := CompleteRemoteUpgrade(t.Context(), prefix, root, refuse, RemoteUpgradeRunning, installed); hint != remoteUpgradeUnknownHint {
		t.Fatalf("superseded activation reported %q", hint)
	}
}

// remoteChildHome is the TMT_HOME the Remote child must carry (home.ChildEnv
// through extcmd.Environment): this root in the isolated build; in the
// native-compatible build the caller's own, as native post_upgrade.rs invoke
// (:193-220) hands on the caller's environment. Both tests set the caller's
// TMT_HOME to a directory of their private world that is not the root.
func remoteChildHome(t *testing.T, root home.Root) string {
	t.Helper()
	if flavor.NativeCompatible {
		caller := os.Getenv("TMT_HOME")
		// An empty value would make the expectation the bare "TMT_HOME=",
		// which a child carrying no root at all also satisfies.
		if caller == "" {
			t.Fatal("the test must set the caller's TMT_HOME before asking for the child's")
		}
		return "TMT_HOME=" + caller
	}
	return "TMT_HOME=" + root.Dir
}
