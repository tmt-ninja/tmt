package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

type fakeHookLaunchStore struct {
	ports.Store
	repo fakeHookLaunchRepo
}

func (s *fakeHookLaunchStore) Write(_ context.Context, fn func(ports.StoreTx) error) error {
	return fn(fakeHookLaunchTx{repo: &s.repo})
}

type fakeHookLaunchTx struct {
	ports.StoreTx
	repo *fakeHookLaunchRepo
}

func (tx fakeHookLaunchTx) Bindings() ports.BindingRepo { return tx.repo }

type fakeHookLaunchRepo struct {
	ports.BindingRepo
	creates   []ports.LaunchIntent
	begins    []ports.LaunchIntent
	accept    bool
	createErr error
	admit     func(ports.LaunchAdmission) (*core.Binding, error)
	settle    func(ports.ResumeLaunchExit) (bool, error)
}

func (r *fakeHookLaunchRepo) CreateLaunchIntent(intent ports.LaunchIntent) (bool, error) {
	r.creates = append(r.creates, intent)
	return r.accept, r.createErr
}

func (r *fakeHookLaunchRepo) BeginResumeLaunch(intent ports.LaunchIntent) (*ports.LaunchIntent, error) {
	r.begins = append(r.begins, intent)
	if !r.accept || r.createErr != nil {
		return nil, r.createErr
	}
	next := *intent.Resume
	next.PendingAtMs = &intent.CreatedAtMs
	intent.Resume = &next
	return &intent, nil
}

func (r *fakeHookLaunchRepo) AdmitLaunch(admission ports.LaunchAdmission) (*core.Binding, error) {
	return r.admit(admission)
}

func (r *fakeHookLaunchRepo) SettleResumeLaunch(exit ports.ResumeLaunchExit) (bool, error) {
	return r.settle(exit)
}

func TestPrepareHookLaunchScopesHooksAndRecordsIntentBeforeSpawn(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	executable := filepath.Join(t.TempDir(), flavor.Binary)
	if err := os.WriteFile(executable, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	start := hookStart
	binding := core.Binding{ID: "6c57fcc9-96b1-4022-b071-870b81288814", IdentityID: "04de7153-8b12-4665-8fba-718e358fa68c", PaneIncarnation: &start}
	owner := core.ProcessIncarnation{PID: 52, StartIdentity: start}
	now := time.Unix(1700000000, 0)
	for _, tc := range []struct {
		name     string
		provider core.DriverName
		args     []string
		accept   bool
		hooks    bool
		idle     bool
	}{
		{"empty Claude launcher", "claude", []string{"--model", "selected"}, true, true, true},
		{"Claude initial prompt", "claude", []string{"--", "initial prompt"}, true, true, false},
		{"plain Codex fixture", "codex", []string{"--no-daemon"}, true, false, false},
		{"plain Gemini", "gemini", nil, true, false, false},
		{"empty Pi launcher", "pi", []string{"--model", "selected"}, true, true, true},
		{"Pi initial prompt", "pi", []string{"--", "initial prompt"}, true, true, false},
		{"stale binding", "claude", nil, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeHookLaunchStore{repo: fakeHookLaunchRepo{accept: tc.accept}}
			c := hookLaunchCoordinator{store: store, now: func() time.Time { return now }}
			input := ports.ProcessSpec{Path: "/bin/sh", Args: tc.args, Env: []string{hookLaunchEnv + "=old", "TMT_EXECUTABLE=/old/tmt", "HOME=" + t.TempDir(), "CLAUDE_CONFIG_DIR=" + root.Dir}}
			if tc.provider == "pi" {
				input.Path = filepath.Join(t.TempDir(), "pi")
				if err := os.WriteFile(input.Path, []byte("#!/bin/sh\nprintf 'pi 1.5.2\\n'\n"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			prep, err := c.prepare(t.Context(), root, binding, tc.provider, input, owner, executable, true, nil)
			command, intent, hooksInstalled, unavailable := prep.Spec, prep.Intent, prep.HooksInstalled, prep.HooksUnavailable
			if len(store.repo.creates) != 1 || store.repo.creates[0].Expected.ID != binding.ID ||
				store.repo.creates[0].Resume != nil || store.repo.creates[0].Owner != owner || store.repo.creates[0].Driver != tc.provider ||
				store.repo.creates[0].CreatedAtMs != uint64(now.UnixMilli()) ||
				store.repo.creates[0].ExpiresAtMs != uint64(now.Add(hookLaunchLifetime).UnixMilli()) {
				t.Fatalf("launch intents = %+v", store.repo.creates)
			}
			if !tc.accept {
				if !errors.Is(err, errHookLaunchChanged) || intent != nil || command.Path != "" {
					t.Fatalf("stale prepare returned command %q, intent %+v, error %v", command.Path, intent, err)
				}
				return
			}
			if err != nil || unavailable != nil || intent == nil || command.Path != input.Path ||
				// Like native, the provider keeps the inherited core selector.
				!slices.Contains(command.Env, "TMT_EXECUTABLE=/old/tmt") || slices.Contains(command.Env, "TMT_EXECUTABLE="+executable) ||
				!slices.Contains(command.Env, home.EnvHome+"="+root.Dir) || !slices.Contains(input.Env, hookLaunchEnv+"=old") {
				t.Fatalf("prepared command path %q, intent %+v, error %v", command.Path, intent, err)
			}
			found := false
			for _, entry := range command.Env {
				if raw, ok := strings.CutPrefix(entry, hookLaunchEnv+"="); ok {
					got, valid := decodeHookCoordinates(raw)
					if found || !valid || got.BindingID != binding.ID || got.IdentityID != binding.IdentityID ||
						got.Owner != owner || got.StartupInput != tc.idle {
						t.Fatalf("callback coordinates = %+v, valid = %t", got, valid)
					}
					found = true
				}
			}
			if wantScope := tc.hooks || tc.provider == core.DriverCodex; hooksInstalled != tc.hooks || found != wantScope ||
				slices.Contains(command.Args, "--settings") != (tc.hooks && tc.provider == core.DriverClaude) {
				t.Fatalf("callback env present = %t, argv = %q", found, command.Args)
			}
			if tc.provider == "pi" {
				i := slices.Index(command.Args, "--extension")
				if i < 0 || i+1 == len(command.Args) || filepath.Dir(command.Args[i+1]) != filepath.Join(root.Dir, "pi") {
					t.Fatalf("missing private Pi bridge: %q", command.Args)
				}
				body, err := os.ReadFile(command.Args[i+1])
				if err != nil || strings.Contains(string(body), "const STARTUP_READY = true;") != tc.idle {
					t.Fatalf("wrong bridge readiness: %v", err)
				}
			}
			if tc.provider == core.DriverCodex && !slices.Equal(command.Args, []string{"--no-daemon"}) {
				t.Fatalf("managed Codex launch = %q", command.Args)
			}
		})
	}
}

func TestAdmitHookLaunchDoesNotRenewOrRecoverStaleIntent(t *testing.T) {
	binding := core.Binding{ID: "binding"}
	main := core.ProcessIncarnation{PID: 21, StartIdentity: hookStart}
	now := time.UnixMilli(180)
	intent := &hookLaunchIntent{Expected: binding, Driver: core.DriverCodex, CreatedAtMs: 100, ExpiresAtMs: 190}
	calls := 0
	store := &fakeHookLaunchStore{repo: fakeHookLaunchRepo{admit: func(sent ports.LaunchAdmission) (*core.Binding, error) {
		calls++
		if sent.Intent != *intent || sent.Runtime != main || sent.ObservedAtMs != 180 || sent.LeaseSession != "" || sent.Channel != nil {
			t.Fatalf("admit = %+v", sent)
		}
		return &binding, nil
	}}}
	c := hookLaunchCoordinator{store: store, now: func() time.Time { return now }}
	if got, err := c.admit(t.Context(), intent, main, "", nil); err != nil || got != &binding {
		t.Fatalf("admit = %+v, %v", got, err)
	}
	now = time.UnixMilli(190)
	if got, err := c.admit(t.Context(), intent, main, "", nil); !errors.Is(err, errHookLaunchChanged) || got != nil || calls != 1 {
		t.Fatalf("expired admit = %+v, %v, writes %d", got, err, calls)
	}
}

// waitedStore gives its writer only after another one is done.
type waitedStore struct {
	*fakeHookLaunchStore
	wait func()
}

func (s waitedStore) Write(ctx context.Context, fn func(ports.StoreTx) error) error {
	s.wait()
	return s.fakeHookLaunchStore.Write(ctx, fn)
}

// #9487: the child's start was staged while the launch waited for the writer,
// and the launch then refused it as later than its own time.
func TestAdmitHookLaunchTakesItsTimeOnceItCanWrite(t *testing.T) {
	now := time.UnixMilli(120)
	binding := core.Binding{ID: "binding"}
	var observed uint64
	store := waitedStore{&fakeHookLaunchStore{repo: fakeHookLaunchRepo{admit: func(sent ports.LaunchAdmission) (*core.Binding, error) {
		observed = sent.ObservedAtMs
		return &binding, nil
	}}}, func() { now = time.UnixMilli(170) }}
	c := hookLaunchCoordinator{store: store, now: func() time.Time { return now }}
	intent := &hookLaunchIntent{Expected: binding, Driver: "pi", CreatedAtMs: 100, ExpiresAtMs: 190}
	if _, err := c.admit(t.Context(), intent, core.ProcessIncarnation{PID: 21, StartIdentity: hookStart}, "", nil); err != nil || observed != 170 {
		t.Fatalf("admitted at %d (%v), want 170", observed, err)
	}
}

func TestAdmitHookLaunchForwardsVerifiedThreadAndChannelInOneWrite(t *testing.T) {
	intent := &hookLaunchIntent{Driver: core.DriverCodex, Owner: core.ProcessIncarnation{
		PID: uint64(os.Getpid()), StartIdentity: hookStart,
	}, CreatedAtMs: 1, ExpiresAtMs: uint64(time.Now().Add(time.Minute).UnixMilli())}
	main := core.ProcessIncarnation{PID: 21, StartIdentity: hookStart}
	thread := "10000000-0000-4000-8000-000000000001"
	failure := &core.RequestFailure{Code: "RUNTIME_CONFLICT", Status: 5, Reason: "changed_launch"}
	for _, tc := range []struct {
		name, lease string
		channel     *bool
	}{
		{"verified channel", thread, new(true)},
		{"explicit plain", "", new(false)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			store := &fakeHookLaunchStore{repo: fakeHookLaunchRepo{admit: func(sent ports.LaunchAdmission) (*core.Binding, error) {
				calls++
				if sent.Intent != *intent || sent.Runtime != main || sent.LeaseSession != tc.lease || sent.Channel != tc.channel {
					t.Fatalf("wrong launch admission forwarded: %+v", sent)
				}
				return nil, failure
			}}}
			app := application{store: store}
			got, err := app.admitHookLaunchWithChannel(t.Context(), false, intent, main, tc.lease, tc.channel)
			if got != nil || err != failure || calls != 1 {
				t.Fatalf("admission = %+v, %v, writes %d", got, err, calls)
			}
		})
	}
}

func TestHookLaunchCoordinatorPersistsExactRuntime(t *testing.T) {
	for _, provider := range []core.DriverName{core.DriverClaude, core.DriverCodex} {
		t.Run(string(provider), func(t *testing.T) {
			ctx := t.Context()
			dir := t.TempDir()
			root := storagetest.Seed(t, filepath.Join(dir, "state"))
			store, err := storage.Open(ctx, root)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })
			exe := filepath.Join(dir, flavor.Binary)
			if err := os.WriteFile(exe, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
				t.Fatal(err)
			}

			identity := core.Identity{ID: "04de7153-8b12-4665-8fba-718e358fa68c",
				Name: "Fixture", CanonicalName: "fixture", Lifetime: core.LifetimeSaved}
			owner := core.ProcessIncarnation{PID: 12, StartIdentity: hookStart}
			child := core.ProcessIncarnation{PID: 13, StartIdentity: hookStart}
			paneStart := hookStart
			reservation := core.BindingReservation{
				Target: core.Binding{ID: "6c57fcc9-96b1-4022-b071-870b81288814", IdentityID: identity.ID,
					PaneID: "%1", PanePID: 14, PaneIncarnation: &paneStart,
					Server: core.ServerEvidence{Host: "tmux", ID: "server-id", Socket: "/test/private", PID: 15, StartTime: "1700000000"}},
				Publisher: owner, CreatedAtMs: 2000, ExpiresAtMs: 3000,
			}
			var binding *core.Binding
			err = store.Write(ctx, func(tx ports.StoreTx) error {
				if err := tx.Identities().Insert(identity, 1000); err != nil {
					return err
				}
				ok, err := tx.Bindings().Reserve(reservation, nil)
				if err == nil && !ok {
					return errors.New("fixture reservation refused")
				}
				if err != nil {
					return err
				}
				binding, err = tx.Bindings().Activate(reservation, nil, 2100)
				return err
			})
			if err != nil || binding == nil {
				t.Fatalf("fixture binding = %+v, %v", binding, err)
			}

			now := time.UnixMilli(2200)
			c := hookLaunchCoordinator{store: store, now: func() time.Time { return now }}
			prep, err := c.prepare(ctx, root, *binding, provider, ports.ProcessSpec{Path: "/bin/sh", Env: []string{"CLAUDE_CONFIG_DIR=" + dir}}, owner, exe, true, nil)
			intent := prep.Intent
			if err != nil || intent == nil {
				t.Fatalf("prepare intent = %+v, %v", intent, err)
			}
			const providerSession = "verified-claude-session"
			if provider == core.DriverClaude {
				err := store.Write(ctx, func(tx ports.StoreTx) error {
					ok, err := tx.Bindings().ObserveLaunchActivity(ports.LaunchActivityObservation{
						Expected: *binding, Owner: owner, Runtime: child, ProviderSession: providerSession,
						Transition: core.LaunchTransitionStarted, ObservedAtMs: 2300, InitialIdle: true,
					})
					if err == nil && !ok {
						return errors.New("fixture startup observation refused")
					}
					return err
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			now = time.UnixMilli(2400)
			got, err := c.admit(ctx, intent, child, "", nil)
			if err != nil || got == nil || got.ID != binding.ID || got.Session.RuntimeState != "running" ||
				got.Session.Runtime == nil || *got.Session.Runtime != child ||
				got.Session.LaunchOwner == nil || *got.Session.LaunchOwner != owner {
				t.Fatalf("admitted binding = %+v, %v", got, err)
			}
			session := got.Session.ProviderSessionID
			if provider == core.DriverClaude && (session == nil || *session != providerSession) ||
				provider == core.DriverCodex && session != nil {
				t.Fatalf("admitted provider session = %v", session)
			}
			if again, err := c.admit(ctx, intent, child, "", nil); again != nil || !errors.Is(err, errHookLaunchChanged) {
				t.Fatalf("repeated admit = %+v, %v", again, err)
			}
			if provider == core.DriverCodex {
				t.Run("staged start cannot replace a live predecessor", func(t *testing.T) {
					checkLiveCodexPredecessor(t, store, *got, owner, child)
				})
			}
		})
	}
}

func checkLiveCodexPredecessor(t *testing.T, store ports.Store, binding core.Binding, owner, child core.ProcessIncarnation) {
	t.Helper()
	ctx := t.Context()
	start := func(expected core.Binding, launcher, provider core.ProcessIncarnation, key string, at uint64) {
		t.Helper()
		ok, err := commitCodexHook(ctx, store, codex.LifecycleHook{Transition: codex.HookStarted, Session: key},
			codexHookEvidence{expected: expected, owner: launcher, main: provider, mode: core.ResumeRuntimeEmbedded, observedAt: at}, false)
		if err != nil || !ok {
			t.Fatalf("start %q committed=%t: %v", key, ok, err)
		}
	}
	read := func(at uint64) (*core.ResumeSnapshot, *core.SessionLearningDisplay) {
		t.Helper()
		var snapshot *core.ResumeSnapshot
		var learning *core.SessionLearningDisplay
		err := store.Read(ctx, func(tx ports.StoreTx) error {
			var err error
			snapshot, err = tx.Bindings().ReadResume(binding.IdentityID)
			if err != nil {
				return err
			}
			learning, err = tx.Bindings().ReadSessionLearning(binding.ID, at)
			return err
		})
		if err != nil || snapshot == nil || snapshot.PriorBinding == nil {
			t.Fatalf("snapshot %+v: %v", snapshot, err)
		}
		return snapshot, learning
	}
	start(binding, owner, child, "incumbent", 2500)
	before, _ := read(2500)
	prior := before.PriorBinding
	if prior.Session.RuntimeState != "running" || prior.Session.LaunchOwner == nil || *prior.Session.LaunchOwner != owner ||
		prior.Session.ProviderSessionID == nil || *prior.Session.ProviderSessionID != "incumbent" ||
		before.Selected == nil || before.Selected.Driver != core.DriverCodex || before.Selected.ProviderSession != "incumbent" {
		t.Fatalf("incumbent %+v", before)
	}
	// Exercise storage even with a competing intent already present. Only
	// the foreground gate owns liveness and no admission follows its refusal.
	other := core.ProcessIncarnation{PID: 21, StartIdentity: hookStart}
	intent := ports.LaunchIntent{Expected: *prior, Owner: other, Driver: core.DriverCodex, CreatedAtMs: 2600, ExpiresAtMs: 3000}
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().CreateLaunchIntent(intent)
		if err == nil && !ok {
			return errors.New("competing intent refused")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	start(*prior, other, core.ProcessIncarnation{PID: 22, StartIdentity: hookStart}, "candidate", 2700)
	staged, learning := read(2700)
	if learning == nil || learning.Status != "pending" || !reflect.DeepEqual(before, staged) {
		t.Fatalf("staged start %+v changed live snapshot %+v", learning, staged)
	}
	observe := func(_ context.Context, pid int) (runtime.Observation, error) {
		if uint64(pid) != child.PID {
			t.Fatalf("probed pid %d", pid)
		}
		return runtime.Observation{State: runtime.Alive, Incarnation: runtime.Incarnation{PID: pid, Start: child.StartIdentity}}, nil
	}
	entry := bindingEntry{identity: &before.Identity, binding: prior}
	if admit, failure := foregroundLaunchAdmissionWith(ctx, observe, store, &entry, false, &strings.Builder{}); admit || failure == nil || failure.Status != 5 {
		t.Fatalf("live predecessor: admit=%v refusal=%+v", admit, failure)
	}
	after, learning := read(intent.ExpiresAtMs)
	if learning != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("unadmitted start survived expiry: %+v %+v", learning, after)
	}
}

func TestHookLaunchResumePassesFenceAndPreservesTypedFailures(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	executable := filepath.Join(root.Dir, flavor.Binary)
	if err := os.WriteFile(executable, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	binding := core.Binding{ID: "binding", IdentityID: "identity", PaneIncarnation: new(hookStart)}
	owner := core.ProcessIncarnation{PID: 52, StartIdentity: hookStart}
	expectation := &core.ResumeExpectation{ProviderSession: "exact-session"}
	store := &fakeHookLaunchStore{repo: fakeHookLaunchRepo{accept: true}}
	c := hookLaunchCoordinator{store: store, now: func() time.Time { return time.UnixMilli(100) }}
	prepare := func() (*hookLaunchIntent, error) {
		prep, err := c.prepare(t.Context(), root, binding, core.DriverCodex,
			ports.ProcessSpec{Path: "/bin/sh"}, owner, executable, true, expectation)
		intent := prep.Intent
		return intent, err
	}
	intent, err := prepare()
	if err != nil || intent == nil || intent.Resume == nil || intent.Resume.PendingAtMs == nil ||
		*intent.Resume.PendingAtMs != intent.CreatedAtMs || intent.Resume.ProviderSession != expectation.ProviderSession ||
		len(store.repo.creates) != 0 || len(store.repo.begins) != 1 || store.repo.begins[0].Resume != expectation {
		t.Fatalf("intent = %+v, error = %v", intent, err)
	}
	rejected := &core.RequestFailure{Code: "RUNTIME_CONFLICT", Status: 5, Reason: "fixture"}
	store.repo.createErr = rejected
	if _, err := prepare(); err != rejected {
		t.Fatalf("prepare error = %v", err)
	}
	store.repo.createErr, store.repo.accept = nil, false
	if _, err := prepare(); !isResumeDrift(err) {
		t.Fatalf("refused prepare error = %v", err)
	}

	main := core.ProcessIncarnation{PID: 53, StartIdentity: hookStart}
	store.repo.admit = func(sent ports.LaunchAdmission) (*core.Binding, error) {
		if sent.Intent.Resume != intent.Resume {
			t.Fatalf("admit lost expectation: %+v", sent.Intent)
		}
		return nil, rejected
	}
	if _, err := c.admit(t.Context(), intent, main, "", nil); err != rejected {
		t.Fatalf("admit error = %v", err)
	}
	store.repo.admit = func(ports.LaunchAdmission) (*core.Binding, error) { return nil, nil }
	if _, err := c.admit(t.Context(), intent, main, "", nil); !isResumeDrift(err) ||
		!strings.Contains(err.Error(), "Inspect the pane") {
		t.Fatalf("refused admission error = %v", err)
	}
}

func TestAgyResumeCoordinatorRefusesUnqualifiedExpectations(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	executable := filepath.Join(root.Dir, flavor.Binary)
	if err := os.WriteFile(executable, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, host string
		edit       func(*core.ResumeExpectation)
	}{
		{name: "built-in", host: "pty"},
		{name: "external", host: "fixture"},
		{name: "wrong identity", edit: func(e *core.ResumeExpectation) { e.IdentityID = "other" }},
		{name: "wrong driver", edit: func(e *core.ResumeExpectation) { e.Driver = core.DriverCodex }},
		{name: "alias", edit: func(e *core.ResumeExpectation) { e.ProviderSession = "latest" }},
		{name: "already pending", edit: func(e *core.ResumeExpectation) { e.PendingAtMs = new(uint64(1)) }},
		{name: "existing admission fence", edit: func(e *core.ResumeExpectation) { e.AdmissionFence = &core.ResumeFence{} }},
		{name: "channel requested", edit: func(e *core.ResumeExpectation) { e.Channel = new(true) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			binding := core.Binding{ID: "binding", IdentityID: "identity", PaneIncarnation: new(hookStart)}
			binding.Server.Host = "tmux"
			if tc.host != "" {
				binding.Server.Host = tc.host
			}
			expectation := core.ResumeExpectation{IdentityID: binding.IdentityID, Driver: core.DriverAgy,
				ProviderSession: "11111111-1111-4111-8111-111111111111"}
			if tc.edit != nil {
				tc.edit(&expectation)
			}
			store := &fakeHookLaunchStore{repo: fakeHookLaunchRepo{accept: true}}
			c := hookLaunchCoordinator{store: store, now: func() time.Time { return time.UnixMilli(100) }}
			owner := core.ProcessIncarnation{PID: 52, StartIdentity: hookStart}
			prep, err := c.prepare(t.Context(), root, binding, core.DriverAgy,
				ports.ProcessSpec{Path: "/bin/sh"}, owner, executable, true, &expectation)
			command, intent, installed := prep.Spec, prep.Intent, prep.HooksInstalled
			if err == nil || command.Path != "" || intent != nil || installed ||
				len(store.repo.creates) != 0 || len(store.repo.begins) != 0 {
				t.Fatalf("unqualified Agy resume reached preparation: %+v, %+v, %t, %v", command, intent, installed, err)
			}
		})
	}
}

func TestExactResumeExitUsesTheReapedProcessStatus(t *testing.T) {
	for _, tc := range []struct {
		command string
		want    uint32
	}{
		{"exit 31", 31}, {"exit 0", 0}, {"kill -TERM $$", 143},
	} {
		t.Run(tc.command, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", tc.command)
			err := cmd.Run()
			status, ok := exactResumeWaitStatus(cmd.ProcessState, err)
			if !ok || status != tc.want {
				t.Fatalf("wait status = %d, valid = %t, wait error = %v", status, ok, err)
			}
		})
	}
	if _, ok := exactResumeWaitStatus(nil, errors.New("generic wait failure")); ok {
		t.Fatal("generic wait error authorized resume settlement")
	}
}

func TestExactResumeExitCarriesOwnedEvidenceBeforeAdmission(t *testing.T) {
	owned := core.ProcessIncarnation{PID: 53, StartIdentity: hookStart}
	intent := hookLaunchIntent{Resume: &core.ResumeExpectation{PendingAtMs: new(uint64(100))}}
	var calls int
	store := &fakeHookLaunchStore{repo: fakeHookLaunchRepo{settle: func(exit ports.ResumeLaunchExit) (bool, error) {
		calls++
		if !exit.BeforeAdmission || exit.Runtime != owned || exit.Intent.Resume != intent.Resume || exit.ExitStatus != 31 || !exit.HooksInstalled {
			t.Fatalf("early resume exit = %+v", exit)
		}
		return true, nil
	}}}
	if stale, err := settleExactResume(t.Context(), store, intent, nil, owned, 52, 31, true, nil, nil); stale || err != nil || calls != 0 {
		t.Fatalf("unowned exit: stale %t, error %v, calls %d", stale, err, calls)
	}
	if stale, err := settleExactResume(t.Context(), store, intent, nil, owned, 53, 31, true, nil, nil); !stale || err != nil || calls != 1 {
		t.Fatalf("exact exit: stale %t, error %v, calls %d", stale, err, calls)
	}
}

func TestExactCodexResumeSurvivesWrapperExitWithLiveOrStoppedChild(t *testing.T) {
	wrapper := core.ProcessIncarnation{PID: 53, StartIdentity: hookStart}
	child := core.ProcessIncarnation{PID: 54, StartIdentity: hookStart}
	intent := hookLaunchIntent{Driver: core.DriverCodex, Resume: &core.ResumeExpectation{
		Driver: core.DriverCodex, ProviderSession: "thread", PendingAtMs: new(uint64(100)),
	}}
	admitted := &core.Binding{Session: core.BindingSessionState{RuntimeState: "running",
		Runtime: &child, ProviderSessionID: &intent.Resume.ProviderSession}}
	for _, state := range []runtime.State{runtime.Alive, runtime.Suspended, runtime.Gone} {
		var probed, settled bool
		store := &fakeHookLaunchStore{repo: fakeHookLaunchRepo{settle: func(exit ports.ResumeLaunchExit) (bool, error) {
			if !probed || exit.BeforeAdmission || exit.Runtime != child || exit.ExitStatus != 23 {
				t.Fatalf("unexpected resume settlement: %+v", exit)
			}
			settled = true
			return true, nil
		}}}
		observe := func(_ context.Context, pid int) (runtime.Observation, error) {
			if pid != int(child.PID) {
				t.Fatalf("probed PID %d instead of the native child", pid)
			}
			probed = true
			return runtime.Observation{State: state, Incarnation: runtime.Incarnation{PID: pid, Start: child.StartIdentity}}, nil
		}
		stale, err := settleExactResume(t.Context(), store, intent, admitted, wrapper, int(wrapper.PID), 23, true, nil, observe)
		if err != nil || !probed || settled != (state == runtime.Gone) || stale != settled {
			t.Fatalf("native state %v: probed=%t settled=%t stale=%t err=%v", state, probed, settled, stale, err)
		}
	}
}

func isResumeDrift(err error) bool {
	var failure *core.RequestFailure
	return errors.As(err, &failure) && failure.Code == "RUNTIME_CONFLICT" && failure.Status == 5 && failure.Reason == "resume_drift"
}

func TestHookLaunchCodexResumeKeepsSessionHooksWithoutGrant(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	executable := filepath.Join(root.Dir, flavor.Binary)
	if err := os.WriteFile(executable, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	codexHome := t.TempDir()
	const thread = "019a0000-0000-7000-8000-000000000001"
	store := &fakeHookLaunchStore{repo: fakeHookLaunchRepo{accept: true}}
	c := hookLaunchCoordinator{store: store, now: func() time.Time { return time.UnixMilli(100) }}
	prep, err := c.prepare(t.Context(), root, core.Binding{ID: "binding", IdentityID: "identity", PaneIncarnation: new(hookStart)},
		core.DriverCodex, ports.ProcessSpec{Path: "/fixture/codex", Dir: codexHome, Args: []string{"resume", thread, "--no-daemon"},
			Env: []string{"CODEX_HOME=" + codexHome}},
		core.ProcessIncarnation{PID: 52, StartIdentity: hookStart}, executable, true,
		&core.ResumeExpectation{Driver: core.DriverCodex, ProviderSession: thread})
	command, hooks := prep.Spec, prep.HooksInstalled
	args := command.Args
	if err != nil || !hooks || len(args) != 5 || !slices.Equal(args[:2], []string{"resume", "-c"}) ||
		!strings.HasPrefix(args[2], "hooks=") || !slices.Equal(args[3:], []string{thread, "--no-daemon"}) {
		t.Fatalf("resume argv = %q hooks=%t err=%v", args, hooks, err)
	}
}

// claude-channel.e2e.test.ts:511-541: native run.rs prepare_launch_hooks
// failing is no refusal; the original command launches and the launch
// intent is still recorded. Only the intent is fatal.
func TestHookLaunchClaudeCompositionFailureKeepsTheOriginalCommand(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	executable := filepath.Join(root.Dir, flavor.Binary)
	if err := os.WriteFile(executable, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--bare"}, {"--safe-mode"}, {"--settings", "{}", "--settings={}"}} {
		store := &fakeHookLaunchStore{repo: fakeHookLaunchRepo{accept: true}}
		c := hookLaunchCoordinator{store: store, now: func() time.Time { return time.UnixMilli(100) }}
		input := ports.ProcessSpec{Path: "/fixture/claude", Args: args, Env: []string{"CLAUDE_CONFIG_DIR=" + t.TempDir()}}
		prep, err := c.prepare(t.Context(), root,
			core.Binding{ID: "binding", IdentityID: "identity", PaneIncarnation: new(hookStart)}, core.DriverClaude, input,
			core.ProcessIncarnation{PID: 52, StartIdentity: hookStart}, executable, true, nil)
		command, intent, hooks, unavailable := prep.Spec, prep.Intent, prep.HooksInstalled, prep.HooksUnavailable
		if err != nil || unavailable == nil || intent == nil || hooks || !slices.Equal(command.Args, args) ||
			slices.ContainsFunc(command.Env, func(entry string) bool { return strings.HasPrefix(entry, hookLaunchEnv+"=") }) {
			t.Fatalf("%q: argv=%q hooks=%t intent=%v unavailable=%v err=%v", args, command.Args, hooks, intent, unavailable, err)
		}
	}
}

// Native run.rs:1312-1314: core_executable::selected failing before any
// driver's prepare_launch_hooks is the same hooks-unavailable diagnostic
// with the original command, for every driver; the intent still records.
func TestHookLaunchUnavailableExecutableKeepsTheOriginalCommand(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	for _, provider := range []core.DriverName{core.DriverClaude, core.DriverCodex, "pi", core.DriverGemini} {
		store := &fakeHookLaunchStore{repo: fakeHookLaunchRepo{accept: true}}
		c := hookLaunchCoordinator{store: store, now: func() time.Time { return time.UnixMilli(100) }}
		input := ports.ProcessSpec{Path: "/fixture/" + string(provider), Args: []string{"--flag"}, Env: []string{"CLAUDE_CONFIG_DIR=" + t.TempDir()}}
		prep, err := c.prepare(t.Context(), root, core.Binding{ID: "binding", IdentityID: "identity", PaneIncarnation: new(hookStart)},
			provider, input, core.ProcessIncarnation{PID: 52, StartIdentity: hookStart}, "", true, nil)
		hookEnv := slices.ContainsFunc(prep.Spec.Env, func(entry string) bool { return strings.HasPrefix(entry, hookLaunchEnv+"=") })
		wantArgs := input.Args
		if provider == core.DriverCodex {
			wantArgs = codex.PrepareManagedLaunch(input, false).Args
		}
		if err != nil || prep.HooksUnavailable == nil || prep.Intent == nil || prep.HooksInstalled || hookEnv ||
			!slices.Equal(prep.Spec.Args, wantArgs) {
			t.Fatalf("%s: argv=%q hooks=%t hookEnv=%t intent=%v unavailable=%v err=%v",
				provider, prep.Spec.Args, prep.HooksInstalled, hookEnv, prep.Intent, prep.HooksUnavailable, err)
		}
	}
}

// codex-channel.e2e.test.ts:1194-1223: native codex/digest.rs prepare
// refuses unsafe hook sources; run launches the original command behind the hooks-unavailable diagnostic.
func TestHookLaunchCodexRefusedCompositionKeepsTheOriginalCommand(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	executable := filepath.Join(root.Dir, flavor.Binary)
	if err := os.WriteFile(executable, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--no-daemon", "--disable", "hooks"}, {"--no-daemon", "-c", "allow_managed_hooks_only=true"}} {
		codexHome := t.TempDir()
		store := &fakeHookLaunchStore{repo: fakeHookLaunchRepo{accept: true}}
		c := hookLaunchCoordinator{store: store, now: func() time.Time { return time.UnixMilli(100) }}
		input := ports.ProcessSpec{Path: "/fixture/codex", Dir: codexHome, Args: args, Env: []string{"CODEX_HOME=" + codexHome}}
		prep, err := c.prepare(t.Context(), root, core.Binding{ID: "binding", IdentityID: "identity", PaneIncarnation: new(hookStart)},
			core.DriverCodex, input, core.ProcessIncarnation{PID: 52, StartIdentity: hookStart}, executable, true, nil)
		hookEnv := slices.ContainsFunc(prep.Spec.Env, func(entry string) bool { return strings.HasPrefix(entry, hookLaunchEnv+"=") })
		if err != nil || prep.HooksUnavailable == nil || prep.Intent == nil || prep.HooksInstalled || hookEnv ||
			!slices.Equal(prep.Spec.Args, codex.PrepareManagedLaunch(input, false).Args) {
			t.Fatalf("%q: argv=%q hooks=%t hookEnv=%t unavailable=%v err=%v", args, prep.Spec.Args, prep.HooksInstalled, hookEnv, prep.HooksUnavailable, err)
		}
	}
}
