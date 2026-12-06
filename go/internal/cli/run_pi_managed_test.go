//go:build darwin || linux

package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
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
	pi := startIndependentPi(t, ctx, world, name+"-replace", executable, rootKey, scope, fakePi, nil)
	session := pi.session()
	pi.stop()
	runtime := "other"
	if session.Runtime != nil && session.Runtime.PID == pi.pid {
		runtime = "independent"
	}
	provider := "none"
	if session.ProviderSessionID != nil {
		provider = *session.ProviderSessionID
		if provider == independentPiSession {
			provider = "independent-session"
		}
	}
	owner := "none"
	if session.LaunchOwner != nil {
		owner = "kept"
	}
	return fmt.Sprintf("%s %s owner=%s runtime=%s", session.RuntimeState, provider, owner, runtime)
}

const independentPiSession = "22222222-2222-4222-8222-222222222222"

// independentPi is one runtime's pane after a managed Pi launch exited and a
// Pi started by hand admitted its session through the fake's event files.
type independentPi struct {
	t       *testing.T
	ctx     context.Context
	root    home.Root
	fixture string
	env     []string
	exe     string
	pid     uint64
	server  *tmuxtest.Server
	pane    string
	sent    int
	started string // the independent startup hook output
}

// startIndependentPi runs a managed fake Pi launch to exit, then the
// independent fake in the same pane, and admits its startup. setup runs
// against the private root and environment before the launch.
func startIndependentPi(t *testing.T, ctx context.Context, world, label, executable, rootKey, scope, fakePi string,
	setup func(root home.Root, env []string),
) *independentPi {
	t.Helper()
	pi := launchIndependentPi(t, ctx, world, label, executable, rootKey, scope, fakePi, setup)
	pi.started = pi.send(fmt.Sprintf(`{"event":"session_start","session_id":%q,"reason":"startup"}`, independentPiSession))
	return pi
}

// launchIndependentPi is startIndependentPi before the independent fake's own
// startup callback: the pane runs the live replacement, still unadmitted.
func launchIndependentPi(t *testing.T, ctx context.Context, world, label, executable, rootKey, scope, fakePi string,
	setup func(root home.Root, env []string),
) *independentPi {
	t.Helper()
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
	if setup != nil {
		setup(root, env)
	}
	var exports string
	for _, assignment := range []string{"PI_CODING_AGENT_DIR=" + filepath.Join(private, "pi-home"),
		"TMT_PI_FIXTURE_DIR=" + fixture, "TMT_PI_FIXTURE_SCOPE=" + scope, "TMT_EXECUTABLE=" + executable} {
		exports += "export " + core.CommandWord(assignment) + "; "
	}
	status := filepath.Join(private, "status")
	diagnostics := filepath.Join(private, "diagnostics")
	script := exports + core.CommandWord(executable) + " run --host tmux --no-channel --save -- Member " + core.CommandWord(fakePi) +
		" 2>" + core.CommandWord(diagnostics) + `; printf '%s\n' "$?" > ` + core.CommandWord(status) +
		"; TMT_PI_FIXTURE_INDEPENDENT=1 " + core.CommandWord(fakePi) + "; IFS= read -r ignored"
	options := append([]string{"new-window", "-d", "-t", "=t:", "-P", "-F", "#{pane_id}"}, clitest.PaneEnvironment(t, env)...)
	pane := strings.TrimSpace(server.Run(append(options, "/bin/sh -c "+core.CommandWord(script))...))
	pi := &independentPi{t: t, ctx: ctx, root: root, fixture: fixture, env: env, exe: executable, server: server, pane: pane}
	t.Cleanup(func() {
		if t.Failed() {
			output, _ := os.ReadFile(diagnostics)
			entries, _ := os.ReadDir(fixture)
			var files []string
			for _, entry := range entries {
				files = append(files, entry.Name())
				if strings.HasSuffix(entry.Name(), ".done") {
					data, _ := os.ReadFile(filepath.Join(fixture, entry.Name()))
					t.Logf("%s %s: %q", label, entry.Name(), data)
				}
			}
			t.Logf("%s pane:\n%s\ndiagnostics:\n%s\nfixture: %v", label, strings.TrimSpace(server.Run("capture-pane", "-p", "-t", pane)), output, files)
		}
	})
	pi.wait("ready")
	// The managed fake first sends a forged-launcher callback, which is refused.
	pi.trigger("forged")
	pi.wait("forged.done")
	pi.trigger("startup")
	pi.wait("startup.done")
	waitForManagedPi(t, ctx, func() bool {
		session := pi.session()
		return session.ProviderSessionID != nil && session.LaunchOwner != nil
	})
	pi.trigger("stop")
	waitForManagedPi(t, ctx, func() bool {
		data, err := os.ReadFile(status)
		return err == nil && strings.TrimSpace(string(data)) == "0"
	})
	pi.wait("independent-ready")
	pidText, err := os.ReadFile(pi.path("independent-ready"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Sscan(string(pidText), &pi.pid); err != nil {
		t.Fatal(err)
	}
	return pi
}

func (p *independentPi) path(file string) string { return filepath.Join(p.fixture, file) }

func (p *independentPi) wait(file string) {
	p.t.Helper()
	waitForManagedPi(p.t, p.ctx, func() bool {
		_, err := os.Stat(p.path(file))
		return err == nil
	})
}

func (p *independentPi) trigger(file string) {
	p.t.Helper()
	if err := os.WriteFile(p.path(file), nil, 0600); err != nil {
		p.t.Fatal(err)
	}
}

// send delivers one hook payload through the independent Pi and returns the
// hook's combined output.
func (p *independentPi) send(payload string) string {
	p.t.Helper()
	p.sent++
	name := fmt.Sprintf("event-%d", p.sent)
	publishFixtureFile(p.t, p.path(name), []byte(payload))
	p.wait(name + ".done")
	out, err := os.ReadFile(p.path(name + ".done"))
	if err != nil {
		p.t.Fatal(err)
	}
	// Settled captures publish through the hook queue after the callback
	// returns, on native and Go alike; snapshots read the drained state once
	// every detached flusher has committed and removed its log.
	waitPrivateHookCaptures(p.t, p.ctx, p.root)
	waitForManagedPi(p.t, p.ctx, func() bool {
		logs, err := filepath.Glob(filepath.Join(p.root.Dir, "hook-flush-*.log"))
		if err != nil {
			p.t.Fatal(err)
		}
		return len(logs) == 0
	})
	return string(out)
}

func (p *independentPi) stop() { p.trigger("independent-stop") }

// startedContext is the startup hook output with the private, random identity
// ID replaced, so Go and native SessionStart context compare byte for byte.
func (p *independentPi) startedContext() string {
	return piIdentityID.ReplaceAllString(strings.TrimSpace(p.started), "'<identity>'")
}

var piIdentityID = regexp.MustCompile(`'[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}'`)

func (p *independentPi) session() core.BindingSessionState {
	p.t.Helper()
	store, err := storage.Open(p.ctx, p.root)
	if err != nil {
		p.t.Fatal(err)
	}
	defer store.Close()
	var session core.BindingSessionState
	if err := store.Read(p.ctx, func(tx ports.StoreTx) error {
		entry, err := readBindingEntry(tx, "Member", core.HostTargets{})
		if err == nil && entry.binding != nil {
			session = entry.binding.Session
		}
		return err
	}); err != nil {
		p.t.Fatal(err)
	}
	return session
}

// Bound starts use the pane's existing identity and the pinned Pi process.
func TestBoundRememberedPiStartMatchesNative(t *testing.T) {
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

	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	for _, tc := range []struct {
		name, reason, remembered, transition, refusal string
	}{
		{"startup", "startup", "pi", "started", ""},
		{"resume", "resume", "pi", "resumed", ""},
		{"initial_new", "new", "pi", "", "admission_refused"},
		{"foreign_driver", "startup", "claude", "", "driver_mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := boundRememberedPiStart(t, ctx, goBinary, flavor.EnvHome, fakePi, tc.reason, tc.remembered, tc.transition, tc.refusal)
			if flavor.NativeCompatible && native != "" {
				want := boundRememberedPiStart(t, ctx, native, "TMT_HOME", fakePi, tc.reason, tc.remembered, tc.transition, tc.refusal)
				if got != want {
					t.Errorf("bound Pi start differs\nGo:     %+v\nNative: %+v", got, want)
				}
			}
		})
	}
}

type rememberedPiResult struct {
	stdout, stderr, preferences, refusal string
}

func boundRememberedPiStart(t *testing.T, ctx context.Context, executable, rootKey, fakePi, reason, remembered, transition, refusal string) rememberedPiResult {
	t.Helper()
	private := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(private, "state"))
	server := tmuxtest.Start(t)
	env := clitest.RequireEnvironment(t, append(tmuxtest.GuardEnv(), "HOME="+filepath.Join(private, "home"),
		"XDG_CONFIG_HOME="+filepath.Join(private, "config"), rootKey+"="+root.Dir,
		"PATH="+filepath.Dir(fakePi)+":"+clitest.ToolPath))
	if err := invoke.CheckTmuxTestObservedSocket(server.Socket, env); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(private, filepath.Base(executable))
	stderrPath, exitPath := filepath.Join(private, "hook-stderr"), filepath.Join(private, "pi-exit")
	if err := os.WriteFile(launcher, []byte("#!/bin/sh\nexec "+core.CommandWord(executable)+` "$@" 2>`+core.CommandWord(stderrPath)+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	script := `export TMT_PI_FIXTURE_INDEPENDENT=1 TMT_PI_FIXTURE_DIR="$1" PI_CODING_AGENT_DIR="$1/pi-home" TMT_EXECUTABLE="$2"
"$3"
printf '%s\n' "$?" > "$4.tmp" && /bin/mv "$4.tmp" "$4"
IFS= read -r keep`
	options := append([]string{"new-window", "-d", "-t", "=t:", "-P", "-F", "#{pane_id}", "-c", private}, clitest.PaneEnvironment(t, env)...)
	paneID := strings.TrimSpace(server.Run(append(options, "/bin/sh", "-c", script, "fixture", private, launcher, fakePi, exitPath)...))
	pane := ports.PaneRef{Server: server.Socket, PaneID: paneID}
	fixture := independentPi{t: t, ctx: ctx, root: root, fixture: private}
	fixture.wait("independent-ready")
	defer func() {
		fixture.stop()
		fixture.wait(filepath.Base(exitPath))
		if status, err := os.ReadFile(exitPath); err != nil || string(status) != "0\n" {
			t.Errorf("private fake Pi exit = %q, %v", status, err)
		}
	}()
	ready, err := os.ReadFile(fixture.path("independent-ready"))
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	if _, err := fmt.Sscan(string(ready), &pid); err != nil || pid <= 0 {
		t.Fatalf("fake Pi PID = %q: %v", ready, err)
	}
	observed, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, pid)
	if err != nil || observed.State != runtime.Alive || !observed.Incarnation.Valid() {
		t.Fatalf("fake Pi process = %+v, %v", observed, err)
	}

	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := host.EnsureServerID(ctx, pane.Server); err != nil {
		t.Fatal(err)
	}
	probe, err := host.ProbeBinding(ctx, pane)
	if err != nil || probe.State != core.EndpointProbeLive || len(probe.Panes) != 1 ||
		probe.Panes[0].Incarnation == nil || probe.Panes[0].PID == uint64(pid) {
		t.Fatalf("fixture needs an independent Pi child in the pane: %+v, %v", probe, err)
	}
	identity := core.Identity{ID: "44444444-4444-4444-8444-444444444444", Name: "Member", CanonicalName: "member", Lifetime: core.LifetimeSaved}
	binding := core.Binding{ID: "77777777-7777-4777-8777-777777777777", IdentityID: identity.ID,
		Server: probe.Server, PaneID: paneID, PanePID: probe.Panes[0].PID, PaneIncarnation: probe.Panes[0].Incarnation,
		Session: core.BindingSessionState{RuntimeState: "unknown"}}
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Write(ctx, func(tx ports.StoreTx) error { return tx.Identities().Insert(identity, hookNowMs()) }); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	write := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	write("PRAGMA busy_timeout=1000")
	write(`INSERT INTO bindings(id,identity_id,transport,pane_id,server_id,socket_path,server_pid,server_start_time,
        pane_pid,pane_incarnation,bound_at,last_verified_at) VALUES (?,?,'tmux',?,?,?,?,?,?,?,'2100','2100')`,
		binding.ID, identity.ID, paneID, binding.Server.ID, binding.Server.Socket, binding.Server.PID,
		binding.Server.StartTime, binding.PanePID, *binding.PaneIncarnation)
	write(`INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,runtime_mode,
        provider_session_id,driver_state,driver_state_version,channel,stale_at_ms,resume_pending_at_ms)
        VALUES (?,?,?,'default',?,'{"model":"fixture/seed"}',1,0,100,200)`, identity.ID, remembered, remembered, independentPiSession)
	if published, err := host.PublishBinding(ctx, binding, identity); err != nil || !published {
		t.Fatalf("private named pane marker = %t, %v", published, err)
	}
	preferences := func() string {
		t.Helper()
		var value string
		if err := db.QueryRowContext(ctx, `SELECT json_array(preferred_harness,remembered_harness,runtime_mode,
            provider_session_id,channel,driver_state_version,json(driver_state),stale_at_ms,resume_pending_at_ms)
            FROM identity_session_preferences WHERE identity_id=?`, identity.ID).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	before := preferences()
	since := hookNowMs()
	stdout := fixture.send(fmt.Sprintf(`{"event":"session_start","session_id":%q,"reason":%q}`, independentPiSession, reason))
	stderr, err := os.ReadFile(stderrPath)
	if err != nil {
		t.Fatal(err)
	}
	// Only the private notes directory depends on the per-arm root.
	result := rememberedPiResult{stdout: strings.ReplaceAll(stdout, root.Dir, "<state>"), stderr: string(stderr), preferences: preferences()}
	session := fixture.session()
	marker, err := host.ProbeBinding(ctx, pane)
	if err != nil || len(marker.Panes) != 1 || marker.Panes[0].Marker == nil || *marker.Panes[0].Marker != binding.Marker(identity) {
		t.Fatalf("startup changed the private binding marker: %+v, %v", marker, err)
	}
	if refusal == "" {
		expected := core.BindingSessionState{RuntimeState: "running", LastTransition: &transition,
			Runtime: &core.ProcessIncarnation{PID: uint64(pid), StartIdentity: observed.Incarnation.Start}, ProviderSessionID: new(independentPiSession)}
		if !reflect.DeepEqual(session, expected) {
			t.Errorf("admitted Pi session = %+v, want %+v", session, expected)
		}
		expectedPrefs := fmt.Sprintf(`["pi","pi","default",%q,0,1,{"model":"fixture/seed"},null,null]`, independentPiSession)
		if result.preferences != expectedPrefs || result.stderr != "" ||
			!strings.Contains(result.stdout, `"hookEventName":"SessionStart"`) || !strings.Contains(result.stdout, "TMT identity:") {
			t.Errorf("Pi startup result = %+v, want SessionStart context and preferences %s", result, expectedPrefs)
		}
		return result
	}
	if session.StartRefusal == nil {
		t.Errorf("Pi start lacked its %s refusal", refusal)
	} else {
		var doc struct {
			Driver, Session, Reason string
			AtMs                    uint64
		}
		if err := json.Unmarshal([]byte(*session.StartRefusal), &doc); err != nil || doc.AtMs < since || doc.AtMs > hookNowMs() {
			t.Errorf("Pi start refusal timestamp = %q, %v", *session.StartRefusal, err)
		}
		result.refusal = strings.Replace(*session.StartRefusal, fmt.Sprintf(`"atMs":%d`, doc.AtMs), `"atMs":0`, 1)
		want := fmt.Sprintf(`{"driver":"pi","session":%q,"reason":%q,"atMs":0}`, independentPiSession, refusal)
		if result.refusal != want {
			t.Errorf("Pi start refusal = %s, want %s", result.refusal, want)
		}
	}
	session.StartRefusal = nil
	warning := filepath.Base(executable) + ": lifecycle context unavailable; continuing without context.\n"
	if !reflect.DeepEqual(session, binding.Session) || result.preferences != before || result.stdout != "{}" || result.stderr != warning {
		t.Errorf("refused Pi start changed state or output: %+v, %+v", session, result)
	}
	return result
}

// GO1-48: native Pi UI activity (Activity::observe, after_activity) and
// before-agent prompt admission (commit_main_event_turn_with, confirm_by_prompt,
// the keep reservation with the configured person). An independent Pi sends
// the same events to Go and native; after each, the activity state, observed
// model, capture batches, kept owner and capture entries agree.
func TestIndependentPiPromptAndActivityMatchNative(t *testing.T) {
	world := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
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
	events := []string{
		// UI activity before any turn changes nothing on either runtime.
		`{"event":"ui_prompt_start","session_id":"` + independentPiSession + `","model":"fixture/wait"}`,
		`{"event":"before_agent_start","session_id":"` + independentPiSession + `","model":"fixture/model","prompt":"an ordinary prompt"}`,
		`{"event":"ui_prompt_start","session_id":"` + independentPiSession + `","model":"fixture/wait"}`,
		`{"event":"ui_prompt_end","session_id":"` + independentPiSession + `"}`,
		`{"event":"ui_prompt_start","session_id":"` + independentPiSession + `"}`,
		`{"event":"ui_prompt_end","session_id":"` + independentPiSession + `","idle":true}`,
		`{"event":"before_agent_start","session_id":"` + independentPiSession + `","prompt":"/keep remember this answer"}`,
		`{"event":"before_agent_start","session_id":"` + independentPiSession + `"}`,
		`{"event":"before_agent_start","session_id":"33333333-3333-4333-8333-333333333333","prompt":"a stale session"}`,
	}
	traces := map[string][]string{}
	for _, rt := range runtimes {
		pi := startIndependentPi(t, ctx, world, rt.name+"-prompt", rt.executable, rt.rootKey, rt.scope, fakePi, seedConfiguredPerson)
		trace := []string{fmt.Sprintf("startup %q %s", pi.startedContext(), piPromptSnapshot(t, ctx, pi.root))}
		for _, event := range events {
			out := pi.send(event)
			trace = append(trace, fmt.Sprintf("%q %s", strings.TrimSpace(out), piPromptSnapshot(t, ctx, pi.root)))
		}
		pi.stop()
		traces[rt.name] = trace
	}
	for name, trace := range traces {
		for i, line := range trace {
			t.Logf("%s[%d] %s", name, i, line)
		}
	}
	// GO2-22: the independent startup prints native SessionStart identity context.
	if !strings.Contains(traces["go"][0], "hookSpecificOutput") || !strings.Contains(traces["go"][0], "SessionStart") ||
		!strings.Contains(traces["go"][0], "TMT identity:") {
		t.Fatalf("Go startup printed no SessionStart context: %s", traces["go"][0])
	}
	want := []string{"state=waiting", "state=idle", "state=working", "kept=Ben", "batches=3"}
	joined := strings.Join(traces["go"], "\n")
	for _, fragment := range want {
		if !strings.Contains(joined, fragment) {
			t.Fatalf("Go trace lacks %q:\n%s", fragment, joined)
		}
	}
	if native, ok := traces["native"]; ok {
		for i := range traces["go"] {
			if i >= len(native) || native[i] != traces["go"][i] {
				t.Fatalf("step %d differs\nGo:     %s\nnative: %s", i, traces["go"][i], native[min(i, len(native)-1)])
			}
		}
	}
}

// seedConfiguredPerson configures user.name Ben and marks the Ben identity as
// the person (native ops person metadata), so a keep prompt reserves for Ben.
func seedConfiguredPerson(root home.Root, _ []string) {
	if err := os.WriteFile(root.Config, []byte(`{"user":{"name":"Ben"}}`), 0600); err != nil {
		panic(err)
	}
	ctx := context.Background()
	store, err := storage.Open(ctx, root)
	if err != nil {
		panic(err)
	}
	defer store.Close()
	value := "true"
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		id := core.IdentityID("70000000-0000-4000-8000-000000000001")
		if err := tx.Identities().Insert(core.Identity{ID: id, Name: "Ben", CanonicalName: "ben", Lifetime: core.LifetimeSaved}, hookNowMs()); err != nil {
			return err
		}
		_, err := tx.Identities().ApplyMetadata(id, []core.MetadataChange{{Key: "user", Value: &value}})
		return err
	}); err != nil {
		panic(err)
	}
}

// piPromptSnapshot is the durable state the native prompt and activity
// writers own, without wall times, PIDs or random IDs.
func piPromptSnapshot(t *testing.T, ctx context.Context, root home.Root) string {
	t.Helper()
	return piSnapshotRead(t, ctx, root, func(db *sql.DB) (string, error) {
		var driverState sql.NullString
		if err := db.QueryRowContext(ctx, `SELECT p.driver_state FROM identity_session_preferences p
		JOIN identities i ON i.id=p.identity_id WHERE i.name='Member'`).Scan(&driverState); err != nil && err != sql.ErrNoRows {
			return "", err
		}
		var state struct {
			Model    string `json:"model"`
			Activity struct {
				State string `json:"state"`
			} `json:"activity"`
			Observed struct {
				Model string `json:"model"`
			} `json:"observed"`
		}
		if driverState.Valid {
			_ = json.Unmarshal([]byte(driverState.String), &state)
		}
		var batches, open int
		var kept sql.NullString
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*), COUNT(*) FILTER (WHERE b.closed_ms IS NULL),
		(SELECT k.name FROM capture_batches c JOIN identities k ON k.id=c.kept_owner_identity_id WHERE c.closed_ms IS NULL)
		FROM capture_batches b`).Scan(&batches, &open, &kept); err != nil {
			return "", err
		}
		rows, err := db.QueryContext(ctx, `SELECT kind, COUNT(*) FROM capture_entries GROUP BY kind ORDER BY kind`)
		if err != nil {
			return "", err
		}
		defer rows.Close()
		var entries []string
		for rows.Next() {
			var kind string
			var count int
			if err := rows.Scan(&kind, &count); err != nil {
				return "", err
			}
			entries = append(entries, fmt.Sprintf("%s:%d", kind, count))
		}
		if err := rows.Err(); err != nil {
			return "", err
		}
		return fmt.Sprintf("state=%s model=%s observed=%s batches=%d open=%d kept=%s entries=%v",
			state.Activity.State, state.Model, state.Observed.Model, batches, open, kept.String, entries), nil
	})
}

// GO1-49: native hook_queue/capture.rs prepare and ingest_hook_capture on
// Pi agent_settled. An independent Pi settles a kept turn with final text, a
// turn with its kept byte count, an aborted turn and a stale session; Go and
// native agree on activity, batches, capture entries and kept finals.
func TestIndependentPiFinalCaptureMatchesNative(t *testing.T) {
	world := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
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
	s := independentPiSession
	events := []string{
		`{"event":"before_agent_start","session_id":"` + s + `","prompt":"/keep what is the answer"}`,
		`{"event":"agent_settled","session_id":"` + s + `","final_text":"the kept answer"}`,
		`{"event":"before_agent_start","session_id":"` + s + `","prompt":"/keep a long one"}`,
		`{"event":"agent_settled","session_id":"` + s + `","final_text":"cut short","final_text_bytes":40000}`,
		// A kept byte count only marks truncation at the stored cap (native FinalText::from_kept).
		`{"event":"before_agent_start","session_id":"` + s + `","prompt":"/keep the longest"}`,
		`{"event":"agent_settled","session_id":"` + s + `","final_text":"` + strings.Repeat("x", 16384) + `","final_text_bytes":40000}`,
		`{"event":"before_agent_start","session_id":"` + s + `","prompt":"an ordinary prompt"}`,
		`{"event":"agent_settled","session_id":"` + s + `","aborted":true,"final_text":"must not publish"}`,
		`{"event":"before_agent_start","session_id":"` + s + `","prompt":"/keep stale"}`,
		`{"event":"agent_settled","session_id":"33333333-3333-4333-8333-333333333333","final_text":"from another session"}`,
	}
	traces := map[string][]string{}
	for _, rt := range runtimes {
		pi := startIndependentPi(t, ctx, world, rt.name+"-final", rt.executable, rt.rootKey, rt.scope, fakePi, seedConfiguredPerson)
		trace := []string{fmt.Sprintf("startup %q", pi.startedContext())}
		for _, event := range events {
			out := pi.send(event)
			trace = append(trace, fmt.Sprintf("%q %s | %s", strings.TrimSpace(out), piPromptSnapshot(t, ctx, pi.root), piFinalSnapshot(t, ctx, pi.root)))
		}
		pi.stop()
		traces[rt.name] = trace
	}
	for name, trace := range traces {
		for i, line := range trace {
			t.Logf("%s[%d] %s", name, i, line)
		}
	}
	joined := strings.Join(traces["go"], "\n")
	for _, fragment := range []string{`'the kept answer'`, "'cut short' provider=pi truncated=0 bytes=9", "truncated=1 bytes=40000", "state=idle"} {
		if !strings.Contains(joined, fragment) {
			t.Fatalf("Go trace lacks %q:\n%s", fragment, joined)
		}
	}
	if strings.Contains(joined, "must not publish") || strings.Contains(joined, "from another session") {
		t.Fatalf("Go published an aborted or stale final:\n%s", joined)
	}
	if native, ok := traces["native"]; ok {
		for i := range traces["go"] {
			if i >= len(native) || native[i] != traces["go"][i] {
				t.Fatalf("step %d differs\nGo:     %s\nnative: %s", i, traces["go"][i], native[min(i, len(native)-1)])
			}
		}
	}
}

// piFinalSnapshot lists capture entries and kept finals without wall times
// or random IDs.
func piFinalSnapshot(t *testing.T, ctx context.Context, root home.Root) string {
	t.Helper()
	return piSnapshotRead(t, ctx, root, func(db *sql.DB) (string, error) {
		var parts []string
		collect := func(query string) error {
			rows, err := db.QueryContext(ctx, query)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var line string
				if err := rows.Scan(&line); err != nil {
					return err
				}
				parts = append(parts, line)
			}
			return rows.Err()
		}
		if err := collect(`SELECT 'entry ' || kind || ' ' || source || ' ' || delivery || ' ' || COALESCE(failure,'-') FROM capture_entries ORDER BY sequence`); err != nil {
			return "", err
		}
		if err := collect(`SELECT 'final ' || CASE WHEN length(r.text) > 64 THEN 'len' || length(r.text) ELSE quote(r.text) END || ' provider=' || r.provider || ' truncated=' || r.truncated ||
		' bytes=' || r.original_bytes || ' session=' || COALESCE(r.session_id,'-') || ' kept=' || COALESCE(k.name,'-')
		FROM recent_responses r LEFT JOIN identities k ON k.id=r.kept_owner_identity_id ORDER BY r.sequence`); err != nil {
			return "", err
		}
		return strings.Join(parts, "; "), nil
	})
}

// piSnapshotRead runs one whole snapshot read and repeats it, bounded, while
// SQLite reports contention (storage.IsBusy). busy_timeout covers a commit
// in flight, but a read-only connection gets SQLITE_BUSY without the busy
// handler while a writer recovers or resets the WAL (run 47432967364 failed
// in 1.7 s with a 5 s timeout set). Any other error, or contention past the
// 5 s bound, fails the test.
func piSnapshotRead(t *testing.T, ctx context.Context, root home.Root, read func(*sql.DB) (string, error)) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		db, err := sql.Open("sqlite", piSnapshotDSN(root))
		if err != nil {
			t.Fatal(err)
		}
		snapshot, err := read(db)
		db.Close()
		if err == nil || !storage.IsBusy(err) || time.Now().After(deadline) {
			if err != nil {
				t.Fatal(err)
			}
			return snapshot
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(25 * time.Millisecond):
		}
	}
}

// piSnapshotDSN reads like the product's read-only inspection: mode=ro with
// a busy timeout, so a commit in flight is waited for rather than reported as
// SQLITE_BUSY.
func piSnapshotDSN(root home.Root) string {
	return storagetest.ReadOnlyOracleDSN(root.Database)
}

// publishFixtureFile makes a whole file appear at once. A fixture polls for
// the name and reads it immediately, so a direct write could hand it an empty
// or partial payload under load (the unbound-hint reds of 12-01).
func publishFixtureFile(t *testing.T, path string, data []byte) {
	t.Helper()
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(temporary, path); err != nil {
		t.Fatal(err)
	}
}
