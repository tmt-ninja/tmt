package cli

import (
	"bytes"
	"context"
	"database/sql"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/providerconfig"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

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

func TestResumeUsesExactSnapshotThroughPrivateBinding(t *testing.T) {
	server := tmuxtest.Start(t)
	pane := strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))
	pid := strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{pid}"))
	world := t.TempDir()
	t.Setenv("HOME", world)
	root := storagetest.Seed(t, filepath.Join(world, "go"))
	t.Setenv(home.EnvHome, root.Dir)
	t.Setenv("TMUX", server.Socket+","+pid+",0")
	t.Setenv("TMUX_PANE", pane)
	providers := t.TempDir()
	t.Setenv("PATH", providers+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, name := range []string{"claude", "codex"} {
		program := "#!/bin/sh\nexit 99\n"
		if name == "codex" {
			program = "#!/bin/sh\n[ \"$1\" = --version ] || exit 99\nprintf 'codex-cli %s\\n' \"${FIXTURE_CODEX_VERSION:-0.0.0}\"\n"
		}
		if err := os.WriteFile(filepath.Join(providers, name), []byte(program), 0700); err != nil {
			t.Fatal(err)
		}
	}
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	const id core.IdentityID = "da3c6d1e-f088-4e0e-a839-7b126d4eb840"
	const session = "ed3e0815-19b0-468f-897d-c4217150d2df"
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		return tx.Identities().Insert(core.Identity{ID: id, Name: "Worker", CanonicalName: "worker", Lifetime: core.LifetimeSaved}, 1000)
	}); err != nil {
		t.Fatal(err)
	}

	app := systemApplication()
	app.store = store
	var launches []runPlan
	app.launch = func(ctx context.Context, _ home.Root, gotStore ports.Store, binding bindingEntry, plan runPlan, _, _ io.Writer) int {
		launches = append(launches, plan)
		if binding.identity == nil || binding.identity.ID != id || binding.binding == nil ||
			binding.binding.PaneID != pane || binding.binding.Server.Socket != server.Socket {
			t.Fatalf("launch received the wrong binding: %+v", binding)
		}
		if plan.resume == nil || plan.binding.resume == nil || plan.resume.IdentityID != id ||
			plan.resume.ProviderSession != session || plan.resume.Fence != plan.binding.resume.Fence {
			t.Fatalf("resume launch lost its original session fence: %+v", plan)
		}
		if err := gotStore.Read(ctx, func(tx ports.StoreTx) error {
			snapshot, err := tx.Bindings().ReadResume(id)
			if err == nil && (snapshot == nil || snapshot.Fence != plan.resume.Fence ||
				snapshot.PriorBinding == nil || snapshot.PriorBinding.ID != binding.binding.ID) {
				t.Fatal("binding publication did not preserve the saved-session fence")
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return 17
	}
	run := func(status int, args ...string) (string, string) {
		t.Helper()
		var out, diagnostic bytes.Buffer
		if got := app.run(t.Context(), args, &out, &diagnostic); got != status {
			t.Fatalf("%v exit %d, want %d, stdout %q, stderr %q", args, got, status, &out, &diagnostic)
		}
		return out.String(), diagnostic.String()
	}
	if out, diagnostic := run(0, "resume", "--show", string(id)); out != "{\n  \"identity\": \"Worker\",\n  \"launch\": null\n}\n" || diagnostic != "" {
		t.Fatalf("resume show stdout=%q stderr=%q", out, diagnostic)
	}
	if out, diagnostic := run(1, "resume", "Worker"); out != "" || !strings.Contains(diagnostic, "Worker has no remembered session to resume. Start fresh with: "+flavor.Binary+" run Worker") {
		t.Fatalf("resume without a saved session stdout=%q stderr=%q", out, diagnostic)
	}
	if got := server.Run("show-options", "-sqv", tmux.ServerIDOption); got != "" {
		t.Fatalf("missed resume initialized the private server: %q", got)
	}

	// Seed legacy preferences in the private database so both command aliases
	// consume the same typed snapshot that would come from native storage.
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	change := func(statement string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	change(`INSERT INTO identity_session_preferences
		(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,channel)
		VALUES(?,'codex','codex','shared',?,1)`, id, session)
	storagetest.KnowStartOptions(t, db)
	codexHome := filepath.Join(world, "codex-home")
	t.Setenv("CODEX_HOME", codexHome)
	sessions := filepath.Join(codexHome, "sessions", "2026", "01", "02")
	if err := os.MkdirAll(sessions, 0700); err != nil {
		t.Fatal(err)
	}
	if _, diagnostic := run(1, "resume", "Worker"); !strings.Contains(diagnostic, "Worker was not started: codex no longer has its conversation "+session) || len(launches) != 0 {
		t.Fatalf("missing direct session reached binding or lost its reason: %q", diagnostic)
	}
	if got := server.Run("show-options", "-sqv", tmux.ServerIDOption); got != "" {
		t.Fatalf("presence refusal initialized the private server: %q", got)
	}
	if err := os.WriteFile(filepath.Join(sessions, "rollout-fixture-"+session+".jsonl"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(root.Config, []byte(`{"experimental":{"channel":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, diagnostic := run(1, "run", "--resume", string(id)); !strings.Contains(diagnostic,
		flavor.Binary+" resume --no-channel -- Worker") || len(launches) != 0 {
		t.Fatalf("required unsupported channel fell back or lost its hint: %q", diagnostic)
	}
	if got := server.Run("show-options", "-sqv", tmux.ServerIDOption); got != "" {
		t.Fatalf("channel preflight refusal initialized the private server: %q", got)
	}
	t.Setenv("FIXTURE_CODEX_VERSION", "0.160.0")
	run(17, "resume", "Worker")
	if first := launches[0]; first.codexChannel == nil || first.channelChoice != nil ||
		first.resume.Channel == nil || !*first.resume.Channel || !slices.Equal(first.command.Args, []string{"resume", session}) {
		t.Fatalf("inherited channel did not preserve the exact session and preference: %+v", first)
	}
	if err := os.Remove(root.Config); err != nil {
		t.Fatal(err)
	}
	run(17, "run", "--resume", string(id))
	if second := launches[1]; second.codexChannel != nil || second.channelChoice != nil ||
		second.resume.Channel == nil || *second.resume.Channel || !slices.Equal(second.command.Args, []string{"resume", session, "--no-daemon"}) {
		t.Fatalf("disabled experiment did not preserve a plain exact resume: %+v", second)
	}
	if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
		state, err := tx.Bindings().ReadResume(id)
		if err == nil && (state == nil || state.Selected == nil || state.Selected.Channel == nil || !*state.Selected.Channel) {
			t.Fatal("flagless launch rewrote the saved channel preference")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	launches = nil
	change(`UPDATE identity_session_preferences SET channel=0 WHERE identity_id=?`, id)
	change(`UPDATE identity_session_preferences SET stale_at_ms=2000 WHERE identity_id=?`, id)
	// A start that failed before is tried again without an option (#8902).
	if _, diagnostic := run(17, "resume", "Worker"); len(launches) != 1 {
		t.Fatalf("resume after a failed start: %q", diagnostic)
	}
	launches = nil
	change(`UPDATE identity_session_preferences SET stale_at_ms=NULL WHERE identity_id=?`, id)
	// Native run.rs:312-319: a resumed session without a launch preset warns.
	noPreset := "warning: " + flavor.Binary + ": no launch preset is associated with this session; using its registered driver command\n"
	if out, diagnostic := run(17, "run", "--resume", string(id)); out != "" || diagnostic != noPreset ||
		len(launches) != 1 || launches[0].provider != "codex" || !slices.Equal(launches[0].command.Args, []string{"resume", session, "--no-daemon"}) {
		t.Fatalf("Codex resume = %+v, %q, %q", launches, out, diagnostic)
	}
	change(`UPDATE identity_session_preferences SET remembered_harness='claude',runtime_mode='default' WHERE identity_id=?`, id)
	storagetest.KnowStartOptions(t, db)
	if out, diagnostic := run(17, "resume", "--model", "test-model"); out != "" || diagnostic != noPreset ||
		len(launches) != 2 || launches[1].provider != "claude" ||
		!slices.Equal(launches[1].command.Args, []string{"--resume", session, "--model", "test-model"}) {
		t.Fatalf("Claude resume = %+v, %q, %q", launches, out, diagnostic)
	}
	change(`INSERT INTO identity_metadata(identity_id,key,value) VALUES(?,'resume.launch',?)`, id, `{
		"executable":"claude","model":"test-model","effort":null,"env":{},
		"binding":"d092a9fe-c775-455d-9217-135450d5061a","owner_pid":42,
		"owner_start":"ps-v1:Sat Jan 1 00:00:00 2000","harness":"claude",
		"session":"`+session+`"}`)
	const preset = `{
  "identity": "Worker",
  "launch": {
    "executable": "claude",
    "model": "test-model",
    "effort": null,
    "env": {},
    "associated": true
  },
  "remembered": [
    "claude"
  ],
  "startOptions": [
    {
      "driver": "claude"
    },
    {
      "driver": "codex"
    }
  ]
}
`
	if out, diagnostic := run(0, "resume", "--show", "Worker"); out != preset || diagnostic != "" {
		t.Fatalf("resume preset stdout=%q stderr=%q", out, diagnostic)
	}
	if out, diagnostic := run(17, "resume", "Worker"); out != "" || diagnostic != "" ||
		len(launches) != 3 || launches[2].provider != "claude" ||
		!slices.Equal(launches[2].command.Args, []string{"--resume", session, "--model", "test-model"}) {
		t.Fatalf("matching preset did not drive the fenced resume: %+v, %q, %q", launches, out, diagnostic)
	}
	if out, diagnostic := run(0, "resume", "--forget-launch"); out != "Forgot Worker's launch preset.\n" || diagnostic != "" {
		t.Fatalf("implicit forget-launch stdout=%q stderr=%q", out, diagnostic)
	}
	if out, diagnostic := run(17, "resume", "--forget"); out != "" || diagnostic != noPreset ||
		len(launches) != 4 || launches[3].resume.ProviderSession != session {
		t.Fatalf("nameless --forget did not take native's ordinary resume path: %+v, %q, %q", launches, out, diagnostic)
	}
	binder := newBindingCLI(store, nil)
	for _, drift := range []struct{ name, update, undo string }{
		{"binding", "UPDATE bindings SET pane_incarnation='replaced-pane'", "UPDATE bindings SET pane_incarnation=?"},
		{"preferences", "UPDATE identity_session_preferences SET provider_session_id='changed-session'", "UPDATE identity_session_preferences SET provider_session_id=?"},
	} {
		t.Run("reconciliation refuses "+drift.name+" drift", func(t *testing.T) {
			var snapshot *core.ResumeSnapshot
			if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
				var err error
				snapshot, err = tx.Bindings().ReadResume(id)
				return err
			}); err != nil || snapshot == nil || snapshot.PriorBinding == nil || snapshot.PriorBinding.PaneIncarnation == nil {
				t.Fatalf("read attached resume: %+v, %v", snapshot, err)
			}
			change(drift.update)
			restore := session
			if drift.name == "binding" {
				restore = *snapshot.PriorBinding.PaneIncarnation
			}
			defer change(drift.undo, restore)
			selection := bindingSelection{id: id, resume: snapshot}
			if next, err := binder.reconcilePriorBinding(t.Context(), selection, snapshot, core.EndpointProbe{State: core.EndpointProbeDead}); err == nil || next != nil {
				t.Fatalf("stale proof reached detach: %+v, %v", next, err)
			}
			var kept string
			if err := db.QueryRowContext(t.Context(), "SELECT id FROM bindings").Scan(&kept); err != nil || kept != string(snapshot.PriorBinding.ID) {
				t.Fatalf("stale proof detached binding: %q, %v", kept, err)
			}
		})
	}
}

func TestResumeAdmissionFailureReportsThatTheChildStarted(t *testing.T) {
	for _, err := range []error{
		nil,
		errHookLaunchChanged,
		&core.RequestFailure{
			Code: "RUNTIME_CONFLICT", Status: 5, Reason: "resume_drift",
			Message: resumeConflict().Message,
		},
	} {
		failure := resumeAdmissionFailure(err)
		if failure.Code != "RUNTIME_CONFLICT" || failure.Status != 5 ||
			!strings.Contains(failure.Message, "Inspect its pane before retrying") ||
			strings.Contains(failure.Message, "No new agent") {
			t.Fatalf("post-spawn failure = %+v", failure)
		}
	}
}

func TestResumePreflightRequiresRecordedRuntimeToBeGone(t *testing.T) {
	old := runtime.Incarnation{PID: 42, Start: "ps-v1:Sat Jan 1 00:00:00 2000"}
	prior := core.Binding{
		Server: core.ServerEvidence{Host: "tmux"}, PaneID: "%4",
		Session: core.BindingSessionState{
			RuntimeState: "ended",
			Runtime:      &core.ProcessIncarnation{PID: uint64(old.PID), StartIdentity: old.Start},
		},
	}
	snapshot := core.ResumeSnapshot{Identity: core.Identity{Name: "Worker"}, PriorBinding: &prior}
	herdr := prior
	herdr.Server.Host, herdr.PaneID = "herdr", "herdr-1"
	herdrSnapshot := core.ResumeSnapshot{Identity: core.Identity{Name: "Worker"}, PriorBinding: &herdr}
	for _, test := range []struct {
		name    string
		seen    runtime.Observation
		blocked bool
	}{
		{"live", runtime.Observation{State: runtime.Alive, Incarnation: old}, true},
		{"suspended", runtime.Observation{State: runtime.Suspended, Incarnation: old}, true},
		{"unknown", runtime.Observation{}, true},
		{"gone", runtime.Observation{State: runtime.Gone}, false},
		{"reused", runtime.Observation{State: runtime.Alive, Incarnation: runtime.Incarnation{
			PID: old.PID, Start: "ps-v1:Sun Jan 2 00:00:00 2000",
		}}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := preflightResume(t.Context(), func(_ context.Context, pid int) (runtime.Observation, error) {
				if pid != old.PID {
					t.Fatalf("probed PID %d, want %d", pid, old.PID)
				}
				return test.seen, nil
			}, snapshot)
			if (got != nil) != test.blocked || got != nil && got.Code != "RUNTIME_CONFLICT" {
				t.Fatalf("preflight refusal = %+v", got)
			}
			// An approved external host's agent is observed the same way.
			onHerdr := preflightResume(t.Context(), func(context.Context, int) (runtime.Observation, error) {
				return test.seen, nil
			}, herdrSnapshot)
			if (onHerdr != nil) != test.blocked {
				t.Fatalf("herdr preflight refusal = %+v", onHerdr)
			}
		})
	}
}

func TestResumeNamedPresetAndForgetWithoutAHost(t *testing.T) {
	world := t.TempDir()
	t.Setenv("HOME", world)
	root := storagetest.Seed(t, filepath.Join(world, "go"))
	t.Setenv(home.EnvHome, root.Dir)
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	const id core.IdentityID = "da3c6d1e-f088-4e0e-a839-7b126d4eb840"
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		return tx.Identities().Insert(core.Identity{ID: id, Name: "Worker", CanonicalName: "worker", Lifetime: core.LifetimeSaved}, 1000)
	}); err != nil {
		t.Fatal(err)
	}
	app := application{store: store, caller: callerSelector{lookup: func(string) (string, bool) {
		t.Fatal("explicit resume operation attempted host selection")
		return "", false
	}}}
	run := func(status int, wantOut, wantErr string, args ...string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if got := app.run(t.Context(), args, &stdout, &stderr); got != status ||
			stdout.String() != wantOut || stderr.String() != wantErr {
			t.Fatalf("%v exit %d stdout=%q stderr=%q", args, got, &stdout, &stderr)
		}
	}
	const empty = "{\n  \"identity\": \"Worker\",\n  \"launch\": null\n}\n"
	run(0, empty, "", "resume", "--show", string(id))
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(t.Context(), `INSERT INTO identity_metadata(identity_id,key,value) VALUES(?,'resume.launch',?)`, id, `{
		"executable":"claude","model":"test-model","effort":null,"env":{},
		"binding":"d092a9fe-c775-455d-9217-135450d5061a","owner_pid":42,
		"owner_start":"ps-v1:Sat Jan 1 00:00:00 2000","harness":null,"session":null}`); err != nil {
		t.Fatal(err)
	}
	const shown = `{
  "identity": "Worker",
  "launch": {
    "executable": "claude",
    "model": "test-model",
    "effort": null,
    "env": {},
    "associated": false
  }
}
`
	run(0, shown, "", "resume", "--show", "Worker")
	const session = "ed3e0815-19b0-468f-897d-c4217150d2df"
	if _, err := db.ExecContext(t.Context(), `INSERT INTO identity_session_preferences
		(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id)
		VALUES(?,'codex','claude','default',?)`, id, session); err != nil {
		t.Fatal(err)
	}
	run(0, "Forgot Worker's launch preset.\n", "", "resume", "--forget-launch", "Worker")
	const remembered = "{\n  \"identity\": \"Worker\",\n  \"launch\": null,\n  \"remembered\": [\n    \"claude\"\n  ]\n}\n"
	run(0, remembered, "", "resume", "--show", "Worker")
	var savedSession string
	if err := db.QueryRowContext(t.Context(), `SELECT provider_session_id FROM identity_session_preferences WHERE identity_id=?`, id).Scan(&savedSession); err != nil || savedSession != session {
		t.Fatalf("forget-launch changed the remembered session: %q, %v", savedSession, err)
	}
	run(0, "✓ Forgot Worker's remembered claude session\n", "", "resume", "--forget", string(id))
	run(0, "Worker has no remembered session.\n", "", "resume", "--forget", "Worker")
	run(3, "", "error: Identity 'Missing' was not found\n", "resume", "--forget", "Missing")
	run(3, "", "error: Identity 'Missing' was not found\n", "resume", "--forget-launch", "Missing")

	app.caller = callerSelector{}
	const unbound = "error: This terminal belongs to no member. Add the name of one: Worker\n"
	run(1, "", unbound, "resume", "--forget")
	run(1, "", unbound, "resume", "--forget-launch")

}

// Matches the resume-specific denial case in typescript/test/native/storage-denial.test.ts.
func TestResumeForgetStorageDenialLeavesDatabaseBytes(t *testing.T) {
	world := t.TempDir()
	t.Setenv("HOME", world)
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	t.Setenv(home.EnvHome, root.Dir)
	app := application{caller: callerSelector{}}
	run := func(args ...string) (int, string, string) {
		var out, diagnostics bytes.Buffer
		status := app.run(t.Context(), args, &out, &diagnostics)
		return status, out.String(), diagnostics.String()
	}
	if status, _, diagnostic := run("identity", "create", "Ada", "--json"); status != 0 {
		t.Fatalf("create = %d, %q", status, diagnostic)
	}
	read := func() []byte {
		t.Helper()
		data, err := os.ReadFile(root.Database)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	before := read()
	restore := func() {
		if err := os.Chmod(root.Dir, 0700); err != nil {
			t.Error(err)
		}
	}
	if err := os.Chmod(root.Dir, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(restore)
	status, out, diagnostic := run("resume", "--forget", "Ada")
	if status != 1 || out != "" || !strings.Contains(diagnostic, root.Dir) ||
		!strings.Contains(diagnostic, "No remembered session was changed") || !bytes.Equal(read(), before) {
		t.Fatalf("denied forget = %d, %q, %q", status, out, diagnostic)
	}
	restore()
	if status, out, diagnostic := run("resume", "--forget", "Ada"); status != 0 || out != "Ada has no remembered session.\n" || diagnostic != "" {
		t.Fatalf("forget after restore = %d, %q, %q", status, out, diagnostic)
	}
}

func TestPrepareAgyResumeReplaysModelAndRefusesUnsupportedSettings(t *testing.T) {
	world := t.TempDir()
	t.Chdir(world)
	root := home.Root{Dir: world, Config: filepath.Join(world, "config.json")}
	fake := filepath.Join(world, "agy")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nexit 99\n"), 0700); err != nil {
		t.Fatal(err)
	}
	const session = "11111111-1111-4111-8111-111111111111"
	driver := core.DriverAgy
	snapshot := core.ResumeSnapshot{
		Selected:        &core.ResumeSession{Driver: driver, ProviderSession: session, Mode: "default", Channel: new(true)},
		PreferredDriver: &driver, ResumeModel: new("observed"),
		ReplayPreset: &core.ResumeLaunchPreset{Executable: fake, Model: new("saved"), Associated: true},
	}
	prepare := func(options map[string]string, model, code string) {
		t.Helper()
		plan, failure := prepareExactResume(t.Context(), root, invocation{options: options}, &snapshot, core.ResumePlan{}, io.Discard, providerconfig.Config{}, &startOptionsPlan{})
		if code != "" {
			if failure == nil || failure.Code != code || plan.command.Path != "" {
				t.Fatalf("prepare %v = %+v and %v, want %s", options, plan.command, failure, code)
			}
			return
		}
		want := []string{"--conversation", session, "--model", model}
		if failure != nil || plan.command.Path != fake || !slices.Equal(plan.command.Args, want) ||
			plan.resume == nil || plan.resume.ProviderSession != session {
			t.Fatalf("prepare %v = %+v and %v, want %q", options, plan, failure, want)
		}
	}
	prepare(nil, "observed", "")
	prepare(map[string]string{"model": "explicit"}, "explicit", "")
	prepare(map[string]string{"move": ""}, "observed", "")
	prepare(map[string]string{"driver": "agy"}, "observed", "")
	prepare(map[string]string{"host": "rex"}, "observed", "")
	prepare(map[string]string{"host": "pty"}, "observed", "")
	for _, driver := range []core.DriverName{core.DriverClaude, core.DriverCodex, core.DriverAgy, "pi"} {
		if failure := (moveTarget{builtin: true}).builtinDriverRefusal(driver); failure != nil {
			t.Fatalf("%s in the built-in terminal = %+v", driver, failure)
		}
	}
	if failure := (moveTarget{builtin: true}).builtinDriverRefusal(core.DriverGemini); failure == nil || failure.Suggestion == "" {
		t.Fatalf("gemini in the built-in terminal = %+v", failure)
	}
	prepare(map[string]string{"effort": "high"}, "", "RESUME_SETTINGS_INVALID")
	prepare(map[string]string{"channel": ""}, "", "CHANNEL_DISABLED")
	if err := os.WriteFile(root.Config, []byte(`{"experimental":{"channel":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	prepare(nil, "", "CHANNEL_UNSUPPORTED")
	prepare(map[string]string{"channel": ""}, "", "CHANNEL_UNSUPPORTED")
	prepare(map[string]string{"no-channel": ""}, "observed", "")
}

func TestResumePreparationReplaysSavedSettingsWithoutChangingParent(t *testing.T) {
	bin := t.TempDir()
	wrapper := filepath.Join(bin, "fixture-wrapper")
	for _, executable := range []string{wrapper, filepath.Join(bin, "claude")} {
		if err := os.WriteFile(executable, []byte("#!/bin/sh\nexit 99\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("CLAUDE_MINI_PCT", "")
	t.Setenv("CLAUDE_AUTOCOMPACT_PCT_OVERRIDE", "")
	if err := os.Unsetenv("CLAUDE_AUTOCOMPACT_PCT_OVERRIDE"); err != nil {
		t.Fatal(err)
	}

	starting, presetModel, effort := "sonnet", "opus", "high"
	const session = "ed3e0815-19b0-468f-897d-c4217150d2df"
	root := home.Root{Dir: t.TempDir()}
	snapshot := core.ResumeSnapshot{
		Selected: &core.ResumeSession{Driver: core.DriverClaude, ProviderSession: session},
		ReplayPreset: &core.ResumeLaunchPreset{
			Executable: wrapper, Model: &presetModel, Effort: &effort, Associated: true,
			Env: map[string]string{"CLAUDE_MINI_PCT": "60", "CLAUDE_AUTOCOMPACT_PCT_OVERRIDE": "55"},
		},
		ResumeModel: &starting,
	}
	run := func(inv invocation, path string, args []string) ports.ProcessSpec {
		t.Helper()
		plan, failure := prepareExactResume(t.Context(), root, inv, &snapshot, core.ResumePlan{}, io.Discard, providerconfig.Config{}, &startOptionsPlan{})
		if failure != nil || plan.command.Path != path || !slices.Equal(plan.command.Args, args) {
			t.Fatalf("resume launch = %+v, failure = %+v", plan.command, failure)
		}
		return plan.command
	}
	command := run(invocation{}, wrapper, []string{"--resume", session, "--model", starting, "--effort", effort})
	if !slices.Contains(command.Env, "CLAUDE_MINI_PCT=") || slices.Contains(command.Env, "CLAUDE_MINI_PCT=60") ||
		!slices.Contains(command.Env, "CLAUDE_AUTOCOMPACT_PCT_OVERRIDE=55") {
		t.Fatal("saved environment did not preserve caller presence and its empty override")
	}
	if _, present := os.LookupEnv("CLAUDE_AUTOCOMPACT_PCT_OVERRIDE"); present {
		t.Fatal("preparing resume changed the parent environment")
	}
	run(invocation{options: map[string]string{"model": "explicit-model", "effort": "low"}},
		wrapper, []string{"--resume", session, "--model", "explicit-model", "--effort", "low"})

	snapshot.ResumeModel = nil
	run(invocation{}, wrapper, []string{"--resume", session, "--model", presetModel, "--effort", effort})
	t.Chdir(bin)
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	snapshot.ReplayPreset.Executable = "./fixture-wrapper"
	run(invocation{}, dir+"/./fixture-wrapper", []string{"--resume", session, "--model", presetModel, "--effort", effort})
	snapshot.ReplayPreset.Executable = "./missing-wrapper"
	if _, failure := prepareExactResume(t.Context(), root, invocation{}, &snapshot, core.ResumePlan{}, io.Discard, providerconfig.Config{}, &startOptionsPlan{}); failure == nil || failure.Code != "LAUNCH_FAILED" {
		t.Fatalf("missing saved executable fallback: %+v", failure)
	}
	snapshot.LaunchPreset = &core.ResumeLaunchPreset{
		Executable: "/previous/location/claude", Model: &presetModel, Effort: &effort,
		Env: map[string]string{"CLAUDE_AUTOCOMPACT_PCT_OVERRIDE": "55"},
	}
	snapshot.ReplayPreset = nil
	command = run(invocation{}, filepath.Join(bin, "claude"), []string{"--resume", session, "--model", presetModel})
	if slices.Contains(command.Env, "CLAUDE_AUTOCOMPACT_PCT_OVERRIDE=55") {
		t.Fatal("unassociated fallback replayed more than the model")
	}
	snapshot.LaunchPreset.Executable = "/previous/location/other-wrapper"
	run(invocation{}, filepath.Join(bin, "claude"), []string{"--resume", session})
}

func TestResumeRejectsPlanMismatchBeforeBinding(t *testing.T) {
	plain, required := false, true
	for _, tc := range []struct {
		name                      string
		verification, expectation core.ResumePlan
	}{
		{"legacy versus plain", core.ResumePlan{}, core.ResumePlan{Channel: &plain}},
		{"plain versus required", core.ResumePlan{Channel: &plain}, core.ResumePlan{Channel: &required}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, plans := range [][2]core.ResumePlan{{tc.verification, tc.expectation}, {tc.expectation, tc.verification}} {
				plan := runPlan{
					binding: bindingSelection{resume: &core.ResumeSnapshot{}, resumePlan: plans[0]},
					resume:  &core.ResumeExpectation{ResumePlan: plans[1]},
				}
				binder := bindingCLI{}
				destination := resumeDestination{bind: func(context.Context, bindingSelection) (bindingEntry, *output.Failure) {
					t.Fatal("a mismatched resume plan reached the destination bind")
					return bindingEntry{}, nil
				}}
				bound, failure := binder.bindExactResume(t.Context(), destination, plan)
				if bound.identity != nil || bound.binding != nil || failure == nil || failure.Code != "RUNTIME_CONFLICT" {
					t.Fatalf("mismatched resume plan reached binding: entry %+v, failure %v", bound, failure)
				}
			}
		})
	}
}

func TestResumeReconcileMissesAndKeepsCommittedPurge(t *testing.T) {
	server := tmuxtest.Start(t)
	pane := strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))
	pid := strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{pid}"))
	t.Setenv("TMUX", server.Socket+","+pid+",0")
	t.Setenv("TMUX_PANE", pane)

	for _, name := range []string{"Orphan", "Absent"} {
		t.Run(name, func(t *testing.T) {
			world := t.TempDir()
			t.Setenv("HOME", filepath.Join(world, "home"))
			root := storagetest.Seed(t, filepath.Join(world, "state"))
			t.Setenv(home.EnvHome, root.Dir)
			ctx := t.Context()
			store, err := storage.Open(ctx, root)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			members := []struct {
				id                   core.IdentityID
				name, driver, thread string
			}{
				{"da3c6d1e-f088-4e0e-a839-7b126d4eb840", "Orphan", "removed-fixture-driver", "orphan-thread"},
				{"da3c6d1e-f088-4e0e-a839-7b126d4eb841", "Gemini", "gemini", "gemini-thread"},
				{"da3c6d1e-f088-4e0e-a839-7b126d4eb842", "Keep", "pi", "pi-thread"},
			}
			if err := store.Write(ctx, func(tx ports.StoreTx) error {
				for _, row := range members {
					member := core.Identity{ID: row.id, Name: core.Name(row.name), CanonicalName: strings.ToLower(row.name), Lifetime: core.LifetimeSaved}
					if err := tx.Identities().Insert(member, 1000); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite", root.Database)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			for _, row := range members {
				if _, err := db.ExecContext(ctx, `INSERT INTO identity_session_preferences
					(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id)
					VALUES(?,'claude',?,'default',?)`, row.id, row.driver, row.thread); err != nil {
					t.Fatal(err)
				}
			}
			app := systemApplication()
			app.store = store
			app.launch = func(context.Context, home.Root, ports.Store, bindingEntry, runPlan, io.Writer, io.Writer) int {
				t.Fatal("refused resume launched a process")
				return 0
			}
			run := func(target string, want int) string {
				t.Helper()
				var out, stderr bytes.Buffer
				status := app.run(ctx, []string{"run", "--resume", "--", target}, &out, &stderr)
				if status != want || out.Len() != 0 {
					t.Fatalf("resume %q: exit %d, stdout %q, stderr %q", target, status, &out, &stderr)
				}
				return stderr.String()
			}
			check := func(purged bool) {
				t.Helper()
				err := store.Read(ctx, func(tx ports.StoreTx) error {
					for i, row := range members {
						state, err := tx.Bindings().ReadResume(row.id)
						if err != nil {
							return err
						}
						if state == nil || state.PreferredDriver == nil || *state.PreferredDriver != "claude" {
							t.Fatalf("member %q lost preferred driver: %+v", row.name, state)
						}
						if purged && i < 2 {
							if state.Selected != nil {
								t.Fatalf("member %q kept unregistered selection: %+v", row.name, state.Selected)
							}
						} else if state.Selected == nil || string(state.Selected.Driver) != row.driver || state.Selected.ProviderSession != row.thread {
							t.Fatalf("member %q changed remembered selection: %+v", row.name, state.Selected)
						}
					}
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			if diagnostic := run("da3c6d1e-f088-4e0e-a839-7b126d4eb899", 3); strings.Contains(diagnostic, "forgot ") {
				t.Fatalf("unknown UUID purged sessions: %q", diagnostic)
			}
			check(false)

			diagnostic := run(name, 1)
			for _, want := range []string{
				"forgot Orphan's remembered removed-fixture-driver session",
				"forgot Gemini's remembered gemini session",
				name + " has no remembered session to resume",
			} {
				if strings.Count(diagnostic, want) != 1 {
					t.Fatalf("missing or duplicated %q in %q", want, diagnostic)
				}
			}
			check(true)
			if diagnostic := run(name, 1); strings.Contains(diagnostic, "forgot ") {
				t.Fatalf("refused resume reported the committed purge again: %q", diagnostic)
			}
			if got := server.Run("show-options", "-sqv", tmux.ServerIDOption); got != "" {
				t.Fatalf("refused resume initialized the private server: %q", got)
			}
		})
	}
}

func TestResumePresenceOnlyRefusesDirectMissingOrUnreadableSessions(t *testing.T) {
	root := t.TempDir()
	projects := filepath.Join(root, "projects", "private-project")
	if err := os.MkdirAll(projects, 0700); err != nil {
		t.Fatal(err)
	}
	const session = "ed3e0815-19b0-468f-897d-c4217150d2df"
	snapshot := core.ResumeSnapshot{
		Identity: core.Identity{Name: "Resume Worker"},
		Selected: &core.ResumeSession{Driver: core.DriverClaude, ProviderSession: session},
	}
	lookup := func(key string) (string, bool) {
		return root, key == "CLAUDE_CONFIG_DIR"
	}
	check := func(retry bool, reason string) {
		t.Helper()
		failure := resumeSessionPresenceFailure(t.Context(), &snapshot, retry, lookup)
		if reason == "" {
			if failure != nil {
				t.Fatalf("unexpected presence refusal: %+v", failure)
			}
			return
		}
		if failure == nil || failure.Code != "RESUME_UNAVAILABLE" || failure.Reason != reason || failure.Status != 1 ||
			strings.Contains(failure.Message, "resume --new -- 'Resume Worker'") != (reason == "session_missing") {
			t.Fatalf("presence refusal = %+v, want %s", failure, reason)
		}
	}
	check(false, "session_missing")
	check(true, "")

	snapshot.ReplayPreset = &core.ResumeLaunchPreset{Executable: "/fixture/launch-wrapper"}
	check(false, "")
	snapshot.ReplayPreset.Executable = "/fixture/claude"
	check(false, "session_missing")
	transcript := filepath.Join(projects, session+".jsonl")
	if err := os.Symlink(filepath.Join(projects, "absent"), transcript); err != nil {
		t.Fatal(err)
	}
	check(false, "session_unreadable")
	check(true, "")
	if err := os.Remove(transcript); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(transcript, nil, 0600); err != nil {
		t.Fatal(err)
	}
	check(false, "")
	if failure := resumeSessionPresenceFailure(t.Context(), &snapshot, false, nil); failure != nil {
		t.Fatalf("unknown evidence blocked resume: %+v", failure)
	}
}
