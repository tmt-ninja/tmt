//go:build darwin || linux

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

type badgePreflightHost struct {
	bindingHost
	resolved int
}

func (h *badgePreflightHost) ResolvePane(_ context.Context, _, target string) (ports.PaneRef, error) {
	h.resolved++
	if target == "%9" {
		return ports.PaneRef{}, tmux.ErrPaneNotFound
	}
	return ports.PaneRef{Server: "/private/badge-fixture", PaneID: target}, nil
}

func TestBindingBadgeSettingsPreflight(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	root := home.Root{Dir: dir, Database: home.DatabaseIn(dir), Config: filepath.Join(dir, "config.json")}
	if err := os.WriteFile(root.Config, []byte(`{"ui":{"paneBadge":"invalid"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	host := &badgePreflightHost{}
	b := bindingCLI{root: root, host: host, lookup: func(string) (string, bool) { return "", false }}
	cases := []struct {
		args    []string
		code    string
		lookups int
	}{
		{[]string{"mv", "Old", "New"}, "CONFIG_ERROR", 0},
		{[]string{"name", "New"}, "PANE_NOT_FOUND", 0},
		{[]string{"add", "%9", "New"}, "PANE_NOT_FOUND", 1},
		{[]string{"add", "%1", "New"}, "CONFIG_ERROR", 1},
	}
	for _, test := range cases {
		t.Run(strings.Join(test.args, " "), func(t *testing.T) {
			inv, failure := parse(test.args)
			if failure != nil {
				t.Fatal(failure)
			}
			before := host.resolved
			var report output.Report
			if inv.path[0] == "mv" {
				report = (application{}).runBinding(t.Context(), root, inv)
			} else {
				report = b.run(t.Context(), inv)
			}
			failure, ok := report.(*output.Failure)
			if !ok || failure.Code != test.code {
				t.Fatalf("want %s, got %#v", test.code, report)
			}
			if host.resolved-before != test.lookups {
				t.Fatalf("host lookups: got %d, want %d", host.resolved-before, test.lookups)
			}
			if _, err := os.Lstat(root.Database); !os.IsNotExist(err) {
				t.Fatalf("refusal touched database: %v", err)
			}
		})
	}
}

func TestWhoamiHintsForClaudeBackgroundWithoutPane(t *testing.T) {
	world := t.TempDir()
	t.Setenv("HOME", world)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "config"))
	t.Setenv(home.EnvHome, filepath.Join(world, "state"))
	// No tmux binary is available to this unit. Initial caller resolution
	// therefore has no pane without starting a subprocess.
	t.Setenv("PATH", world)
	for _, tc := range []struct {
		name, value string
		present     bool
	}{
		{"unset", "", false},
		{"empty", "", true},
		{"set", "/fixture/claude-job", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			app := application{caller: callerSelector{lookup: func(key string) (string, bool) {
				if key == "CLAUDE_JOB_DIR" {
					return tc.value, tc.present
				}
				return "", false
			}}}
			code := app.run(t.Context(), []string{"whoami", "--json"}, &stdout, &stderr)
			// A background session may belong to a member's pane, so TMT does not say otherwise.
			message := "This terminal belongs to no member."
			if tc.present {
				message = "Not running inside a resolvable tmux pane."
			}
			var result struct {
				Error struct{ Code, Message string }
			}
			if code != 3 || json.Unmarshal(stdout.Bytes(), &result) != nil ||
				result.Error.Code != "PANE_NOT_FOUND" || result.Error.Message != message {
				t.Fatalf("whoami exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
			}
			want := ""
			if tc.present {
				want = "hint: This command may run inside a Claude background session that cannot be tied to a pane. Stop it (`claude agents --json` lists its id and sessionId; then `claude stop <id>`) and resume it in that pane: `tmt run <name> claude --resume <sessionId>`\n"
			}
			if stderr.String() != want {
				t.Fatalf("stderr = %q, want %q", stderr.String(), want)
			}
		})
	}
}

// Native verified_stop::agent_ended removes a hand-bound pane without
// stopping its foreground program.
func TestRemoveHandBoundProgramKeepsPaneProcess(t *testing.T) {
	server := tmuxtest.Start(t)
	pane := strings.TrimSpace(server.Run("new-window", "-d", "-t", "=t:", "-P", "-F", "#{pane_id}", "/bin/sleep", "30"))
	serverPID := strings.TrimSpace(server.Run("display-message", "-p", "#{pid}"))
	panePID := strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{pane_pid}"))
	waitForPrivateFake(t, t.Context(), func() (bool, error) {
		return strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{pane_current_command}")) == "sleep", nil
	})
	lookup := func(key string) (string, bool) {
		value, present := map[string]string{"TMUX": server.Socket + "," + serverPID + ",0", "TMUX_PANE": pane}[key]
		return value, present
	}
	root, store := bindingCommandWorld(t)
	cli := newBindingCLI(store, lookup)
	cli.root = root
	run := func(args ...string) output.Report {
		t.Helper()
		inv, failure := parse(args)
		if failure != nil {
			t.Fatal(failure)
		}
		return cli.run(t.Context(), inv)
	}
	if bound := run("add", pane, "Worker"); bound.ExitStatus() != 0 {
		t.Fatalf("bind: %+v", bound.JSON())
	}
	if removed := run("rm", "Worker"); removed.ExitStatus() != 0 {
		t.Fatalf("rm: %+v", removed.JSON())
	}
	if want, got := panePID+"|sleep", strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{pane_pid}|#{pane_current_command}")); got != want {
		t.Fatalf("removed or replaced the pane process: %q, want %q", got, want)
	}
	if marker := server.Run("show-options", "-pqv", "-t", pane, tmux.AgentOption); marker != "" {
		t.Fatalf("binding marker survived removal: %q", marker)
	}
	if got := bindingTestJSON(t, run("whoami")); got["bound"] != false {
		t.Fatalf("hand-bound caller still active: %+v", got)
	}
}

// Native verified_stop.rs agent_ended refuses an unobserved host only on
// unknown evidence: a binding whose pane marker no longer matches (here a
// cleared marker) and that has no recorded agent process is removed, by rm
// and by the API identity action alike.
func TestRemoveMarkerMismatchedBindingLikeNative(t *testing.T) {
	server := tmuxtest.Start(t)
	serverPID := strings.TrimSpace(server.Run("display-message", "-p", "#{pid}"))
	panes := map[string]string{}
	for _, name := range []string{"Worker", "Other"} {
		panes[name] = strings.TrimSpace(server.Run("new-window", "-d", "-t", "=t:", "-P", "-F", "#{pane_id}", "/bin/sleep", "30"))
	}
	lookup := func(key string) (string, bool) {
		value, present := map[string]string{"TMUX": server.Socket + "," + serverPID + ",0", "TMUX_PANE": panes["Worker"]}[key]
		return value, present
	}
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "go"))
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	cli := newBindingCLI(store, lookup)
	cli.root = root
	run := func(args ...string) output.Report {
		t.Helper()
		inv, failure := parse(args)
		if failure != nil {
			t.Fatal(failure)
		}
		return cli.run(t.Context(), inv)
	}
	for name, pane := range panes {
		if bound := run("add", pane, name); bound.ExitStatus() != 0 {
			t.Fatalf("bind %s: %+v", name, bound.JSON())
		}
		server.Run("set-option", "-p", "-u", "-t", pane, tmux.AgentOption)
	}
	if removed := run("rm", "Worker", "--force"); removed.ExitStatus() != 0 {
		t.Fatalf("rm on a cleared marker: %d %+v", removed.ExitStatus(), removed.JSON())
	}
	entry, err := cli.findEntry(t.Context(), "Other")
	if err != nil || entry.identity == nil || entry.binding == nil {
		t.Fatalf("Other entry = %+v, %v", entry, err)
	}
	if state, _ := core.EvaluateBinding(*entry.identity, entry.binding, cli.recordedProbe(t.Context(), *entry.binding)); state != core.BindingMarkerMismatch {
		t.Fatalf("cleared marker evidence = %v, want marker mismatch", state)
	}
	result, fault := removeIdentityAPI(t.Context(), root, cli, *entry.identity, entry.binding, &identityActionResult{}, nil)
	if outcome, _ := result.(*identityActionResult); fault != nil || outcome == nil || outcome.Outcome != "removed" {
		t.Fatalf("API remove on a cleared marker = %+v, %+v", result, fault)
	}
	for _, name := range []string{"Worker", "Other"} {
		if entry, err := cli.findEntry(t.Context(), name); err == nil && entry.identity != nil {
			t.Fatalf("%s survived removal: %+v", name, entry)
		}
	}
}

// respawnAfterList replaces the pane's process right after tmux listed it, as
// a restore does while it starts that pane's member.
type respawnAfterList struct {
	process.Runner
	respawn func()
}

func (r respawnAfterList) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	got, err := r.Runner.Run(ctx, spec)
	if slices.Contains(spec.Args, "list-panes") {
		r.respawn()
	}
	return got, err
}

// After a crash the next server hands out the same pane IDs. While a restore
// starts the member of that pane, its process cannot be observed, and the
// member that was bound to the ID before must still be free to start: the
// recorded server is not the one that answers.
func TestABindingOfAnEndedServerIsLostWhileItsPaneIDIsBeingStarted(t *testing.T) {
	server := tmuxtest.Start(t)
	cli := newBindingCLI(nil, func(string) (string, bool) { return "", false })
	server.Run("set-option", "-s", tmux.ServerIDOption, "00000000-0000-4000-8000-000000000002")
	open := func() string {
		return strings.TrimSpace(server.Run("new-window", "-d", "-t", "=t:", "-P", "-F", "#{pane_id} #{pane_pid}", "/bin/sleep", "30"))
	}
	ended, endedText, _ := strings.Cut(open(), " ")
	pane, _, _ := strings.Cut(open(), " ")
	endedPID, err := strconv.ParseUint(endedText, 10, 31)
	if err != nil {
		t.Fatal(err)
	}
	gone := func(pid int) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			if seen, err := cli.process(t.Context(), pid); err == nil && seen.State == runtime.Gone {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("process %d did not end", pid)
			}
		}
	}
	server.Run("kill-pane", "-t", ended)
	gone(int(endedPID))
	client, ok := cli.host.(tmux.Client)
	if !ok {
		t.Fatal("the binding host is not the tmux client")
	}
	client.Process = respawnAfterList{respawn: func() {
		before, err := strconv.Atoi(strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{pane_pid}")))
		if err != nil {
			t.Fatal(err)
		}
		server.Run("respawn-pane", "-k", "-t", pane, "/bin/sleep", "30")
		gone(before)
	}}
	cli.host = client
	start := "ps-v1:Sat Jan 1 00:00:00 2000"
	identity := core.Identity{ID: "worker", Name: "Worker", CanonicalName: "worker"}
	binding := core.Binding{ID: "binding", IdentityID: identity.ID, PaneID: pane, PanePID: endedPID, PaneIncarnation: &start,
		Server: core.ServerEvidence{Host: "tmux", Socket: server.Socket, ID: "00000000-0000-4000-8000-000000000001",
			PID: endedPID, StartTime: "1"}}
	if state, _ := core.EvaluateBinding(identity, &binding, cli.recordedProbe(t.Context(), binding)); state != core.BindingEndpointLost {
		t.Fatalf("binding of an ended server = %v, want its endpoint lost", state)
	}
}

func TestRemoveRecordedRuntimeRequiresNativeEndedProof(t *testing.T) {
	const start = "ps-v1:Sat Jan 1 00:00:00 2000"
	binding := core.Binding{Session: core.BindingSessionState{RuntimeState: "unknown",
		Runtime: &core.ProcessIncarnation{PID: 42, StartIdentity: start}}}
	for _, tc := range []struct {
		state   runtime.State
		start   string
		refusal bool
	}{
		{runtime.Alive, start, true},
		{runtime.Suspended, start, true},
		{runtime.Unknown, "", true},
		{runtime.Alive, "ps-v1:Sat Jan 1 00:00:01 2000", false},
		{runtime.Gone, "", false},
	} {
		// The process is the proof: a host that does not answer changes nothing.
		for _, host := range []core.BindingEvidence{core.BindingActive, core.BindingUnknown} {
			cli := bindingCLI{process: func(_ context.Context, pid int) (runtime.Observation, error) {
				return runtime.Observation{State: tc.state, Incarnation: runtime.Incarnation{PID: pid, Start: tc.start}}, nil
			}}
			failure := cli.checkRemovable(t.Context(), core.Identity{Name: "Worker"}, binding, host)
			if (failure != nil) != tc.refusal || failure != nil && failure.Code != "AGENT_RUNNING" {
				t.Fatalf("runtime %v start %q host %v: removal failure %+v", tc.state, tc.start, host, failure)
			}
		}
	}
	// A pane bound by hand has no recorded process, so there its host decides.
	for host, refusal := range map[core.BindingEvidence]bool{core.BindingActive: false, core.BindingUnknown: true} {
		if failure := (bindingCLI{}).checkRemovable(t.Context(), core.Identity{Name: "Worker"}, core.Binding{}, host); (failure != nil) != refusal {
			t.Fatalf("hand-bound pane, host %v: %+v", host, failure)
		}
	}
}

func TestBindingCommandsUseOnlyGoMetadataOnPrivateTmux(t *testing.T) {
	server := tmuxtest.Start(t)
	pane := strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))
	target := strings.TrimSpace(server.Run("display-message", "-p", "#{session_name}:#{window_index}.#{pane_index}"))
	pid := strings.TrimSpace(server.Run("display-message", "-p", "#{pid}"))
	const nativePane = `{"version":1,"native":"untouched"}`
	const nativeServer = "47056d21-31b6-4f04-af6b-5b48ee610513"
	server.Run("set-option", "-p", "-t", pane, otherFlavorTMUXOption("agent"), nativePane)
	server.Run("set-option", "-s", otherFlavorTMUXOption("server-id"), nativeServer)

	lookup := func(key string) (string, bool) {
		value, present := map[string]string{
			"TMUX": server.Socket + "," + pid + ",0", "TMUX_PANE": pane,
		}[key]
		return value, present
	}
	root, store := bindingCommandWorld(t)
	cli := newBindingCLI(store, lookup)
	cli.root = root
	if cli.host == nil {
		t.Fatal("private tmux host unavailable")
	}
	run := func(args ...string) map[string]any {
		t.Helper()
		inv, failure := parse(append(args, "--json"))
		if failure != nil {
			t.Fatalf("parse %v: %+v", args, failure)
		}
		report := cli.run(t.Context(), inv)
		if report.ExitStatus() != 0 {
			t.Fatalf("command %v: %+v", args, report.JSON())
		}
		return bindingTestJSON(t, report)
	}
	if got := run("whoami"); got["bound"] != false || got["pane"] != pane || got["session"] != nil {
		t.Fatalf("unbound caller = %+v", got)
	}
	bound := run("add", target, "Example")
	if bound["bound"] != true || bound["pane"] != pane || bound["lifetime"] != "temporary" {
		t.Fatalf("add = %+v", bound)
	}
	id := bound["id"]
	if got := run("name", "--save", "example"); got["id"] != id || got["lifetime"] != "saved" {
		t.Fatalf("same pane promotion = %+v", got)
	}
	if got := run("whoami"); got["id"] != id || got["interfaceKind"] != "container" || got["bound"] != true {
		t.Fatalf("bound caller = %+v", got)
	}
	if got := run("ls", "EXAMPLE"); got["presence"] != "active" || got["address"] != "tmux:"+pane {
		t.Fatalf("named listing = %+v", got)
	}
	if got := run("ls", pane); got["identity"].(map[string]any)["id"] != id {
		t.Fatalf("pane listing = %+v", got)
	}
	if got := run("ls", "--here"); len(got["identities"].([]any)) != 1 {
		t.Fatalf("session listing = %+v", got)
	}
	if got := run("ls", "--temp"); len(got["identities"].([]any)) != 0 {
		t.Fatalf("temporary filter = %+v", got)
	}
	moved := run("mv", "example", "Renamed")
	if moved["previousName"] != "Example" || moved["renamed"] != true ||
		moved["identity"].(map[string]any)["id"] != id || moved["pane"].(map[string]any)["updated"] != true {
		t.Fatalf("mv = %+v", moved)
	}
	inv, failure := parse([]string{"rm", "renamed"})
	if failure != nil {
		t.Fatal(failure)
	}
	report := cli.run(t.Context(), inv)
	if failure, ok := report.(*output.Failure); !ok || failure.Code != "CONFIRMATION_REQUIRED" || report.ExitStatus() != 5 {
		t.Fatalf("saved removal confirmation = %+v", report.JSON())
	}
	if got := run("rm", "--force", "renamed"); got["removed"] != true || got["identity"].(map[string]any)["id"] != id {
		t.Fatalf("rm = %+v", got)
	}
	if got := run("whoami"); got["bound"] != false {
		t.Fatalf("caller was still bound: %+v", got)
	}
	if option := server.Run("show-options", "-pqv", "-t", pane, tmux.AgentOption); option != "" {
		t.Fatalf("Go marker was not cleared: %q", option)
	}
	if option := server.Run("show-options", "-pv", "-t", pane, otherFlavorTMUXOption("agent")); option != nativePane+"\n" {
		t.Fatalf("native pane metadata changed: %q", option)
	}
	if option := server.Run("show-options", "-sv", otherFlavorTMUXOption("server-id")); option != nativeServer+"\n" {
		t.Fatalf("native server ID changed: %q", option)
	}

	automatic, err := core.ValidateName("claude-auto")
	if err != nil {
		t.Fatal(err)
	}
	claimed, refusal := cli.bind(t.Context(), ports.PaneRef{Server: server.Socket, PaneID: pane},
		callerClaim{}, bindingSelection{name: automatic, autoNamed: true})
	if refusal != nil || claimed.identity == nil || !claimed.identity.AutoNamed {
		t.Fatalf("automatic binding = %+v, %v", claimed, refusal)
	}
	named := run("name", "--save", "Ready")
	if named["id"] != string(claimed.identity.ID) || named["name"] != "Ready" || named["lifetime"] != "saved" {
		t.Fatalf("name replaced the auto-named identity: %+v", named)
	}
}

// Native binding/operations.rs admits an explicit legacy claim and recovers a
// pending marker only after the publisher incarnation is gone.
func TestExplicitBindingRecoversLegacyAndOrphanMetadata(t *testing.T) {
	ctx := t.Context()
	server := tmuxtest.Start(t)
	pane := strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))
	serverPID := strings.TrimSpace(server.Run("display-message", "-p", "#{pid}"))
	ref := ports.PaneRef{Server: server.Socket, PaneID: pane}
	root, store := bindingCommandWorld(t)
	cli := newBindingCLI(store, func(key string) (string, bool) {
		value, ok := map[string]string{"TMUX": server.Socket + "," + serverPID + ",0", "TMUX_PANE": pane}[key]
		return value, ok
	})
	cli.root = root
	command := func(args ...string) output.Report {
		t.Helper()
		inv, failure := parse(args)
		if failure != nil {
			t.Fatal(failure)
		}
		return cli.run(ctx, inv)
	}
	option := func() string {
		return strings.TrimSuffix(server.Run("show-options", "-p", "-t", pane, "-v", tmux.AgentOption), "\n")
	}

	const legacy = `{"version":1,"globalIdentity":{"name":"Legacy","canonicalName":"legacy"},"breadcrumb":"keep"}`
	server.Run("set-option", "-p", "-t", pane, tmux.AgentOption, legacy)
	name, err := core.ValidateName("Recovered")
	if err != nil {
		t.Fatal(err)
	}
	if _, failure := cli.bind(ctx, ref, callerClaim{}, bindingSelection{name: name}); failure == nil || option() != legacy {
		t.Fatalf("runtime claim acquired legacy option: %v, %q", failure, option())
	}
	if report := command("name", "Recovered", "--save"); report.ExitStatus() != 0 || !strings.Contains(option(), `"breadcrumb":"keep"`) {
		t.Fatalf("explicit legacy claim = %+v, %q", report.JSON(), option())
	}
	claim, failure := cli.callerClaim(ctx)
	if failure != nil {
		t.Fatal(failure)
	}
	if report := cli.unbind(ctx, claim); report.ExitStatus() != 0 {
		t.Fatalf("unbind = %+v", report.JSON())
	}
	probe, err := cli.host.ProbeBinding(ctx, ref)
	seen := bindingPane(probe, ref)
	if err != nil || seen == nil || seen.Marker != nil {
		t.Fatalf("unbound probe = %+v (%v)", probe, err)
	}

	owner, err := cli.process(ctx, os.Getpid())
	if err != nil || owner.State != runtime.Alive || !owner.Incarnation.Valid() {
		t.Fatalf("publisher proof = %+v (%v)", owner, err)
	}
	oldPublisher := runtime.Incarnation{PID: 4_000_000, Start: owner.Incarnation.Start}
	observe := cli.process
	publisherState := runtime.Alive
	cli.process = func(ctx context.Context, pid int) (runtime.Observation, error) {
		if pid == oldPublisher.PID {
			return runtime.Observation{State: publisherState, Incarnation: oldPublisher}, nil
		}
		return observe(ctx, pid)
	}
	now := cli.now()
	cli.now = func() uint64 { return now }
	reserved := core.BindingReservation{
		Target:      core.Binding{ID: core.BindingID(talkUUID()), Server: probe.Server, PaneID: pane, PanePID: seen.PID, PaneIncarnation: seen.Incarnation},
		Publisher:   core.ProcessIncarnation{PID: uint64(oldPublisher.PID), StartIdentity: oldPublisher.Start},
		CreatedAtMs: now, ExpiresAtMs: now + bindingLeaseMs,
	}
	var identity *core.Identity
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		var err error
		identity, err = tx.Identities().FindByCanonicalName("recovered")
		if err != nil || identity == nil {
			t.Fatalf("retained identity = %+v (%v)", identity, err)
		}
		reserved.Target.IdentityID = identity.ID
		created, err := tx.Bindings().Reserve(reserved, nil)
		if err != nil || !created {
			t.Fatalf("pending publication reserve = %t (%v)", created, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if published, err := cli.host.PublishBinding(ctx, reserved.Target, *identity); err != nil || !published {
		t.Fatalf("pending publication = %t (%v)", published, err)
	}
	raw := option()
	for _, state := range []runtime.State{runtime.Alive, runtime.Unknown} {
		publisherState = state
		if report := command("name", "Recovered"); report.ExitStatus() == 0 || option() != raw {
			t.Fatalf("publisher state %v changed the marker: %+v, %q", state, report.JSON(), option())
		}
	}
	publisherState = runtime.Gone
	report := command("name", "Recovered")
	if report.ExitStatus() != 0 || bindingTestJSON(t, report)["id"] != string(identity.ID) ||
		option() == raw || !strings.Contains(option(), `"breadcrumb":"keep"`) {
		t.Fatalf("orphan recovery = %+v, %q", report.JSON(), option())
	}
	replacement := option()
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		bindings := tx.Bindings()
		if exists, err := bindings.BindingExists(reserved.Target.ID); err != nil || exists {
			t.Fatalf("old publication remains: %t (%v)", exists, err)
		}
		current, err := bindings.FindByEndpoint(reserved.Target.EndpointKey())
		if err != nil || current == nil || current.IdentityID != identity.ID || !strings.Contains(replacement, string(current.ID)) {
			t.Fatalf("active replacement = %+v (%v)", current, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// A durable owner is absent, so an inherited pane PID in the old
	// metadata does not stop replacing that exact orphan, as in native.
	if report := cli.unbind(ctx, claim); report.ExitStatus() != 0 {
		t.Fatalf("unbind replacement = %+v", report.JSON())
	}
	stalePID := strings.Replace(raw, fmt.Sprintf(`"panePid":%d`, reserved.Target.PanePID), `"panePid":1`, 1)
	if stalePID == raw {
		t.Fatalf("fixture did not replace the orphan PID: %q", raw)
	}
	server.Run("set-option", "-p", "-t", pane, tmux.AgentOption, stalePID)
	report = command("name", "Recovered")
	if report.ExitStatus() != 0 || bindingTestJSON(t, report)["id"] != string(identity.ID) || option() == stalePID {
		t.Fatalf("recovery with stale marker PID = %+v, %q", report.JSON(), option())
	}
}

// Two TMT data directories on one tmux server (#8844): the second never takes
// a held pane by itself, and whatever it does there, the first keeps its member
// and can settle it with one command.
func TestAnotherStoreNeverMakesAMemberDisappear(t *testing.T) {
	server := tmuxtest.Start(t)
	serverPID := strings.TrimSpace(server.Run("display-message", "-p", "#{pid}"))
	pane := strings.TrimSpace(server.Run("new-window", "-d", "-t", "=t:", "-P", "-F", "#{pane_id}", "/bin/sleep", "60"))
	lookup := func(key string) (string, bool) {
		value, present := map[string]string{"TMUX": server.Socket + "," + serverPID + ",0", "TMUX_PANE": pane}[key]
		return value, present
	}
	open := func() (bindingCLI, func(args ...string) output.Report) {
		root, store := bindingCommandWorld(t)
		cli := newBindingCLI(store, lookup)
		cli.root = root
		return cli, func(args ...string) output.Report {
			t.Helper()
			inv, failure := parse(args)
			if failure != nil {
				t.Fatal(failure)
			}
			if args[0] == "unbind" {
				claim, failure := cli.callerClaim(t.Context())
				if failure != nil {
					t.Fatal(failure)
				}
				return cli.unbind(t.Context(), claim)
			}
			return cli.run(t.Context(), inv)
		}
	}
	_, first := open()
	other, second := open()
	named := first("name", "Owner", "--save")
	if named.ExitStatus() != 0 {
		t.Fatalf("name = %+v", named.JSON())
	}
	id := bindingTestJSON(t, named)["id"]
	marker := func() string { return server.Run("show-options", "-pqv", "-t", pane, tmux.AgentOption) }
	owner := func(label string, contested bool) {
		t.Helper()
		rows := bindingTestJSON(t, first("ls"))["identities"].([]any)
		if len(rows) != 1 {
			t.Fatalf("%s: %v", label, rows)
		}
		row := rows[0].(map[string]any)
		conflict, _ := row["conflict"].(map[string]any)
		if row["id"] != id || (row["presence"] == "active") == contested || (conflict != nil) != contested ||
			contested && (conflict["pane"] != pane || conflict["nextStep"] != flavor.Binary+" name --save Owner") {
			t.Fatalf("%s: the first store lists %v", label, row)
		}
	}
	held := marker()
	claim, failure := other.callerClaim(t.Context())
	if failure != nil {
		t.Fatal(failure)
	}
	// run and resume bind the caller's pane this way.
	name, err := other.targets.ValidateName("Thief")
	if err != nil {
		t.Fatal(err)
	}
	if _, failure := other.bind(t.Context(), claim.pane, claim, bindingSelection{name: name}); failure == nil || failure.Code != "PANE_ALREADY_BOUND" ||
		!strings.Contains(failure.Message, "'Owner'") || !strings.Contains(failure.Suggestion, flavor.Binary+" name <name>") {
		t.Fatalf("run in a held pane = %+v", failure)
	}
	if report := second("add", pane, "Thief"); report.ExitStatus() != 5 {
		t.Fatalf("add of a held pane = %+v", report.JSON())
	}
	if rows := bindingTestJSON(t, second("ls"))["identities"].([]any); len(rows) != 0 || marker() != held {
		t.Fatalf("a refusal left something behind: %v %s", rows, marker())
	}
	owner("untouched", false)
	// A person names the pane from inside. That is allowed, and hides nobody.
	if report := second("name", "Thief"); report.ExitStatus() != 0 {
		t.Fatalf("name inside the pane = %+v", report.JSON())
	}
	owner("taken over", true)
	// Its process still runs there, so the member is not started elsewhere.
	elsewhere := strings.TrimSpace(server.Run("new-window", "-d", "-t", "=t:", "-P", "-F", "#{pane_id}", "/bin/sleep", "60"))
	if report := first("add", elsewhere, "Owner"); report.ExitStatus() != 5 || !strings.Contains(fmt.Sprint(bindingTestJSON(t, report)), "NAME_ALREADY_ACTIVE") {
		t.Fatalf("a contested member moved: %+v", report.JSON())
	}
	owner("after a move elsewhere", true)
	if report := second("unbind"); report.ExitStatus() != 0 {
		t.Fatalf("unbind = %+v", report.JSON())
	}
	owner("without a mark", true)
	owner("listed again", true)
	if report := first("name", "Owner", "--save"); report.ExitStatus() != 0 {
		t.Fatalf("take back = %+v", report.JSON())
	}
	owner("taken back", false)

	// The other way out: the member is gone, and the pane is used for another.
	server.Run("set-option", "-p", "-u", "-t", pane, tmux.AgentOption)
	report := first("name", "Next")
	refused, ok := report.(*output.Failure)
	if !ok || refused.Code != "PANE_ALREADY_BOUND" || !strings.Contains(refused.Message, "Owner") ||
		!strings.Contains(refused.Suggestion, flavor.Binary+" unbind") {
		t.Fatalf("another member in a contested pane = %+v", report)
	}
	owner("after the refusal", true)
	if report := first("unbind"); report.ExitStatus() != 0 || bindingTestJSON(t, report)["name"] != "Owner" {
		t.Fatalf("unbind of a contested member = %+v", report.JSON())
	}
	if report := first("name", "Next"); report.ExitStatus() != 0 {
		t.Fatalf("name after unbind = %+v", report.JSON())
	}
}

func bindingCommandStore(t *testing.T) *storage.Storage {
	t.Helper()
	_, store := bindingCommandWorld(t)
	return store
}

func bindingCommandWorld(t *testing.T) (home.Root, *storage.Storage) {
	t.Helper()
	user := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(user, "go"))
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	return root, store
}

func bindingTestJSON(t *testing.T, report output.Report) map[string]any {
	t.Helper()
	encoded, err := json.Marshal(report.JSON())
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(fmt.Errorf("parse binding output: %w", err))
	}
	return decoded
}

// The alternate namespace remains untouched by both flavors.
func otherFlavorTMUXOption(name string) string {
	if flavor.NativeCompatible {
		return "@tmt-go." + name
	}
	return "@tmt." + name
}

func TestListHerePinsCallerSessionAndServerBeforeOpeningStorage(t *testing.T) {
	server := tmuxtest.Start(t)
	world := t.TempDir()
	t.Setenv("HOME", world)
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	if err := os.WriteFile(root.Config, []byte(`{"ui":{"paneBadge":"off"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(flavor.EnvHome, root.Dir)
	pane := strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))
	peer := strings.TrimSpace(server.Run("new-session", "-d", "-s", "separate", "-P", "-F", "#{pane_id}", "cat"))
	savedPane := strings.TrimSpace(server.Run("new-window", "-t", "separate:", "-P", "-F", "#{pane_id}", "cat"))
	pid := strings.TrimSpace(server.Run("display-message", "-p", "#{pid}"))

	app := systemApplication()
	claim := server.Socket + "," + pid + ",0"
	app.caller.lookup = func(key string) (string, bool) {
		switch key {
		case "TMUX":
			return claim, true
		case "TMUX_PANE":
			return pane, true
		}
		return "", false
	}
	run := func(status int, args ...string) string {
		t.Helper()
		var out, stderr bytes.Buffer
		if got := app.run(t.Context(), append(args, "--json"), &out, &stderr); got != status || stderr.Len() != 0 {
			t.Fatalf("%q exit %d, stdout=%q stderr=%q", args, got, &out, &stderr)
		}
		return out.String()
	}
	run(0, "add", pane, "Here")
	run(0, "add", peer, "Elsewhere")
	run(0, "add", savedPane, "SavedAway", "--save")
	var rows struct{ Identities []struct{ Name string } }
	if data := run(0, "ls", "--here"); json.Unmarshal([]byte(data), &rows) != nil ||
		len(rows.Identities) != 1 || rows.Identities[0].Name != "Here" {
		t.Fatalf("here list = %s", data)
	}

	// Listing the caller's session still reconciles other known endpoints.
	server.Run("kill-pane", "-t", savedPane)
	server.Run("kill-pane", "-t", peer)
	if data := run(0, "ls", "--here"); json.Unmarshal([]byte(data), &rows) != nil ||
		len(rows.Identities) != 1 || rows.Identities[0].Name != "Here" {
		t.Fatalf("reconciled here list = %s", data)
	}
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
		retired, err := tx.Identities().FindByCanonicalName("elsewhere")
		if err != nil {
			return err
		}
		saved, err := tx.Identities().FindByCanonicalName("savedaway")
		if err != nil {
			return err
		}
		if retired != nil || saved == nil || saved.Lifetime != core.LifetimeSaved {
			t.Fatalf("global reconciliation did not retire temporary and retain saved: %v, %v", retired, saved)
		}
		binding, err := tx.Bindings().FindByIdentity(saved.ID)
		if binding != nil {
			t.Fatalf("saved identity still points at the missing pane: %+v", binding)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}

	fresh := filepath.Join(world, "must-not-open")
	t.Setenv(flavor.EnvHome, fresh)
	actualPID, err := strconv.Atoi(pid)
	if err != nil {
		t.Fatal(err)
	}
	claim = server.Socket + "," + strconv.Itoa(actualPID+1) + ",0"
	if data := run(3, "ls", "--here"); !strings.Contains(data, "PANE_NOT_FOUND") {
		t.Fatalf("stale caller claim = %s", data)
	}
	if _, err := os.Stat(fresh); !os.IsNotExist(err) {
		t.Fatalf("unverified caller opened storage: %v", err)
	}
}

// Native list_presence (tmt-core binding/observation.rs:341-363) groups
// every recorded server and probes each once within the shared budget; an
// unavailable host answers Unknown itself (host/driver.rs Unavailable::probe,
// no external work), so its server reaches the probe too.
func TestListingMakesOneBoundedProbePerServer(t *testing.T) {
	unsupported := core.ServerEvidence{Host: "unsupported"}
	serverA := core.ServerEvidence{Host: "tmux", Socket: "/private/a", ID: "a", PID: 20, StartTime: "1"}
	serverB := core.ServerEvidence{Host: "tmux", Socket: "/private/b", ID: "b", PID: 21, StartTime: "2"}
	entries := []bindingEntry{
		{binding: &core.Binding{Server: serverA, PaneID: "%7"}},
		{binding: &core.Binding{Server: serverB, PaneID: "%2"}},
		{binding: &core.Binding{Server: serverB, PaneID: "%1"}},
		{binding: &core.Binding{Server: serverB, PaneID: "%1"}},
		{binding: &core.Binding{Server: unsupported, PaneID: "%1"}},
	}
	var called []core.ServerEvidence
	var sharedDeadline time.Time
	seen, err := observeListedBindings(t.Context(), entries, serverB.Socket, func(ctx context.Context, server core.ServerEvidence, panes []string) (core.EndpointProbe, error) {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 3*time.Second {
			t.Fatalf("unbounded pane probe: %v", deadline)
		}
		wantPanes := map[core.ServerEvidence][]string{serverB: {"%1", "%2"}, unsupported: {"%1"}, serverA: {"%7"}}[server]
		if len(called) == 0 {
			sharedDeadline = deadline
		}
		if deadline != sharedDeadline || !slices.Equal(panes, wantPanes) {
			t.Fatalf("probe %v: deadline %v, panes %v", server, deadline, panes)
		}
		called = append(called, server)
		if server == unsupported {
			return core.EndpointProbe{}, nil
		}
		return core.EndpointProbe{State: core.EndpointProbeLive, Server: server}, nil
	})
	if err != nil || len(seen) != 3 || seen[unsupported].State != core.EndpointProbeUnknown ||
		!slices.Equal(called, []core.ServerEvidence{serverB, unsupported, serverA}) {
		t.Fatalf("observed %v, called %v, error %v", seen, called, err)
	}
}

type listingTestTx struct {
	ports.StoreTx
	identities ports.IdentityRepo
	bindings   ports.BindingRepo
}

func (tx listingTestTx) Identities() ports.IdentityRepo { return tx.identities }
func (tx listingTestTx) Bindings() ports.BindingRepo    { return tx.bindings }

type listingTestIdentities struct {
	identityRepoFake
	retire func(core.Identity, *core.Binding, bool, uint64) (bool, error)
}

func (repo listingTestIdentities) Retire(identity core.Identity, binding *core.Binding, remove bool, now uint64) (bool, error) {
	return repo.retire(identity, binding, remove, now)
}

type listingTestBindings struct {
	callerBindingRepo
	write func(string, core.Binding, uint64) (bool, error)
}

func (repo listingTestBindings) Touch(binding core.Binding, now uint64) (bool, error) {
	return repo.write("touch", binding, now)
}
func (repo listingTestBindings) Detach(binding core.Binding, now uint64) (bool, error) {
	return repo.write("detach", binding, now)
}

func TestListingReconcilesOnlyExactBindingEvidence(t *testing.T) {
	const now = 12345
	server := core.ServerEvidence{Host: "tmux", ID: "server", Socket: "/private/server", PID: 3, StartTime: "1"}
	for _, tc := range []struct {
		name                     string
		probe                    core.EndpointProbeState
		lifetime                 core.Lifetime
		replace, marker, refuses bool
		action                   string
		state                    core.BindingEvidence
	}{
		{name: "active touch", probe: core.EndpointProbeLive, marker: true, action: "touch", state: core.BindingActive},
		{name: "temporary lost", probe: core.EndpointProbeDead, lifetime: core.LifetimeTemporary, action: "retire"},
		{name: "saved lost", probe: core.EndpointProbeDead, lifetime: core.LifetimeSaved, action: "detach", state: core.BindingEndpointLost},
		{name: "temporary marker mismatch", probe: core.EndpointProbeLive, lifetime: core.LifetimeTemporary, state: core.BindingMarkerMismatch},
		{name: "replacement survives dead observation", probe: core.EndpointProbeDead, replace: true},
		{name: "replacement with own active marker", probe: core.EndpointProbeLive, replace: true, marker: true, action: "touch", state: core.BindingActive},
		{name: "reservation refusal preserves row", probe: core.EndpointProbeDead, lifetime: core.LifetimeSaved, refuses: true, action: "detach"},
		{name: "unknown preserves row", probe: core.EndpointProbeUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			member := core.Identity{ID: "member", Name: "Worker", CanonicalName: "worker", Lifetime: tc.lifetime}
			previous := core.Binding{ID: "old", IdentityID: member.ID, Server: server, PaneID: "%1", PanePID: 4}
			current := previous
			if tc.replace {
				current.ID = "new"
			}
			observation := core.PaneObservation{ID: current.PaneID, PID: current.PanePID}
			if tc.marker {
				observation.Marker = &core.BindingMarker{Name: member.Name, CanonicalName: member.CanonicalName, IdentityID: member.ID,
					BindingID: current.ID, ServerID: server.ID, PanePID: current.PanePID}
			}
			var actions []string
			write := func(action string, binding core.Binding, at uint64) (bool, error) {
				if binding != current || at != now {
					t.Fatalf("%s used wrong binding or time: %+v, %d", action, binding, at)
				}
				actions = append(actions, action)
				return !tc.refuses, nil
			}
			tx := listingTestTx{
				identities: listingTestIdentities{identityRepoFake: identityRepoFake{byID: map[core.IdentityID]*core.Identity{member.ID: &member}},
					retire: func(identity core.Identity, binding *core.Binding, remove bool, at uint64) (bool, error) {
						if identity != member || binding == nil || remove {
							t.Fatalf("reconciliation retirement changed identity or removed retained content: %+v", identity)
						}
						return write("retire", *binding, at)
					}},
				bindings: listingTestBindings{callerBindingRepo: callerBindingRepo{row: current}, write: write},
			}
			prior := bindingEntry{identity: &member, binding: &previous}
			probe := core.EndpointProbe{State: tc.probe, Server: server, Panes: []core.PaneObservation{observation}}
			snapshot, err := listBoardSnapshot.listedBinding(tx, prior, bindingEntry{identity: &member, binding: &current}, probe, now)
			if err != nil || len(actions) != 0 || (snapshot.entry.identity == nil) != (tc.action == "retire") ||
				(snapshot.entry.binding == nil) != (tc.action == "retire" || tc.action == "detach") ||
				(snapshot.state == core.BindingActive) != (tc.action == "touch") {
				t.Fatalf("board snapshot %+v, writes %v, error %v", snapshot, actions, err)
			}
			row, err := reconcileListedBinding(tx, prior, probe, now, listWithSupport)
			var expected []string
			if tc.action != "" {
				expected = []string{tc.action}
			}
			if err != nil || row.state != tc.state || !slices.Equal(actions, expected) {
				t.Fatalf("row %+v, writes %v, error %v", row, actions, err)
			}
			if (row.entry.identity == nil) != (tc.action == "retire") ||
				(row.entry.binding == nil) != (tc.action == "retire" || tc.action == "detach" && !tc.refuses) {
				t.Fatalf("unexpected reconciled identity/binding: %+v", row.entry)
			}
		})
	}
}

// Native binding_command/presentation/list_tests.rs pairs hue with the
// running driver. Remembered usage alone must not color an ended row.
func TestListingPublishesOnlyTheRunningDriverHue(t *testing.T) {
	for _, tc := range []struct {
		name    string
		running *core.DriverName
		hue     string
	}{
		{"codex", new(core.DriverCodex), "green"},
		{"claude", new(core.DriverClaude), "amber"},
		{"agy", new(core.DriverAgy), "cyan"},
		{"neutral", new(core.DriverName("pi")), "neutral"},
		{"unknown", new(core.DriverName("external")), ""},
		{"ended", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := bindingPresence{identity: &core.Identity{}, runningDriver: tc.running}
			if tc.running == nil {
				row.driver = new("codex")
				row.resume = &bindingResumeDocument{Driver: core.DriverCodex, Session: "saved", Usage: &bindingRuntimeUsage{Tokens: 16, ObservedAtMs: 20}}
			}
			data, err := output.Marshal(bindingListReport{rows: []bindingPresence{row}}.JSON())
			if err != nil {
				t.Fatal(err)
			}
			var doc struct {
				Identities []map[string]any `json:"identities"`
			}
			if err := json.Unmarshal(data, &doc); err != nil || len(doc.Identities) != 1 {
				t.Fatalf("listing: %s (%v)", data, err)
			}
			got := doc.Identities[0]
			if driver, ok := got["runningDriver"]; ok != (tc.running != nil) || ok && driver != string(*tc.running) {
				t.Fatalf("runningDriver: %s", data)
			}
			if hue, ok := got["hue"]; ok != (tc.hue != "") || ok && hue != tc.hue {
				t.Fatalf("hue: %s", data)
			}
		})
	}
}

func TestListingProjectsOnlyCurrentRuntimeActivity(t *testing.T) {
	const session = "remembered-session"
	key := core.ProcessIncarnation{PID: 43, StartIdentity: "recorded-start"}
	remembered := session
	model := "first-model"
	binding := core.Binding{Session: core.BindingSessionState{RuntimeState: "running", Runtime: &key, ProviderSessionID: &remembered}}
	display := core.RuntimeDisplay{Driver: core.DriverClaude, Mode: "independent", Session: session, StartingModel: &model,
		ObservedModel: &core.RuntimeObservedModel{Model: "last-model", ObservedAtMs: 10},
		Usage:         &core.RuntimeUsage{Tokens: 16, ObservedAtMs: 20},
		Activity:      &core.RuntimeActivity{Session: session, Runtime: key, Phase: core.DigestPhaseWorking, SinceMs: 22, LastActivityMs: 23}}
	for _, tc := range []struct {
		name, marker                        string
		runtime                             runtime.State
		sessionMismatch, pidReused, offline bool
		last, since                         uint64
	}{
		{name: "live exact", marker: "working", runtime: runtime.Alive, last: 23, since: 22},
		{name: "runtime unknown", marker: "unknown", last: 23},
		{name: "runtime ended", marker: "ended", runtime: runtime.Gone, last: 23},
		{name: "runtime suspended", marker: "paused", runtime: runtime.Suspended, last: 23},
		{name: "reused pid has no activity", marker: "unknown", runtime: runtime.Alive, pidReused: true},
		{name: "other session has no activity", marker: "unknown", runtime: runtime.Alive, sessionMismatch: true},
		{name: "offline keeps resume only", marker: "unknown", offline: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			active := binding
			if tc.sessionMismatch {
				other := "other-session"
				active.Session.ProviderSessionID = &other
			}
			if tc.pidReused {
				replacement := key
				replacement.StartIdentity = "replacement-start"
				active.Session.Runtime = &replacement
			}
			row := bindingPresence{binding: &active, presence: "active", pane: &bindingPaneDocument{ID: "%5"}}
			if tc.offline {
				row.presence, row.pane = "offline", nil
			}
			got := projectBindingRuntime(row, &display, tc.runtime)
			activity := got.session.Activity
			if waitingForProviderEvent(got) != (tc.marker == "unknown" && !tc.offline) {
				t.Fatalf("incorrect learning reason for %s", tc.name)
			}
			if activity.State != tc.marker || !listingTimestamp(activity.LastActivityMs, tc.last) ||
				!listingTimestamp(activity.SinceMs, tc.since) || len(activity.Providers) != 0 {
				t.Fatalf("activity = %+v", activity)
			}
			if got.resume.Session != session || got.resume.Model == nil || *got.resume.Model != model ||
				got.resume.ObservedModel.Model != "last-model" || got.resume.Usage.Tokens != 16 || got.resume.Consumption != nil {
				t.Fatalf("resume = %+v", got.resume)
			}
			if tc.offline && (got.address == nil || *got.address != "claude:"+session || got.runningDriver != nil) {
				t.Fatalf("offline address %v, running driver %v", got.address, got.runningDriver)
			}
		})
	}
}

func TestListingAndIdentityShowReadTheSameLearningDiagnostic(t *testing.T) {
	server := tmuxtest.Start(t)
	pane := strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))
	pid := strings.TrimSpace(server.Run("display-message", "-p", "#{pid}"))
	root, store := bindingCommandWorld(t)
	binder := newBindingCLI(store, func(key string) (string, bool) {
		value, ok := map[string]string{"TMUX": server.Socket + "," + pid + ",0", "TMUX_PANE": pane}[key]
		return value, ok
	})
	binder.root = root
	run := func(args ...string) output.Report {
		t.Helper()
		inv, failed := parse(args)
		if failed != nil {
			t.Fatal(failed)
		}
		report := binder.run(t.Context(), inv)
		if report.ExitStatus() != 0 {
			t.Fatalf("%v: %+v", args, report.JSON())
		}
		return report
	}
	run("add", pane, "Worker", "--save", "--json")
	now := uint64(wallClock{}.NowMs())
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		entry, err := readBindingEntry(tx, "Worker", core.HostTargets{})
		if err != nil {
			return err
		}
		created, err := tx.Bindings().CreateLaunchIntent(ports.LaunchIntent{
			Expected: *entry.binding, Owner: core.ProcessIncarnation{PID: 123, StartIdentity: "fixture-owner"},
			Driver: core.DriverClaude, CreatedAtMs: now, ExpiresAtMs: now + 30_000,
		})
		if err == nil && !created {
			return fmt.Errorf("could not seed launch observation")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	name := "Worker"
	app := application{store: store}
	shown := app.showIdentity(t.Context(), identitySelection{explicit: &name}, core.HostTargets{})
	named := run("ls", "Worker", "--json")
	listed := run("ls", "--json")
	for _, doc := range []map[string]any{
		bindingTestJSON(t, shown), bindingTestJSON(t, named),
		bindingTestJSON(t, listed)["identities"].([]any)[0].(map[string]any),
	} {
		session := doc["session"].(map[string]any)
		learning := session["learning"].(map[string]any)
		if session["unbound"] != true || learning["step"] != "input" || learning["reason"] != "not_admitted" ||
			!strings.Contains(learning["nextStep"].(string), "Install with: "+flavor.Binary+" setup claude") {
			t.Fatalf("unexpected session diagnostic: %+v", doc)
		}
		if _, exists := learning["detail"]; exists {
			t.Fatalf("empty diagnostic detail was serialized: %+v", doc)
		}
	}
	var rendered bytes.Buffer
	if err := listed.Human(&rendered); err != nil || !strings.Contains(rendered.String(), "The provider session for 'Worker' was not recorded") {
		t.Fatalf("learning warning: %q, %v", &rendered, err)
	}
}

func TestBindingLearningShowsOnlyAdmittedStopDiagnostics(t *testing.T) {
	identity := core.Identity{ID: "5a68ffbd-a9d3-4000-8872-b07f0ea27c7b", Name: "Worker"}
	for _, test := range []struct{ detail, hint string }{
		{"digest_empty:no_items", ""},
		{"refused:lifecycle:SessionStart", ""},
		{learningNoAdmittedStart, "Check the provider's start/stop hook ordering."},
		{"digest_stop:channel_unavailable", "Nothing to do now; the next turn end tries the Digest again."},
	} {
		got := projectBindingLearning(&core.SessionLearningDisplay{
			Driver: core.DriverClaude, Status: "admitted", Step: "storage", Reason: "worker_error", Detail: &test.detail,
		}, identity, nil)
		if test.hint == "" {
			if got != nil {
				t.Fatalf("ordinary admitted diagnostic was rendered: %+v", got)
			}
			continue
		}
		if got == nil || got.unbound || got.NextStep != test.hint {
			t.Fatalf("admitted Stop diagnostic: %+v", got)
		}
	}
	diagnostic := &core.SessionLearningDisplay{Driver: core.DriverClaude, Status: "settled", Step: "storage", Reason: "launch_ended"}
	got := projectBindingLearning(diagnostic, identity, &core.RuntimeDisplay{Driver: core.DriverClaude})
	if got == nil || !got.unbound || got.NextStep != "Exit the agent in its pane, then run: "+flavor.Binary+" resume -- "+string(identity.ID) {
		t.Fatalf("remembered recovery is not pinned to the identity UUID: %+v", got)
	}
}

func TestListingDriverSupportUsesRememberedThenPreferredThenExactActiveExecutable(t *testing.T) {
	for _, tc := range []struct {
		remembered, preferred string
		presence, command     string
		want                  string
	}{
		{remembered: "claude", preferred: "gemini", want: "full"},
		{preferred: "codex", presence: "offline", want: "full"},
		{preferred: "gemini", presence: "offline", want: "basic"},
		{preferred: "unregistered", presence: "active", command: "gemini"},
		{remembered: "unregistered", preferred: "codex", presence: "active", command: "gemini"},
		{presence: "active", command: "gemini", want: "basic"},
		{presence: "active", command: "pi", want: "full"},
		{presence: "active", command: "agy", want: "full"},
		{presence: "active", command: "opencode", want: "basic"},
		{presence: "active", command: "claude", want: "full"},
		{presence: "active", command: "/opt/bin/muse", want: "basic"},
		{presence: "active", command: "cursor-agent", want: "basic"},
		{presence: "active", command: "pi-calc"},
		{presence: "active", command: "/opt/bin/muse/"},
		{presence: "active", command: "node"},
		{presence: "active", command: "zsh"},
		{presence: "active", command: "2.1.283"},
		{presence: "offline", command: "gemini"},
		{presence: "unknown", command: "gemini"},
	} {
		var remembered *core.RuntimeDisplay
		if tc.remembered != "" {
			remembered = &core.RuntimeDisplay{Driver: core.DriverName(tc.remembered)}
		}
		var preferred *core.DriverName
		if tc.preferred != "" {
			preferred = new(core.DriverName(tc.preferred))
		}
		row := bindingPresence{presence: tc.presence, pane: &bindingPaneDocument{Command: tc.command}}
		if got := listingDriverSupport(row, remembered, preferred); got != tc.want {
			t.Errorf("support for %+v = %q", tc, got)
		}
	}
}

func TestListingDriverSupportJSONAndBasicNote(t *testing.T) {
	const now uint64 = 100
	makeRow := func(name, command, support string) bindingPresence {
		row := bindingPresence{
			identity: &core.Identity{Name: core.Name(name), Lifetime: core.LifetimeSaved},
			presence: "offline", driverSupport: support,
		}
		if command != "" {
			row.presence, row.pane = "active", &bindingPaneDocument{Command: command}
		}
		return row
	}
	rows := []bindingPresence{
		makeRow("basic-agent", "gemini", "basic"),
		makeRow("full-agent", "claude", "full"),
		makeRow("shell-agent", "sh", "basic"),
		makeRow("stale-agent", "gemini", "basic"),
		makeRow("offline-agent", "", "basic"),
		makeRow("unknown-agent", "node", ""),
	}
	rows[3].resume = &bindingResumeDocument{StaleAtMs: new(now)}
	report := bindingListReport{rows: rows}
	var out bytes.Buffer
	if err := report.Human(&out); err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(out.String(), "\n") {
		if strings.HasSuffix(line, "basic") != strings.Contains(line, "basic-agent") {
			t.Fatalf("basic note displaced another row action: %q", &out)
		}
	}
	for _, want := range []string{"basic-agent", "shell", "stale", "offline: offline-agent"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in %q", want, &out)
		}
	}
	encoded, err := json.Marshal(report.JSON())
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct{ Identities []map[string]any }
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	for index, row := range rows {
		actual, present := decoded.Identities[index]["driverSupport"]
		if present != (row.driverSupport != "") || present && actual != row.driverSupport {
			t.Fatalf("driverSupport row %d: %v", index, decoded.Identities[index])
		}
	}
}

func listingTimestamp(observed *uint64, expected uint64) bool {
	if expected == 0 {
		return observed == nil
	}
	return observed != nil && *observed == expected
}

// Force the exit-to-rm interleaving of #7662. The process probe is after
// rm's read and before its write, exactly where the launcher can settle.
func TestRemoveAfterShellExitRacesEndLaunch(t *testing.T) {
	for _, next := range []string{"none", "running", "ended"} {
		t.Run(next, func(t *testing.T) {
			ctx := t.Context()
			server := tmuxtest.Start(t)
			pane := strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))
			pid := strings.TrimSpace(server.Run("display-message", "-p", "#{pid}"))
			root, store := bindingCommandWorld(t)
			cli := newBindingCLI(store, func(k string) (string, bool) {
				v, ok := map[string]string{"TMUX": server.Socket + "," + pid + ",0", "TMUX_PANE": pane}[k]
				return v, ok
			})
			cli.root = root
			add, failure := parse([]string{"add", pane, "Worker"})
			if failure != nil {
				t.Fatal(failure)
			}
			if report := cli.run(ctx, add); report.ExitStatus() != 0 {
				t.Fatal(report.JSON())
			}
			marker := func() string { return server.Run("show-options", "-pqv", "-t", pane, tmux.AgentOption) }
			original := marker()
			if original == "" {
				t.Fatal("missing initial marker")
			}
			read := func() *core.Binding {
				t.Helper()
				entry, err := cli.findEntry(ctx, "Worker")
				if err != nil || entry.binding == nil {
					t.Fatalf("missing Worker: %v", err)
				}
				return entry.binding
			}
			owner := core.ProcessIncarnation{PID: 50, StartIdentity: "ps-v1:Sat Jan 1 00:00:00 2000"}
			launch := func(start string) *core.Binding {
				t.Helper()
				expected := read()
				var admitted *core.Binding
				err := store.Write(ctx, func(tx ports.StoreTx) error {
					var err error
					admitted, err = tx.Bindings().AdmitPlainLaunch(ports.PlainAdmission{
						Expected: *expected, Owner: owner, Runtime: core.ProcessIncarnation{PID: 51, StartIdentity: start},
						PlainProgram: new("sh"), Outcome: ports.PlainRunning, ObservedAtMs: cli.now(),
					})
					return err
				})
				if err != nil || admitted == nil {
					t.Fatalf("admission: %v", err)
				}
				return admitted
			}
			first := launch("ps-v1:Sat Jan 1 00:00:01 2000")
			var replacement *core.Binding
			probed := false
			cli.process = func(ctx context.Context, pid int) (runtime.Observation, error) {
				if probed || pid != 51 {
					t.Fatalf("unexpected probe %d", pid)
				}
				probed = true
				if err := settleForeground(ctx, store, *first, ""); err != nil {
					t.Fatal(err)
				}
				if read().Session.RuntimeState != "ended" {
					t.Fatal("missing launch settlement")
				}
				if next != "none" {
					// Same binding, owner and PID, different child incarnation.
					replacement = launch("ps-v1:Sat Jan 1 00:00:02 2000")
					if next == "ended" {
						if err := settleForeground(ctx, store, *replacement, ""); err != nil {
							t.Fatal(err)
						}
						replacement = read()
						if replacement.Session.RuntimeState != "ended" {
							t.Fatal("replacement did not settle")
						}
					}
				}
				return runtime.Observation{State: runtime.Gone}, nil
			}
			report := cli.remove(ctx, "Worker", true)
			if !probed {
				t.Fatal("rm skipped exit proof")
			}
			if replacement != nil {
				failure, ok := report.(*output.Failure)
				if !ok || failure.Code != "IDENTITY_CONFLICT" || report.ExitStatus() != 5 || !reflect.DeepEqual(read(), replacement) || marker() != original {
					t.Fatalf("rm changed the replacement or failed to refuse: %+v", report.JSON())
				}
				return
			}
			if report.ExitStatus() != 0 || marker() != "" {
				t.Fatalf("rm failed to clear exited member: %+v", report.JSON())
			}
			if err := store.Read(ctx, func(tx ports.StoreTx) error {
				_, retired, err := tx.Identities().FindHistoricalIdentity(first.IdentityID)
				if err != nil || !retired {
					return fmt.Errorf("identity not retired: %v", err)
				}
				left, err := tx.Bindings().FindByIdentity(first.IdentityID)
				if left != nil {
					return fmt.Errorf("binding survived: %+v", left)
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
