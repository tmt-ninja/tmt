//go:build darwin || linux

package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/providerblock"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// The native provider_end_then_start_turns_over_the_same_embedded_process
// scenario, using real callback ancestry in a private tmux session.
func TestPrivateEmbeddedCodexSessionEndThenResume(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	server := tmuxtest.Start(t)
	world, bin := t.TempDir(), t.TempDir()
	launcher, fake := filepath.Join(bin, flavor.Binary), filepath.Join(bin, "codex")
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	buildPrivateFixture(t, ctx, fake, "../../test/fixtures/fakeprovider")
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tmuxPath, filepath.Join(bin, "tmux")); err != nil {
		t.Fatal(err)
	}
	providerHome := filepath.Join(world, "codex-home")
	if err := os.Mkdir(providerHome, 0700); err != nil {
		t.Fatal(err)
	}
	installPrivateCodexStop(t, providerHome, launcher)
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "embedded-hook", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-ic", `
PATH="$1"; export PATH
[ "$(command -v codex)" = "$3" ] || exit 91
/bin/stty -echo || exit
"$2" run --save Worker "$3"
printf '%s\n' "$?" > "$4/run-exit.tmp" && /bin/mv "$4/run-exit.tmp" "$4/run-exit" || exit
IFS= read -r keep
`, "fixture", bin, launcher, fake, world},
			Env: clitest.RequireEnvironment(t, append(tmuxtest.GuardEnv(), flavor.EnvHome+"="+root.Dir, "HOME="+world,
				"CODEX_HOME="+providerHome, "TMT_GO_CODEX_HOOK_FIXTURE="+world, "TMT_EXECUTABLE="+launcher))}})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if t.Failed() {
			t.Log(server.Run("capture-pane", "-p", "-t", pane.PaneID))
		}
	})
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	readBinding := func() (*core.Binding, error) {
		var binding *core.Binding
		err := store.Read(ctx, func(tx ports.StoreTx) error {
			identity, err := tx.Identities().FindByCanonicalName("worker")
			if err == nil && identity != nil {
				binding, err = tx.Bindings().FindByIdentity(identity.ID)
			}
			return err
		})
		return binding, err
	}
	readStage := func(stage string) string {
		t.Helper()
		var data []byte
		waitForPrivateFake(t, ctx, func() (bool, error) {
			var err error
			data, err = os.ReadFile(filepath.Join(world, stage))
			if os.IsNotExist(err) {
				return false, nil
			}
			return err == nil, err
		})
		return string(data)
	}
	_ = readStage("provider-ready")
	var runtime, owner core.ProcessIncarnation
	waitForPrivateFake(t, ctx, func() (bool, error) {
		binding, err := readBinding()
		if err == nil && binding != nil && binding.Session.RuntimeState == "running" &&
			binding.Session.Runtime != nil && binding.Session.LaunchOwner != nil && binding.Session.ProviderSessionID == nil {
			runtime, owner = *binding.Session.Runtime, *binding.Session.LaunchOwner
			return true, nil
		}
		return false, err
	})
	initial, err := readBinding()
	if err != nil || initial == nil {
		t.Fatalf("binding = %+v, %v", initial, err)
	}
	worker := initial.IdentityID
	const first = "60000000-0000-4000-8000-000000000001"
	const unavailable = flavor.Binary + ": lifecycle context unavailable; continuing without context.\n"
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// Activity and Digest run on the admitted first thread (the fake's @1
	// stages), before the SessionEnd.
	run := func(stage string) string {
		stage += "@1"
		server.Run("send-keys", "-t", pane.PaneID, "-l", stage)
		server.Run("send-keys", "-t", pane.PaneID, "Enter")
		output := readStage(stage)
		waitPrivateHookCaptures(t, ctx, root)
		return output
	}
	// Native refused every subsequent start here (hosted probe 183218907f).
	// #7631 learns the reported thread from this same verified process. A
	// late End cannot close another thread. The fake switches back and forth.
	const second = "60000000-0000-4000-8000-000000000002"
	for i, tc := range []struct{ stage, state, transition, session, diagnostic string }{
		{"start", "running", "started", first, ""},
		{"activity", "", "", "", ""},
		{"end", "unknown", "ended", first, ""},
		{"resume", "running", "resumed", second, ""},
		{"stale-end", "running", "resumed", second, unavailable},
		{"compact", "running", "compacted", second, ""},
		{"stale-compact", "running", "compacted", first, ""},
		{"resume-end", "running", "compacted", first, unavailable},
		{"clear", "running", "cleared", first, ""},
		{"stale-fork", "running", "forked", second, ""},
		{"clear-end", "running", "forked", second, unavailable},
		{"fork", "running", "forked", second, ""},
	} {
		if tc.stage == "activity" {
			if i != 1 {
				t.Fatal("activity must follow the first start")
			}
			assertPrivateCodexActivity(t, ctx, store, db, worker, run)
			assertPrivateCodexDigest(t, ctx, store, db, worker, run)
			continue
		}
		t.Logf("callback stage: %s", tc.stage)
		wantBadge := "Worker (tmt)"
		if tc.state == "running" {
			wantBadge = "#[push-default]#[fg=green]●#[default]#[pop-default] " + wantBadge
		}
		if tc.diagnostic != "" {
			wantBadge = "unmodified on refusal"
			server.Run("set-option", "-p", "-t", pane.PaneID, tmux.BadgeOption, wantBadge)
		}
		server.Run("send-keys", "-t", pane.PaneID, "-l", tc.stage)
		server.Run("send-keys", "-t", pane.PaneID, "Enter")
		want := tc.diagnostic
		if want == "" && tc.state == "running" {
			// A committed start prints native SessionStart context (GO2-22).
			want = wantWorkerStartContext(t, worker, tc.transition == "compacted")
			// Neither the announcement nor the answered request was
			// acknowledged in X. Stop must not consume either revision.
			if i > 1 {
				want = strings.Replace(want, "Incoming X items: 0", "Incoming X items: 2", 1)
			}
		}
		if output := readStage(tc.stage); output != want {
			t.Fatalf("%s output = %q, want %q", tc.stage, output, want)
		}
		if badge := strings.TrimSuffix(server.Run("show-options", "-p", "-qv", "-t", pane.PaneID, tmux.BadgeOption), "\n"); badge != wantBadge {
			t.Fatalf("%s badge = %q, want %q", tc.stage, badge, wantBadge)
		}
		got, err := readBinding()
		if err != nil || got == nil {
			t.Fatalf("%s binding = %+v, %v", tc.stage, got, err)
		}
		state := got.Session
		if state.RuntimeState != tc.state || state.LastTransition == nil || *state.LastTransition != tc.transition ||
			state.ProviderSessionID == nil || *state.ProviderSessionID != tc.session ||
			state.Runtime == nil || *state.Runtime != runtime || state.LaunchOwner == nil || *state.LaunchOwner != owner {
			t.Fatalf("%s binding session = %+v", tc.stage, state)
		}
	}
	server.Run("send-keys", "-t", pane.PaneID, "-l", "quit")
	server.Run("send-keys", "-t", pane.PaneID, "Enter")
	if status := readStage("run-exit"); status != "0\n" {
		t.Fatalf("fake Codex run exit = %q", status)
	}
	settled, err := readBinding()
	if err != nil || settled == nil {
		t.Fatalf("reaped Codex binding = %+v, %v", settled, err)
	}
	state := settled.Session
	if state.RuntimeState != "ended" || state.ProviderSessionID == nil || *state.ProviderSessionID != second ||
		state.Runtime == nil || *state.Runtime != runtime || state.LaunchOwner == nil || *state.LaunchOwner != owner {
		t.Fatalf("reaped Codex binding session = %+v", state)
	}
}

func TestCodexAwaitingDigestContinuationMatchesNative(t *testing.T) {
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if !flavor.NativeCompatible || flavor.Trial || native == "" {
		t.Skip("merged nativecompat and configured native oracle required")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	bin := t.TempDir()
	goCore, fake := filepath.Join(bin, flavor.Binary), filepath.Join(bin, "codex")
	buildPrivateFixture(t, ctx, goCore, "../../cmd/tmt")
	buildPrivateFixture(t, ctx, fake, "../../test/fixtures/fakeprovider")
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tmuxPath, filepath.Join(bin, "tmux")); err != nil {
		t.Fatal(err)
	}
	var goRows string
	t.Run("Go", func(t *testing.T) { goRows = privateCodexAwaitingDigestRows(t, ctx, bin, fake, goCore) })
	t.Run("Rust", func(t *testing.T) {
		if rows := privateCodexAwaitingDigestRows(t, ctx, bin, fake, native); goRows != "" && rows != goRows {
			t.Fatalf("Codex continuation rows differ\nGo:   %s\nRust: %s", goRows, rows)
		}
	})
}

func privateCodexAwaitingDigestRows(t *testing.T, ctx context.Context, bin, fake, executable string) string {
	t.Helper()
	const first = "60000000-0000-4000-8000-000000000001"
	const second = "60000000-0000-4000-8000-000000000002"
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	providerHome := filepath.Join(world, "codex")
	if err := os.Mkdir(providerHome, 0700); err != nil {
		t.Fatal(err)
	}
	installPrivateCodexStop(t, providerHome, executable)
	server := tmuxtest.Start(t)
	panePath, err := providerblock.Guard(bin + ":" + clitest.ToolPath)
	if err != nil {
		t.Fatal(err)
	}
	env := append(tmuxtest.GuardEnv(), "HOME="+world, "XDG_CONFIG_HOME="+filepath.Join(world, "xdg"),
		"TMT_HOME="+root.Dir, "TMT_GO_HOME="+filepath.Join(world, "unused-go-root"), "PATH="+panePath,
		"CODEX_HOME="+providerHome, "TMT_EXECUTABLE="+executable, "TMT_GO_CODEX_HOOK_FIXTURE="+world)
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	exitFile := filepath.Join(world, "run-exit")
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "codex-awaiting", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$1"; export PATH
[ "$(command -v codex)" = "$3" ] || exit 97
/bin/stty -echo || exit
"$2" run --save --no-channel Worker "$3"
printf '%s\n' "$?" > "$4.tmp" && /bin/mv "$4.tmp" "$4"
IFS= read -r keep
`, "fixture", panePath, executable, fake, exitFile}, Env: clitest.RequireEnvironment(t, env)}})
	if err != nil {
		t.Fatal(err)
	}
	send := func(stage string) {
		server.Run("send-keys", "-t", pane.PaneID, "-l", stage)
		server.Run("send-keys", "-t", pane.PaneID, "Enter")
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(server.Run("capture-pane", "-p", "-t", pane.PaneID))
		}
		if _, err := os.Stat(exitFile); os.IsNotExist(err) {
			send("quit")
		}
		waitPrivateLaunchSettled(t, exitFile, root)
	})
	readStage := func(stage string) []byte {
		t.Helper()
		var contents []byte
		waitForPrivateFake(t, ctx, func() (bool, error) {
			var err error
			contents, err = os.ReadFile(filepath.Join(world, stage))
			if os.IsNotExist(err) {
				return false, nil
			}
			return err == nil, err
		})
		return contents
	}
	readStage("provider-ready")
	send("start")
	readStage("start")
	waitPrivateHookCaptures(t, ctx, root)

	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var initial *core.Binding
	err = store.Read(ctx, func(tx ports.StoreTx) error {
		identity, err := tx.Identities().FindByCanonicalName("worker")
		if err != nil || identity == nil {
			return err
		}
		initial, err = tx.Bindings().FindByIdentity(identity.ID)
		return err
	})
	if err != nil || initial == nil || initial.Server.Socket != pane.Server || initial.PaneID != pane.PaneID ||
		initial.Session.RuntimeState != "running" || initial.Session.Runtime == nil || initial.Session.LaunchOwner == nil ||
		initial.Session.ProviderSessionID == nil || *initial.Session.ProviderSessionID != first {
		t.Fatalf("initial Codex binding = %+v, %v", initial, err)
	}
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, "PRAGMA busy_timeout=5000"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE bindings SET runtime_state='unknown',last_transition='cleared' WHERE id=?`,
		initial.ID); err != nil {
		t.Fatal(err)
	}
	// A continuation has no new prompt to bind a reply. Exercise it with a notice.
	seedPrivateDigestItemKind(t, ctx, store, db, initial.IdentityID, core.RequestKindAnnouncement)
	send("digest-offer")
	raw := readStage("digest-offer")
	var notice struct{ Decision, Reason string }
	if err := json.Unmarshal(raw, &notice); err != nil || notice.Decision != "block" ||
		!strings.Contains(notice.Reason, "Private pending Digest item") {
		t.Fatalf("Codex awaiting Digest output = %q, %v", raw, err)
	}
	var rows string
	if err := db.QueryRowContext(ctx, `SELECT json_array(b.runtime_state,b.last_transition,b.observed_provider_session_id,
		p.remembered_harness,p.runtime_mode,p.provider_session_id,b.runtime_pid=?,b.runtime_start_identity=?,
		b.launch_owner_pid=?,b.launch_owner_start_identity=?,
		json((SELECT json_group_array(state) FROM focus_checklists WHERE identity_id=b.identity_id)))
		FROM bindings b JOIN identity_session_preferences p USING(identity_id) WHERE b.id=?`,
		initial.Session.Runtime.PID, initial.Session.Runtime.StartIdentity, initial.Session.LaunchOwner.PID,
		initial.Session.LaunchOwner.StartIdentity, initial.ID).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if want := `["running","cleared","` + second + `","codex","embedded","` + second + `",1,1,1,1,["delivered"]]`; rows != want {
		t.Fatalf("Codex continuation rows = %s, want %s", rows, want)
	}
	return rows
}

func assertPrivateCodexActivity(t *testing.T, ctx context.Context, store ports.Store, db *sql.DB, identity core.IdentityID,
	run func(string) string,
) {
	t.Helper()
	for _, tc := range []struct {
		stage, turn string
		phase       core.DigestPhase
		finals      int
		last        string
	}{
		{"turn-start", "turn-one", core.DigestPhaseWorking, 0, ""},
		{"stale-stop", "turn-one", core.DigestPhaseWorking, 0, ""},
		{"turn-stop", "turn-one", core.DigestPhaseIdle, 1, "exact private Codex final"},
		{"continue-stop", "turn-one", core.DigestPhaseIdle, 2, "continued private Codex final"},
		{"next-turn", "turn-two", core.DigestPhaseWorking, 2, "continued private Codex final"},
		{"subagent-interrupt", "turn-two", core.DigestPhaseWorking, 2, "continued private Codex final"},
		{"main-interrupt", "turn-two", core.DigestPhaseIdle, 2, "continued private Codex final"},
	} {
		if output := run(tc.stage); output != "" {
			t.Fatalf("%s callback output = %q", tc.stage, output)
		}
		var display *core.RuntimeDisplay
		err := store.Read(ctx, func(tx ports.StoreTx) error {
			var err error
			display, err = tx.Bindings().ReadRuntimeDisplay(identity)
			return err
		})
		if err != nil || display == nil || display.Activity == nil || display.Activity.Phase != tc.phase ||
			display.Activity.Turn == nil || *display.Activity.Turn != tc.turn {
			t.Fatalf("%s activity = %+v, %v", tc.stage, display, err)
		}
		if display.ObservedModel == nil || display.ObservedModel.Model != "observed-fixture" {
			t.Fatalf("%s observed model = %+v", tc.stage, display.ObservedModel)
		}
		var count int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM recent_responses WHERE identity_id=?", identity).Scan(&count); err != nil || count != tc.finals {
			t.Fatalf("%s final count = %d, %v", tc.stage, count, err)
		}
		var inputs int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM capture_entries WHERE identity_id=? AND kind='input'", identity).Scan(&inputs); err != nil || inputs != 0 {
			t.Fatalf("%s unexpected input entries = %d, %v", tc.stage, inputs, err)
		}
		if count != 0 {
			var text string
			if err := db.QueryRowContext(ctx, "SELECT text FROM recent_responses WHERE identity_id=? ORDER BY sequence DESC LIMIT 1", identity).Scan(&text); err != nil || text != tc.last {
				t.Fatalf("%s final = %q, %v", tc.stage, text, err)
			}
		}
	}
}

func assertPrivateCodexDigest(t *testing.T, ctx context.Context, store *storage.Storage, db *sql.DB, worker core.IdentityID,
	run func(string) string,
) {
	t.Helper()
	if output := run("digest-prompt"); output != "" {
		t.Fatalf("Codex prompt output = %q", output)
	}
	// A continuation has no new prompt to bind a reply. Exercise it with a notice.
	seedPrivateDigestItemKind(t, ctx, store, db, worker, core.RequestKindAnnouncement)
	seedAnsweredDigestItem(t, ctx, store, db, worker)
	raw := run("digest-offer")
	var output struct{ Decision, Reason string }
	if err := json.Unmarshal([]byte(raw), &output); err != nil || output.Decision != "block" ||
		!strings.Contains(output.Reason, "Private pending Digest item") || strings.Contains(output.Reason, "Already answered") {
		t.Fatalf("Codex Digest output = %q, %v", raw, err)
	}
	var checklistID, state string
	var confirmed *uint64
	if err := db.QueryRowContext(ctx, "SELECT id,state,confirmed_at_ms FROM focus_checklists WHERE identity_id=?", worker).Scan(&checklistID, &state, &confirmed); err != nil || state != "delivered" || confirmed != nil {
		t.Fatalf("Codex settlement = %q, confirmed = %v, %v", state, confirmed, err)
	}
	if output := run("digest-ignored"); output != "" {
		t.Fatalf("Codex continuation offered recursive Digest: %q", output)
	}
	if output := run("confirm-digest"); output != "" {
		t.Fatalf("Codex continuation Stop output = %q", output)
	}
	if err := db.QueryRowContext(ctx, "SELECT confirmed_at_ms FROM focus_checklists WHERE identity_id=? AND id=?", worker, checklistID).Scan(&confirmed); err != nil || confirmed == nil {
		t.Fatalf("Codex continuation did not confirm the exact checklist: %v, %v", confirmed, err)
	}
	var before, after, checklists int
	err := db.QueryRowContext(ctx, "SELECT COALESCE(SUM(text='before Codex digest'),0), COALESCE(SUM(text='after Codex digest'),0), (SELECT COUNT(*) FROM focus_checklists WHERE identity_id=?1) FROM recent_responses WHERE identity_id=?1", worker).Scan(&before, &after, &checklists)
	if err != nil || before != 1 || after != 1 || checklists != 1 {
		t.Fatalf("Codex responses before=%d after=%d checklists=%d err=%v", before, after, checklists, err)
	}
}

func installPrivateCodexStop(t *testing.T, providerHome, launcher string) {
	t.Helper()
	fakeSettings, err := json.Marshal(map[string]any{"hooks": map[string]any{"Stop": []any{map[string]any{"hooks": []any{
		map[string]any{"type": "command", "command": "'" + strings.ReplaceAll(launcher, "'", "'\\''") + "' __hook codex", "timeout": 3},
	}}}}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(providerHome, "hooks.json")
	if err := os.WriteFile(path, fakeSettings, 0600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(got, fakeSettings) {
			t.Errorf("installed Codex settings changed: %v", err)
		}
	})
}
