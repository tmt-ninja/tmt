package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/providerconfig"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestRunBindsAndPreparesProviderBeforeForegroundLaunch(t *testing.T) {
	server := tmuxtest.Start(t)
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state")).Dir
	t.Setenv(flavor.EnvHome, root)
	provider := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(provider, []byte("#!/bin/sh\nexit 99\n"), 0700); err != nil {
		t.Fatal(err)
	}
	pane := strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))
	pid := strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{pid}"))
	const nativeMarker = "native marker must survive"
	server.Run("set-option", "-p", "-t", pane, otherFlavorTMUXOption("agent"), nativeMarker)
	app := systemApplication()
	app.caller.lookup = func(key string) (string, bool) {
		switch key {
		case "TMUX":
			return server.Socket + "," + pid + ",0", true
		case "TMUX_PANE":
			return pane, true
		}
		return "", false
	}
	var launched bool
	app.launch = func(ctx context.Context, found home.Root, store ports.Store, entry bindingEntry, plan runPlan, _, _ io.Writer) int {
		launched = true
		if found.Dir != root || entry.identity.Name != "Worker" || entry.identity.Lifetime != core.LifetimeSaved ||
			entry.binding.PaneID != pane || entry.binding.Server.Socket != server.Socket || plan.provider != "codex" ||
			plan.channelChoice == nil || *plan.channelChoice || plan.command.Path != provider || !strings.Contains(strings.Join(plan.command.Args, " "), "--model provider-owned") {
			t.Fatalf("foreground launch received %+v, %+v, %+v", found, entry, plan)
		}
		if err := store.Read(ctx, func(tx ports.StoreTx) error {
			binding, err := tx.Bindings().FindByIdentity(entry.identity.ID)
			if err == nil && (binding == nil || binding.ID != entry.binding.ID) {
				return errors.New("foreground launch did not receive a committed binding")
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if native := server.Run("show-options", "-p", "-v", "-t", pane, otherFlavorTMUXOption("agent")); native != nativeMarker+"\n" {
			t.Fatalf("native pane marker changed: %q", native)
		}
		return 7
	}
	var stdout, stderr bytes.Buffer
	if status := app.run(t.Context(), []string{"run", "--save", "Worker", provider, "--model", "provider-owned"}, &stdout, &stderr); status != 7 ||
		!launched || stderr.Len() != 0 {
		t.Fatalf("run exit=%d launched=%t stdout=%q stderr=%q", status, launched, &stdout, &stderr)
	}
}

// Native run_command/run.rs refreshes the bound workspace before the child
// starts and ignores capture failures.
func TestRunRefreshesBoundWorkspaceBeforeForeground(t *testing.T) {
	server := tmuxtest.Start(t)
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	t.Setenv(flavor.EnvHome, root.Dir)
	pane := strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))
	pid := strings.TrimSpace(server.Run("display-message", "-p", "#{pid}"))
	t.Setenv("TMUX", server.Socket+","+pid+",0")
	t.Setenv("TMUX_PANE", pane)
	dir := filepath.Join(root.Dir, "workspace", fmt.Sprintf("%x", sha256.Sum256([]byte(server.Socket))))
	latest := filepath.Join(dir, "latest.json")
	provider := filepath.Join(world, "gemini")
	if err := os.WriteFile(provider, []byte("#!/bin/sh\n[ -s \"$1\" ] || exit 32\nexit 31\n"), 0700); err != nil {
		t.Fatal(err)
	}
	app := systemApplication()
	run := func(name string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if status := app.run(t.Context(), []string{"run", "--save", name, provider, latest}, &stdout, &stderr); status != 31 {
			t.Fatalf("exit=%d stdout=%q stderr=%q", status, &stdout, &stderr)
		}
	}
	run("Worker")
	prior, err := os.ReadFile(latest)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := workspace.DecodeSnapshot(prior)
	if err != nil || snapshot.Server.Socket != server.Socket || len(snapshot.Panes) != 1 ||
		snapshot.Panes[0].ID != pane || snapshot.Panes[0].Identity == nil || snapshot.Panes[0].Identity.Name != "Worker" {
		t.Fatalf("pre-launch capture = %+v (%v)", snapshot, err)
	}
	index := filepath.Join(dir, "generations.json")
	const damaged = "damaged index"
	if err := os.WriteFile(index, []byte(damaged), 0600); err != nil {
		t.Fatal(err)
	}
	otherPane := strings.TrimSpace(server.Run("new-window", "-d", "-t", "=t:", "-P", "-F", "#{pane_id}"))
	t.Setenv("TMUX_PANE", otherPane)
	run("Reviewer")
	if kept, err := filepath.Glob(index + ".damaged-*"); err != nil || len(kept) != 1 {
		t.Fatalf("the damaged index was not kept: %q (%v)", kept, err)
	}
	data, err := os.ReadFile(latest)
	if err != nil {
		t.Fatal(err)
	}
	if next, err := workspace.DecodeSnapshot(data); err != nil || len(next.Panes) != 2 {
		t.Fatalf("a damaged index stopped the capture: %+v (%v)", next, err)
	}
}

// Native's default lifecycle retains the exact started child even when an
// explicitly selected Claude launcher runs under an interpreter process name.
func TestFreshPlainClaudeAdmitsOwnedInterpreterChild(t *testing.T) {
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	binary := filepath.Join(world, flavor.Binary)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	buildPrivateFixture(t, ctx, binary, "../../cmd/tmt")
	server := tmuxtest.Start(t)
	server.Run("set-option", "-gw", "pane-border-status", "off")
	owner := filepath.Join(world, "child-pid")
	provider := filepath.Join(world, "claude")
	body := "#!/bin/sh\nprintf '%s\n' \"$$\" > " + core.CommandWord(owner) + "\nIFS= read -r ready\n"
	if err := os.WriteFile(provider, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	statusPath := filepath.Join(world, "status")
	diagnostics := filepath.Join(world, "diagnostics")
	script := core.CommandWord(binary) + " run --save Worker " + core.CommandWord(provider) +
		" 2>" + core.CommandWord(diagnostics) + `; printf '%s\n' "$?" > ` + core.CommandWord(statusPath) + "; IFS= read -r ignored"
	env := append(tmuxtest.GuardEnv(), "HOME="+world, "XDG_CONFIG_HOME="+filepath.Join(world, "config"),
		flavor.EnvHome+"="+root.Dir, "PATH="+clitest.ToolPath)
	options := append([]string{"new-window", "-d", "-t", "=t:", "-P", "-F", "#{pane_id}"}, clitest.PaneEnvironment(t, env)...)
	pane := strings.TrimSpace(server.Run(append(options, "-e", "TMT_SAMPLE_DEBUG=1", "/bin/sh -c "+core.CommandWord(script))...))
	waitForPrivateFake(t, t.Context(), func() (bool, error) {
		if status, err := os.ReadFile(statusPath); err == nil && len(status) != 0 {
			output, _ := os.ReadFile(diagnostics)
			t.Fatalf("plain foreground exited before admission: %q %s", status, output)
		}
		data, err := os.ReadFile(owner)
		if os.IsNotExist(err) || err == nil && len(data) == 0 {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		pid, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
		if err != nil {
			return false, err
		}
		var admitted bool
		err = store.Read(t.Context(), func(tx ports.StoreTx) error {
			entry, err := readBindingEntry(tx, "Worker", core.HostTargets{})
			if err == nil && entry.binding != nil {
				session := entry.binding.Session
				admitted = session.RuntimeState == "running" && session.Runtime != nil && session.Runtime.PID == pid
			}
			return err
		})
		return admitted, err
	})
	readBadge := func() string {
		return strings.TrimSuffix(server.Run("show-options", "-p", "-qv", "-t", pane, tmux.BadgeOption), "\n")
	}
	waitForPrivateFake(t, ctx, func() (bool, error) {
		return readBadge() == "#[push-default]#[fg=green]●#[default]#[pop-default] Worker (tmt)", nil
	})
	// The real wrapper must launch its supervised sampler while the exact
	// fake child is still waiting. Without a provider session it skips.
	sampleCtx, stopSamplingCheck := context.WithTimeout(ctx, 8500*time.Millisecond)
	defer stopSamplingCheck()
	samplePoll := time.NewTicker(25 * time.Millisecond)
	defer samplePoll.Stop()
	for {
		data, err := os.ReadFile(diagnostics)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte("tmt: sampler skipped\n")) {
			if !bytes.Contains(data, []byte("tmt: sampler wait admitted\n")) ||
				!bytes.Contains(data, []byte("tmt: sampler tick at ")) {
				t.Fatalf("sampler diagnostics missing admission or tick: %s", data)
			}
			break
		}
		select {
		case <-sampleCtx.Done():
			t.Fatalf("admitted foreground did not run its sampler: %s", data)
		case <-samplePoll.C:
		}
	}
	if _, err := os.Stat(statusPath); !os.IsNotExist(err) {
		t.Fatalf("foreground completed before the sampler tick: %v", err)
	}
	server.Run("send-keys", "-t", pane, "Enter")
	waitForPrivateFake(t, ctx, func() (bool, error) {
		status, err := os.ReadFile(statusPath)
		if os.IsNotExist(err) || err == nil && len(status) == 0 {
			return false, nil
		}
		if err == nil && string(status) != "0\n" {
			output, _ := os.ReadFile(diagnostics)
			t.Fatalf("plain foreground exit: %q %s", status, output)
		}
		return err == nil, err
	})
	if badge := readBadge(); badge != "#[push-default]#[dim]○ Worker (tmt)#[default]#[pop-default]" {
		t.Fatalf("ended badge = %q", badge)
	}
	data, err := os.ReadFile(diagnostics)
	if err != nil {
		t.Fatal(err)
	}
	hint := "hint: pane borders are off; enable them with tmux -S '" + server.Socket + "' set-option -w -t " + pane + " pane-border-status top\n"
	if strings.Count(string(data), hint) != 1 {
		t.Fatalf("launch diagnostics = %q, want one %q", data, hint)
	}
}

type foregroundEndFixture struct {
	ports.Store
	ports.StoreTx
	ports.BindingRepo
	current    core.Binding
	ends       []ports.LaunchEnd
	admissions []ports.LaunchAdmission
}

func (f *foregroundEndFixture) Write(_ context.Context, fn func(ports.StoreTx) error) error {
	return fn(f)
}
func (f *foregroundEndFixture) Bindings() ports.BindingRepo { return f }
func (f *foregroundEndFixture) FindByIdentity(id core.IdentityID) (*core.Binding, error) {
	if f.current.IdentityID != id {
		return nil, nil
	}
	return &f.current, nil
}
func (f *foregroundEndFixture) EndLaunch(end ports.LaunchEnd) (bool, error) {
	f.ends = append(f.ends, end)
	return reflect.DeepEqual(end.Expected, f.current), nil
}

func (f *foregroundEndFixture) AdmitLaunch(admission ports.LaunchAdmission) (*core.Binding, error) {
	f.admissions = append(f.admissions, admission)
	return &f.current, nil
}

func TestFreshExitPassesOnlyTheReapedDirectIncarnation(t *testing.T) {
	store := &foregroundEndFixture{}
	intent := hookLaunchIntent{Driver: core.DriverClaude}
	owned := core.ProcessIncarnation{PID: 121, StartIdentity: "owned-start"}
	for _, pid := range []int{0, 120, 121} {
		if err := settleFreshReapedLaunch(t.Context(), store, intent, owned, pid); err != nil {
			t.Fatal(err)
		}
	}
	if len(store.admissions) != 1 {
		t.Fatalf("recorded %d exit admissions, want only the exact child", len(store.admissions))
	}
	got := store.admissions[0]
	if got.Observed != ports.LaunchExited || got.Channel == nil || *got.Channel || got.LeaseSession != "" ||
		got.Runtime != owned || !reflect.DeepEqual(got.Intent, intent) {
		t.Fatalf("unexpected reaped child admission: %+v", got)
	}
}

// admit_foreground's Stopped arm (admission.rs:172-186): only the exact
// owned child observed stopped is admitted, as Stopped with the launch's
// channel choice; a live, gone, zombie or other child admits nothing here.
func TestStoppedObservationAdmitsOnlyTheExactStoppedChild(t *testing.T) {
	store := &foregroundEndFixture{}
	intent := hookLaunchIntent{Driver: core.DriverCodex}
	child := runtime.Incarnation{PID: 121, Start: "ps-v1:Sat Jan 1 00:00:00 2000"}
	choice := new(false)
	for _, tc := range []struct {
		state runtime.State
		pid   int
	}{
		{runtime.Alive, 121}, {runtime.Gone, 121}, {runtime.UnreapedZombie, 121},
		{runtime.Suspended, 120}, {runtime.Suspended, 121},
	} {
		admitStoppedChild(t.Context(), store, intent, runtime.Observation{State: tc.state, Incarnation: child}, tc.pid, choice)
	}
	if len(store.admissions) != 1 {
		t.Fatalf("recorded %d stopped admissions, want only the exact stopped child", len(store.admissions))
	}
	got := store.admissions[0]
	want := core.ProcessIncarnation{PID: 121, StartIdentity: child.Start}
	if got.Observed != ports.LaunchStopped || got.Runtime != want || got.Channel != choice ||
		got.LeaseSession != "" || !reflect.DeepEqual(got.Intent, intent) {
		t.Fatalf("unexpected stopped child admission: %+v", got)
	}
}

func TestForegroundExitRefreshesOnlyExactLateAdmission(t *testing.T) {
	owner := core.ProcessIncarnation{PID: 120, StartIdentity: "owner"}
	runtime := core.ProcessIncarnation{PID: 121, StartIdentity: "runtime"}
	original := core.Binding{ID: "binding", IdentityID: "member", PaneID: "%1",
		Session: core.BindingSessionState{RuntimeState: "running", LaunchOwner: &owner, Runtime: &runtime}}
	session, transition := "late-session", "started"
	for _, test := range []struct {
		name   string
		change func(*core.Binding)
		match  bool
	}{
		{"exact late session", func(*core.Binding) {}, true},
		{"exact late resume", func(b *core.Binding) { resumed := "resumed"; b.Session.LastTransition = &resumed }, true},
		{"different binding", func(b *core.Binding) { b.ID = "replacement" }, false},
		{"different pane", func(b *core.Binding) { b.PaneID = "%2" }, false},
		{"same PID reused", func(b *core.Binding) {
			b.Session.Runtime = &core.ProcessIncarnation{PID: runtime.PID, StartIdentity: "new-runtime"}
		}, false},
		{"different owner", func(b *core.Binding) {
			b.Session.LaunchOwner = &core.ProcessIncarnation{PID: owner.PID, StartIdentity: "new-owner"}
		}, false},
		{"different transition", func(b *core.Binding) { ended := "ended"; b.Session.LastTransition = &ended }, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			current := original
			current.Session.ProviderSessionID, current.Session.LastTransition = &session, &transition
			test.change(&current)
			store := &foregroundEndFixture{current: current}
			if replaced, err := recordForegroundExit(t.Context(), store, original, core.DriverClaude); err != nil || replaced == test.match {
				t.Fatalf("replaced=%v error=%v", replaced, err)
			}
			expected := original
			if test.match {
				expected = current
			}
			if len(store.ends) != 1 || !reflect.DeepEqual(store.ends[0].Expected, expected) ||
				store.ends[0].Owner != owner || store.ends[0].Runtime != runtime {
				t.Fatalf("end launch = %+v, want exact owner/runtime and %+v", store.ends, expected)
			}
		})
	}
}

func TestReapedLauncherSettlesOnlyAGoneForeground(t *testing.T) {
	const launcherPID = 320
	const start = "ps-v1:Sat Jan 1 00:00:00 2000"
	const newStart = "ps-v1:Sun Jan 2 00:00:00 2000"
	owner := core.ProcessIncarnation{PID: 319, StartIdentity: start}
	for _, tc := range []struct {
		name       string
		pid        int
		state      runtime.Observation
		probeError error
		wantEnd    bool
	}{
		{name: "direct child was reaped", pid: launcherPID, wantEnd: true},
		{name: "distinct foreground still live", pid: 321, state: runtime.Observation{
			State: runtime.Alive, Incarnation: runtime.Incarnation{PID: 321, Start: start},
		}},
		{name: "distinct foreground unknown", pid: 321},
		{name: "distinct foreground gone", pid: 321, state: runtime.Observation{State: runtime.Gone}, wantEnd: true},
		{name: "distinct PID reused", pid: 321, state: runtime.Observation{
			State: runtime.Alive, Incarnation: runtime.Incarnation{PID: 321, Start: newStart},
		}, wantEnd: true},
		{name: "failed proof cannot settle", pid: 321, state: runtime.Observation{State: runtime.Gone},
			probeError: errors.New("cannot observe process")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorded := core.ProcessIncarnation{PID: uint64(tc.pid), StartIdentity: start}
			binding := core.Binding{ID: "binding", IdentityID: "member", PaneID: "%1",
				Session: core.BindingSessionState{RuntimeState: "running", LaunchOwner: &owner, Runtime: &recorded}}
			store := &foregroundEndFixture{current: binding}
			calls := 0
			observe := func(ctx context.Context, pid int) (runtime.Observation, error) {
				calls++
				if len(store.ends) != 0 || pid != tc.pid {
					t.Fatalf("observed PID %d with %d prior settlements", pid, len(store.ends))
				}
				if deadline, ok := ctx.Deadline(); !ok || ctx.Err() != nil || time.Until(deadline) > time.Second {
					t.Fatal("exit observation lacks the independent one-second bound")
				}
				return tc.state, tc.probeError
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if _, err := settleReapedForeground(ctx, store, binding, core.DriverCodex, launcherPID, observe); err != nil {
				t.Fatal(err)
			}
			wantCalls := 1
			if tc.pid == launcherPID {
				wantCalls = 0
			}
			if calls != wantCalls || (len(store.ends) != 0) != tc.wantEnd {
				t.Fatalf("observations = %d, settlement = %+v", calls, store.ends)
			}
			if tc.wantEnd && (len(store.ends) != 1 || store.ends[0].Runtime != recorded) {
				t.Fatalf("settlement lost recorded runtime: %+v", store.ends)
			}
		})
	}
}

func TestReapedCodexSettlesExactLifecycleChanges(t *testing.T) {
	const launcherPID = 421
	owner := core.ProcessIncarnation{PID: 420, StartIdentity: "owner"}
	child := core.ProcessIncarnation{PID: launcherPID, StartIdentity: "child"}
	previous, next := "previous-session", "new-session"
	resumed, ended := "resumed", "ended"
	refusal := "earlier-start-refusal"
	original := core.Binding{
		ID: "binding", IdentityID: "member", PaneID: "%1", PanePID: 419,
		Server: core.ServerEvidence{Host: "tmux", ID: "server", Socket: "socket"},
		Session: core.BindingSessionState{
			RuntimeState: "running", LaunchOwner: &owner, Runtime: &child, ProviderSessionID: &previous,
			StartRefusal: &refusal,
		},
	}
	callbackTransition := func(kind core.CodexHookKind) func(*core.Binding) {
		return func(binding *core.Binding) {
			transition := string(kind)
			binding.Session.LastTransition = &transition
		}
	}
	for _, tc := range []struct {
		name   string
		change func(*core.Binding)
		match  bool
	}{
		{"session changed", func(b *core.Binding) { b.Session.StartRefusal = nil }, true},
		{"cleared", callbackTransition(core.CodexHookCleared), true},
		{"compacted", callbackTransition(core.CodexHookCompacted), true},
		{"forked", callbackTransition(core.CodexHookForked), true},
		{"forked by replacement", func(b *core.Binding) {
			callbackTransition(core.CodexHookForked)(b)
			b.Session.Runtime = &core.ProcessIncarnation{PID: launcherPID, StartIdentity: "replacement"}
		}, false},
		{"provider ended", func(b *core.Binding) {
			b.Session.RuntimeState, b.Session.LastTransition = "unknown", &ended
		}, true},
		{"new refusal", func(b *core.Binding) {
			message := "new-refusal"
			b.Session.StartRefusal = &message
		}, false},
		{"unverified unknown", func(b *core.Binding) { b.Session.RuntimeState = "unknown" }, false},
		{"new runtime", func(b *core.Binding) {
			b.Session.Runtime = &core.ProcessIncarnation{PID: launcherPID, StartIdentity: "replacement"}
		}, false},
		{"new owner", func(b *core.Binding) {
			b.Session.LaunchOwner = &core.ProcessIncarnation{PID: owner.PID, StartIdentity: "replacement"}
		}, false},
		{"new socket", func(b *core.Binding) { b.Server.Socket = "replacement" }, false},
		{"new binding", func(b *core.Binding) { b.ID = "replacement" }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := original
			current.Session.ProviderSessionID, current.Session.LastTransition = &next, &resumed
			tc.change(&current)
			store := &foregroundEndFixture{current: current}
			if _, err := settleReapedForeground(t.Context(), store, original, core.DriverCodex, launcherPID, nil); err != nil {
				t.Fatal(err)
			}
			expected := original
			if tc.match {
				expected = current
			}
			if len(store.ends) != 1 || !reflect.DeepEqual(store.ends[0].Expected, expected) ||
				store.ends[0].Owner != owner || store.ends[0].Runtime != child {
				t.Fatalf("settlement = %+v, want exact owner and reaped child on %+v", store.ends, expected)
			}
		})
	}
}

func TestReapedAgySettlesExactContinuedChild(t *testing.T) {
	owner := core.ProcessIncarnation{PID: 420, StartIdentity: "owner"}
	child := core.ProcessIncarnation{PID: 421, StartIdentity: "child"}
	original := core.Binding{
		ID: "binding", IdentityID: "member", PaneID: "pty_frozen", PanePID: owner.PID,
		Server: core.ServerEvidence{Host: "pty", ID: "server", Socket: "socket"},
		Session: core.BindingSessionState{RuntimeState: "running", LaunchOwner: &owner, Runtime: &child,
			ProviderSessionID: new("previous-session"), LastTransition: new("started")},
	}
	for _, tc := range []struct {
		name, transition string
		drift            func(*core.Binding)
	}{
		{name: "continued clear", transition: "cleared"},
		{name: "continued end", transition: "ended"},
		{name: "reused child", transition: "cleared", drift: func(b *core.Binding) {
			b.Session.Runtime = &core.ProcessIncarnation{PID: child.PID, StartIdentity: "reused"}
		}},
		{name: "replaced owner", transition: "ended", drift: func(b *core.Binding) {
			b.Session.LaunchOwner = &core.ProcessIncarnation{PID: owner.PID, StartIdentity: "replaced"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := original
			current.Session.ProviderSessionID = new("next-session")
			current.Session.LastTransition = &tc.transition
			want := current
			if tc.drift != nil {
				tc.drift(&current)
				want = original
			}
			store := &foregroundEndFixture{current: current}
			if _, err := settleReapedForeground(t.Context(), store, original, core.DriverAgy, int(child.PID), nil); err != nil {
				t.Fatal(err)
			}
			if len(store.ends) != 1 || !reflect.DeepEqual(store.ends[0].Expected, want) ||
				store.ends[0].Owner != owner || store.ends[0].Runtime != child {
				t.Fatalf("exit proof = %+v, want exact owner and child on %+v", store.ends, want)
			}
		})
	}
}

func TestPrepareExplicitPiPreservesNativeLaunchOrder(t *testing.T) {
	world := t.TempDir()
	executable := filepath.Join(world, "pi")
	if err := os.WriteFile(executable, []byte("#!/bin/sh\nexit 96\n"), 0700); err != nil {
		t.Fatal(err)
	}
	inv, failure := parse([]string{
		"run", "--no-channel", "--model", "main-fixture-model", "--effort", "high", "--save", "--",
		"Member", executable, "--model", "prior-model", "--", "initial prompt",
	})
	if failure != nil {
		t.Fatal(failure)
	}
	plan, failure := prepareRun(t.Context(), home.Root{Dir: world}, inv, runCallerHosts{}, providerconfig.Config{})
	if failure != nil {
		t.Fatal(failure)
	}
	want := []string{"--", "initial prompt", "--model", "main-fixture-model", "--thinking", "high"}
	if plan.provider != "pi" || plan.command.Path != executable || !reflect.DeepEqual(plan.command.Args, want) ||
		plan.channelChoice == nil || *plan.channelChoice || !plan.binding.save {
		t.Fatalf("private Pi plan = %+v", plan)
	}
}

func TestWorkspaceRefreshFollowsNativeCommandEligibility(t *testing.T) {
	for _, tc := range []struct {
		command string
		want    bool
	}{
		{"read Worker", true},
		{"focus --client", false},
		{"identity create Worker", true},
		{"identity status clear", true},
		{"identity status show", false},
		{"identity meta get role", false},
		{"identity mv Worker Reviewer", false},
		{"room broadcast Review hello", true},
		{"room list", false},
		{"role clear", true},
		{"preamble show", false},
		{"x ackall", true},
		{"x flow", false},
		{"send-now req_55363867-4d46-4bc0-86e6-ac2f95373e76", false},
	} {
		inv, failure := parse(strings.Fields(tc.command))
		if failure != nil || workspaceRefreshEligible(inv) != tc.want {
			t.Errorf("%s: got path %v and failure %v, want refresh=%v", tc.command, inv.path, failure, tc.want)
		}
	}
}

// run.rs:868-900: without a lease or an npm launcher owner the owned child
// is the foreground, for a fresh or resumed Claude or Codex and for Agy.
func TestOwnedChildIsForegroundWithoutLeaseOrNpmOwner(t *testing.T) {
	tmux := core.Binding{Server: core.ServerEvidence{Host: "tmux"}}
	pty := core.Binding{Server: core.ServerEvidence{Host: "pty"}}
	rex := core.Binding{Server: core.ServerEvidence{Host: "rex"}}
	resume := &core.ResumeExpectation{}
	for _, tc := range []struct {
		intent      hookLaunchIntent
		leased, npm bool
		want        bool
	}{
		{hookLaunchIntent{Driver: core.DriverCodex}, false, false, true},
		{hookLaunchIntent{Driver: core.DriverCodex, Resume: resume}, false, false, true},
		{hookLaunchIntent{Driver: core.DriverCodex}, true, false, false},
		{hookLaunchIntent{Driver: core.DriverCodex}, false, true, false},
		{hookLaunchIntent{Driver: core.DriverClaude}, false, false, true},
		{hookLaunchIntent{Driver: core.DriverClaude, Resume: resume}, false, false, true},
		{hookLaunchIntent{Driver: core.DriverClaude, Resume: resume}, true, false, false},
		{hookLaunchIntent{Driver: core.DriverAgy, Expected: tmux, Resume: resume}, false, false, true},
		{hookLaunchIntent{Driver: core.DriverAgy, Expected: pty, Resume: resume}, false, false, true},
		{hookLaunchIntent{Driver: core.DriverAgy, Expected: rex, Resume: resume}, false, false, true},
		{hookLaunchIntent{Driver: "pi"}, false, false, false},
	} {
		if got := ownedChildIsForeground(tc.intent, tc.leased, tc.npm); got != tc.want {
			t.Errorf("ownedChildIsForeground(%s resume=%t leased=%t npm=%t) = %t", tc.intent.Driver,
				tc.intent.Resume != nil, tc.leased, tc.npm, got)
		}
	}
}
