//go:build darwin || linux

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// GO1-46: native run_command/admission.rs::admit_foreground and
// session_learning.rs on an explicit managed tmux Pi launch. Go and native
// each refuse a forged launcher, learn the exact late startup, report Idle
// only for a launch without an initial prompt, and end on exit.
func TestManagedPiLaunchReadinessMatchesNative(t *testing.T) {
	world := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	goBinary := filepath.Join(world, flavor.Binary)
	buildPrivateFixture(t, ctx, goBinary, "../../cmd/tmt-go")
	fakePi := filepath.Join(world, "bin", "pi")
	if err := os.Mkdir(filepath.Dir(fakePi), 0700); err != nil {
		t.Fatal(err)
	}
	buildPrivateFixture(t, ctx, fakePi, "../../test/fixtures/fakepi")
	type runtimeCase struct{ name, executable, rootKey, scope string }
	runtimes := []runtimeCase{{"go", goBinary, flavor.EnvHome, hookLaunchEnv}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native, "TMT_HOME", "TMT_LAUNCH_OBSERVATION"})
	}
	states := map[string]map[bool]string{}
	for _, rt := range runtimes {
		states[rt.name] = map[bool]string{}
		for _, prompted := range []bool{false, true} {
			states[rt.name][prompted] = managedPiLaunch(t, ctx, world, rt.name, rt.executable, rt.rootKey, rt.scope, fakePi, prompted)
		}
	}
	t.Logf("activity after startup (prompted=false/true): %v", states)
	if states["go"][false] != "idle" || states["go"][true] == "idle" {
		t.Fatalf("Go managed Pi activity %v", states["go"])
	}
	if native, ok := states["native"]; ok && (native[false] != states["go"][false] || native[true] != states["go"][true]) {
		t.Fatalf("activity Go %v, native %v", states["go"], native)
	}
}

// managedPiLaunch runs one launch and returns the member's activity state
// after the exact startup callback.
func managedPiLaunch(t *testing.T, ctx context.Context, world, name, executable, rootKey, scope, fakePi string, prompted bool) string {
	t.Helper()
	label := name + "-plain"
	if prompted {
		label = name + "-prompted"
	}
	private := filepath.Join(world, label)
	fixture := filepath.Join(private, "fixture")
	if err := os.MkdirAll(fixture, 0700); err != nil {
		t.Fatal(err)
	}
	root := storagetest.Seed(t, filepath.Join(private, "state"))
	server := tmuxtest.Start(t)
	env := append(tmuxtest.GuardEnv(), "HOME="+filepath.Join(private, "home"),
		"XDG_CONFIG_HOME="+filepath.Join(private, "config"), rootKey+"="+root.Dir,
		"PATH="+filepath.Dir(fakePi)+":"+clitest.ToolPath)
	// The pane receives only the checked Core keys; the fake Pi's private
	// fixture coordinates are exported by the pane script itself.
	fixtureEnv := []string{"PI_CODING_AGENT_DIR=" + filepath.Join(private, "pi-home"),
		"TMT_PI_FIXTURE_DIR=" + fixture, "TMT_PI_FIXTURE_SCOPE=" + scope, "TMT_EXECUTABLE=" + executable}
	status := filepath.Join(private, "status")
	diagnostics := filepath.Join(private, "diagnostics")
	args := " run --host tmux --no-channel --save -- Member " + core.CommandWord(fakePi)
	if prompted {
		args += " -- " + core.CommandWord("initial prompt")
	}
	var exports string
	for _, assignment := range fixtureEnv {
		exports += "export " + core.CommandWord(assignment) + "; "
	}
	script := exports + core.CommandWord(executable) + args + " 2>" + core.CommandWord(diagnostics) +
		`; printf '%s\n' "$?" > ` + core.CommandWord(status) + "; IFS= read -r ignored"
	options := append([]string{"new-window", "-d", "-t", "=t:", "-P", "-F", "#{pane_id}"}, clitest.PaneEnvironment(t, env)...)
	pane := strings.TrimSpace(server.Run(append(options, "/bin/sh -c "+core.CommandWord(script))...))
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("%s pane:\n%s", label, server.Run("capture-pane", "-p", "-t", pane))
		}
	})
	path := func(name string) string { return filepath.Join(fixture, name) }
	wait := func(name string) {
		t.Helper()
		waitForManagedPi(t, ctx, func() bool {
			if data, err := os.ReadFile(status); err == nil && len(data) != 0 && name != "exit" {
				output, _ := os.ReadFile(diagnostics)
				t.Fatalf("%s launch exited early: %q %s", label, data, output)
			}
			_, err := os.Stat(path(name))
			return err == nil
		})
	}
	list := func() map[string]any {
		t.Helper()
		cmd := exec.CommandContext(ctx, executable, "list", "--json")
		cmd.Env = env
		out, err := clitest.Output(cmd)
		var doc struct {
			Identities []map[string]any `json:"identities"`
		}
		if err != nil || json.Unmarshal(out, &doc) != nil {
			t.Fatalf("%s list = %q, %v", label, out, err)
		}
		for _, binding := range doc.Identities {
			if binding["name"] == "Member" {
				return binding
			}
		}
		t.Fatalf("%s list has no Member: %s", label, out)
		return nil
	}
	session := func(binding map[string]any) map[string]any {
		value, _ := binding["session"].(map[string]any)
		return value
	}
	// The provider session is durable binding state; each runtime wrote the
	// same current schema in its own private root.
	provider := func() string {
		t.Helper()
		store, err := storage.Open(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		var id string
		if err := store.Read(ctx, func(tx ports.StoreTx) error {
			entry, err := readBindingEntry(tx, "Member", core.HostTargets{})
			if err == nil && entry.binding != nil && entry.binding.Session.ProviderSessionID != nil {
				id = *entry.binding.Session.ProviderSessionID
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	wait("ready")
	for _, step := range []string{"forged", "startup"} {
		if err := os.WriteFile(path(step), nil, 0600); err != nil {
			t.Fatal(err)
		}
		wait(step + ".done")
		if step == "forged" {
			if id := provider(); id != "" {
				t.Fatalf("%s forged launcher recorded session %s", label, id)
			}
		}
	}
	var state string
	waitForManagedPi(t, ctx, func() bool {
		return provider() == "11111111-1111-4111-8111-111111111111"
	})
	// Native admits startup readiness with the session in one transaction.
	activity, _ := session(list())["activity"].(map[string]any)
	state, _ = activity["state"].(string)
	if err := os.WriteFile(path("stop"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	waitForManagedPi(t, ctx, func() bool {
		data, err := os.ReadFile(status)
		return err == nil && strings.TrimSpace(string(data)) == "0"
	})
	return state
}

func waitForManagedPi(t *testing.T, ctx context.Context, ready func() bool) {
	t.Helper()
	for !ready() {
		select {
		case <-ctx.Done():
			t.Fatalf("managed Pi fixture: %v", ctx.Err())
		case <-time.After(25 * time.Millisecond):
		}
	}
}

// GO1-47: native PiObservation::propose and BindingSessionState::admit. After
// a managed Pi launch ends, an independent Pi started by hand in the same pane
// replaces the gone incumbent: the binding runs the new process and session,
// and the launch owner is cleared. Go and native agree.
func TestManagedPiReplacedByIndependentPiMatchesNative(t *testing.T) {
	world := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	goBinary := filepath.Join(world, flavor.Binary)
	buildPrivateFixture(t, ctx, goBinary, "../../cmd/tmt-go")
	fakePi := filepath.Join(world, "bin", "pi")
	if err := os.Mkdir(filepath.Dir(fakePi), 0700); err != nil {
		t.Fatal(err)
	}
	buildPrivateFixture(t, ctx, fakePi, "../../test/fixtures/fakepi")
	type runtimeCase struct{ name, executable, rootKey, scope string }
	runtimes := []runtimeCase{{"go", goBinary, flavor.EnvHome, hookLaunchEnv}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native, "TMT_HOME", "TMT_LAUNCH_OBSERVATION"})
	}
	results := map[string]string{}
	for _, rt := range runtimes {
		results[rt.name] = independentPiReplacement(t, ctx, world, rt.name, rt.executable, rt.rootKey, rt.scope, fakePi)
	}
	t.Logf("replacement: %v", results)
	if results["go"] != "running independent-session owner=none runtime=independent" {
		t.Fatalf("Go replacement %q", results["go"])
	}
	if native, ok := results["native"]; ok && native != results["go"] {
		t.Fatalf("replacement Go %q, native %q", results["go"], native)
	}
}

func independentPiReplacement(t *testing.T, ctx context.Context, world, name, executable, rootKey, scope, fakePi string) string {
	t.Helper()
	const independentSession = "22222222-2222-4222-8222-222222222222"
	private := filepath.Join(world, name+"-replace")
	fixture := filepath.Join(private, "fixture")
	if err := os.MkdirAll(fixture, 0700); err != nil {
		t.Fatal(err)
	}
	root := storagetest.Seed(t, filepath.Join(private, "state"))
	server := tmuxtest.Start(t)
	env := append(tmuxtest.GuardEnv(), "HOME="+filepath.Join(private, "home"),
		"XDG_CONFIG_HOME="+filepath.Join(private, "config"), rootKey+"="+root.Dir,
		"PATH="+filepath.Dir(fakePi)+":"+clitest.ToolPath)
	var exports string
	for _, assignment := range []string{"PI_CODING_AGENT_DIR=" + filepath.Join(private, "pi-home"),
		"TMT_PI_FIXTURE_DIR=" + fixture, "TMT_PI_FIXTURE_SCOPE=" + scope, "TMT_EXECUTABLE=" + executable} {
		exports += "export " + core.CommandWord(assignment) + "; "
	}
	status := filepath.Join(private, "status")
	diagnostics := filepath.Join(private, "diagnostics")
	script := exports + core.CommandWord(executable) + " run --host tmux --no-channel --save -- Member " + core.CommandWord(fakePi) +
		" 2>" + core.CommandWord(diagnostics) + `; printf '%s\n' "$?" > ` + core.CommandWord(status) +
		"; TMT_PI_FIXTURE_INDEPENDENT=" + independentSession + " " + core.CommandWord(fakePi) + "; IFS= read -r ignored"
	options := append([]string{"new-window", "-d", "-t", "=t:", "-P", "-F", "#{pane_id}"}, clitest.PaneEnvironment(t, env)...)
	pane := strings.TrimSpace(server.Run(append(options, "/bin/sh -c "+core.CommandWord(script))...))
	path := func(file string) string { return filepath.Join(fixture, file) }
	wait := func(file string) {
		t.Helper()
		waitForManagedPi(t, ctx, func() bool {
			_, err := os.Stat(path(file))
			return err == nil
		})
	}
	trigger := func(file string) {
		t.Helper()
		if err := os.WriteFile(path(file), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func() core.BindingSessionState {
		t.Helper()
		store, err := storage.Open(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		var session core.BindingSessionState
		if err := store.Read(ctx, func(tx ports.StoreTx) error {
			entry, err := readBindingEntry(tx, "Member", core.HostTargets{})
			if err == nil && entry.binding != nil {
				session = entry.binding.Session
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return session
	}
	t.Cleanup(func() {
		if t.Failed() {
			output, _ := os.ReadFile(diagnostics)
			entries, _ := os.ReadDir(fixture)
			var files []string
			for _, entry := range entries {
				files = append(files, entry.Name())
			}
			t.Logf("%s pane:\n%s\ndiagnostics:\n%s\nfixture: %v", name, server.Run("capture-pane", "-p", "-t", pane), output, files)
		}
	})
	wait("ready")
	// The managed fake first sends a forged-launcher callback, which is refused.
	trigger("forged")
	wait("forged.done")
	trigger("startup")
	wait("startup.done")
	waitForManagedPi(t, ctx, func() bool {
		session := read()
		return session.ProviderSessionID != nil && session.LaunchOwner != nil
	})
	trigger("stop")
	waitForManagedPi(t, ctx, func() bool {
		data, err := os.ReadFile(status)
		return err == nil && strings.TrimSpace(string(data)) == "0"
	})
	wait("independent-ready")
	pidText, err := os.ReadFile(path("independent-ready"))
	if err != nil {
		t.Fatal(err)
	}
	trigger("independent-start")
	wait("independent-start.done")
	session := read()
	trigger("independent-stop")
	runtime := "other"
	if session.Runtime != nil && fmt.Sprint(session.Runtime.PID) == strings.TrimSpace(string(pidText)) {
		runtime = "independent"
	}
	provider := "none"
	if session.ProviderSessionID != nil {
		provider = *session.ProviderSessionID
		if provider == independentSession {
			provider = "independent-session"
		}
	}
	owner := "none"
	if session.LaunchOwner != nil {
		owner = "kept"
	}
	return fmt.Sprintf("%s %s owner=%s runtime=%s", session.RuntimeState, provider, owner, runtime)
}
