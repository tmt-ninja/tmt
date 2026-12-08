//go:build darwin || linux

package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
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
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestPrivateSharedCodexHookKeepsAdmittedForeground(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	server := tmuxtest.Start(t)
	world, bin := t.TempDir(), t.TempDir()
	launcher, fake := filepath.Join(bin, flavor.Binary), filepath.Join(bin, "codex")
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	buildPrivateFixture(t, ctx, fake, "../../test/fixtures/fakeprovider")
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tmux, filepath.Join(bin, "tmux")); err != nil {
		t.Fatal(err)
	}
	providerHome := filepath.Join(world, "codex-home")
	if err := os.Mkdir(providerHome, 0700); err != nil {
		t.Fatal(err)
	}
	installPrivateCodexStop(t, providerHome, launcher)
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	if err := os.WriteFile(root.Config, []byte(`{"experimental":{"channel":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "shared-hook", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-ic", `
PATH="$1"; export PATH
[ "$(command -v codex)" = "$3" ] || exit 91
/bin/stty -echo || exit
"$2" run --save --channel Worker "$3"
printf '%s\n' "$?" > "$4/run-exit.tmp"
/bin/mv "$4/run-exit.tmp" "$4/run-exit"
IFS= read -r keep
`, "fixture", bin, launcher, fake, world},
			Env: clitest.RequireEnvironment(t, append(tmuxtest.GuardEnv(), flavor.EnvHome+"="+root.Dir, "HOME="+world, "CODEX_HOME="+providerHome,
				"TMT_GO_CODEX_FIXTURE="+world, "TMT_GO_CODEX_SHARED_HOOK_FIXTURE=1", "TMT_EXECUTABLE="+launcher))}})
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
	readOutput := func(name string) string {
		t.Helper()
		var data []byte
		waitForPrivateFake(t, ctx, func() (bool, error) {
			if message, err := os.ReadFile(filepath.Join(world, "shared-hook-error")); err == nil {
				t.Fatalf("fake app-server callback: %s", message)
			}
			var err error
			data, err = os.ReadFile(filepath.Join(world, name))
			if os.IsNotExist(err) {
				return false, nil
			}
			return err == nil, err
		})
		return string(data)
	}
	var admitted *core.Binding
	waitForPrivateFake(t, ctx, func() (bool, error) {
		binding, err := readBinding()
		if err == nil && binding != nil && binding.Session.RuntimeState == "running" &&
			binding.Session.ProviderSessionID != nil && binding.Session.Runtime != nil && binding.Session.LaunchOwner != nil {
			admitted = binding
		}
		return admitted != nil, err
	})
	run := func(stage string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(world, "shared-hook-"+stage), []byte("invoke"), 0600); err != nil {
			t.Fatal(err)
		}
		output := readOutput("shared-result-" + stage)
		waitPrivateHookCaptures(t, ctx, root)
		return output
	}
	const unavailable = flavor.Binary + ": lifecycle context unavailable; continuing without context.\n"
	for _, stage := range []struct{ name, state, transition, output string }{
		{"clear", "running", "cleared", ""},
		{"fork", "running", "cleared", unavailable},
		{"end", "unknown", "ended", ""},
		{"restart", "unknown", "ended", unavailable},
	} {
		want := stage.output
		if want == "" && stage.state == "running" {
			// A committed start prints native SessionStart context (GO2-22).
			want = wantWorkerStartContext(t, admitted.IdentityID, false)
		}
		if result := run(stage.name); result != want {
			t.Fatalf("%s output = %q, want %q", stage.name, result, want)
		}
		observed, err := readBinding()
		if err != nil || observed == nil || observed.ID != admitted.ID {
			t.Fatalf("%s binding = %+v, %v", stage.name, observed, err)
		}
		state := observed.Session
		if state.RuntimeState != stage.state || state.LastTransition == nil || *state.LastTransition != stage.transition ||
			state.ProviderSessionID == nil || *state.ProviderSessionID != *admitted.Session.ProviderSessionID ||
			state.Runtime == nil || *state.Runtime != *admitted.Session.Runtime || state.LaunchOwner == nil ||
			*state.LaunchOwner != *admitted.Session.LaunchOwner {
			t.Fatalf("%s binding session = %+v", stage.name, state)
		}
		if stage.name == "clear" {
			db, err := sql.Open("sqlite", root.Database)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			assertPrivateCodexActivity(t, ctx, store, db, admitted.IdentityID, run)
			assertPrivateCodexDigest(t, ctx, store, db, admitted.IdentityID, run)
		}
	}
	server.Run("send-keys", "-t", pane.PaneID, "C-c")
	if result := readOutput("run-exit"); result != "130\n" {
		t.Fatalf("foreground exit = %q", result)
	}
	settled, err := readBinding()
	if err != nil || settled == nil || settled.Session.RuntimeState != "unknown" ||
		settled.Session.LastTransition == nil || *settled.Session.LastTransition != "ended" ||
		settled.Session.LaunchOwner == nil || *settled.Session.LaunchOwner != *admitted.Session.LaunchOwner ||
		settled.Session.Runtime == nil || *settled.Session.Runtime != *admitted.Session.Runtime ||
		settled.Session.ProviderSessionID == nil || *settled.Session.ProviderSessionID != *admitted.Session.ProviderSessionID {
		t.Fatalf("reaped shared foreground = %+v, %v", settled, err)
	}
}

// TestOwnerlessSharedCodexLifecycleMatchesNative drives the callback from an
// unbound app-server pane. Only the stored thread's pane may receive context
// or a badge, and its embedded runtime is replaceable only once reaped.
func TestOwnerlessSharedCodexLifecycleMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher, fake := filepath.Join(bin, flavor.Binary), filepath.Join(bin, "codex")
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	buildPrivateFixture(t, ctx, fake, "../../test/fixtures/fakehookcaller")
	got := ownerlessSharedCodexLifecycle(t, ctx, launcher, fake)
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && !flavor.Trial && native != "" {
		if want := ownerlessSharedCodexLifecycle(t, ctx, native, fake); want != got {
			t.Fatalf("ownerless shared Codex lifecycle\nGo:     %s\nNative: %s", got, want)
		}
	}
}

func ownerlessSharedCodexLifecycle(t *testing.T, ctx context.Context, executable, fake string) string {
	t.Helper()
	const session = "11111111-1111-4111-8111-111111111111"
	const foreign = "22222222-2222-4222-8222-222222222222"
	world := t.TempDir()
	nativeRoot, isolatedRoot := filepath.Join(world, "native"), filepath.Join(world, "go")
	dataRoot := isolatedRoot
	if flavor.NativeCompatible {
		dataRoot = nativeRoot
	}
	root := storagetest.Seed(t, dataRoot)
	server := tmuxtest.Start(t)
	env := append(tmuxtest.GuardEnv(), "HOME="+world, "TMT_HOME="+nativeRoot, "TMT_GO_HOME="+isolatedRoot,
		"CODEX_HOME="+filepath.Join(world, "codex-home"), "TMT_HOOK_CALLER_DIR="+world, "TMT_EXECUTABLE="+executable)
	bind := func(name string) string {
		t.Helper()
		args := append([]string{"new-window", "-d", "-t", "=t:", "-P", "-F", "#{pane_id}", "-c", world},
			clitest.PaneEnvironment(t, env)...)
		paneID := strings.TrimSpace(server.Run(append(args, "/bin/sh", "-c", `IFS= read -r hold`)...))
		pid := strings.TrimSpace(server.Run("display-message", "-p", "-t", paneID, "#{pid}"))
		paneEnv := invoke.OverlayEnv(env, []string{"TMUX=" + server.Socket + "," + pid + ",0", "TMUX_PANE=" + paneID})
		result, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: executable, Env: paneEnv, Dir: world,
			Args: []string{"add", paneID, name, "-s", "--json"}, Timeout: 5 * time.Second, MaxOut: 8192})
		if err != nil || result.ExitCode != 0 {
			t.Fatalf("bind %s: %+v, %v", name, result, err)
		}
		return paneID
	}
	storedPane := bind("Codex Reader")
	_ = bind("Ambiguous Reader")
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	appPane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "app-server", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `"$1" app-server; IFS= read -r hold`, "fixture", fake},
			Env: clitest.RequireEnvironment(t, env)}})
	if err != nil {
		t.Fatal(err)
	}
	readFile := func(name string) string {
		t.Helper()
		var data []byte
		waitForPrivateFake(t, ctx, func() (bool, error) {
			var err error
			data, err = os.ReadFile(filepath.Join(world, name))
			if os.IsNotExist(err) {
				return false, nil
			}
			return err == nil, err
		})
		return string(data)
	}
	appPID, err := strconv.Atoi(readFile("ready"))
	if err != nil || appPID <= 1 {
		t.Fatalf("app-server PID = %d: %v", appPID, err)
	}
	t.Cleanup(func() { _ = os.WriteFile(filepath.Join(world, "stop"), nil, 0600) })
	incumbent := exec.CommandContext(ctx, "/bin/sleep", "60")
	incumbent.Dir, incumbent.Env = world, env
	if err := clitest.Start(incumbent); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if incumbent.ProcessState == nil {
			_ = incumbent.Process.Kill()
			_ = incumbent.Wait()
		}
	}()
	observer := runtime.Observer{Process: process.Runner{}}
	appProcess, err := observer.Observe(ctx, appPID)
	if err != nil || appProcess.State != runtime.Alive || !appProcess.Incarnation.Valid() {
		t.Fatalf("app-server = %+v: %v", appProcess, err)
	}
	old, err := observer.Observe(ctx, incumbent.Process.Pid)
	if err != nil || old.State != runtime.Alive || !old.Incarnation.Valid() {
		t.Fatalf("incumbent = %+v: %v", old, err)
	}
	dsn := url.URL{Scheme: "file", Path: root.Database, RawQuery: "mode=rw&_pragma=busy_timeout%28100%29"}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	write := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	seed := func(name string) {
		t.Helper()
		write(`UPDATE bindings SET runtime_state='unknown',last_transition='ended',runtime_pid=?,
			runtime_start_identity=?,observed_provider_session_id=? WHERE identity_id=(SELECT id FROM identities WHERE name=?)`,
			old.Incarnation.PID, old.Incarnation.Start, session, name)
		write(`INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,runtime_mode,
			provider_session_id,driver_state_version,driver_state)
			SELECT id,'codex','codex','embedded',?,1,'{"model":"old-model"}' FROM identities WHERE name=?`, session, name)
	}
	seed("Codex Reader")
	var identity string
	if err := db.QueryRowContext(ctx, "SELECT id FROM identities WHERE name='Codex Reader'").Scan(&identity); err != nil {
		t.Fatal(err)
	}
	badge := func(pane string) string {
		return strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{"+tmux.BadgeOption+"}"))
	}
	type result struct {
		Stdout, Stderr, Badge, Document, Session, Refusal string
	}
	read := func() result {
		t.Helper()
		var row result
		// Normalise generated timestamps and process starts to their roles.
		// Keep the remaining binding and preference documents in the comparison.
		err := db.QueryRowContext(ctx, `SELECT b.observed_provider_session_id,
			COALESCE(json_remove(b.runtime_start_refusal,'$.atMs'),'null'),json_array(b.runtime_state,b.last_transition,
			CASE WHEN b.runtime_pid=? AND b.runtime_start_identity=? THEN 'old'
				WHEN b.runtime_pid=? AND b.runtime_start_identity=? THEN 'app-server' ELSE 'unexpected' END,
			b.observed_provider_session_id,b.launch_owner_pid,b.launch_owner_start_identity,b.plain_program,
			p.preferred_harness,p.remembered_harness,p.runtime_mode,p.provider_session_id,p.channel,
			p.stale_at_ms,p.resume_pending_at_ms,p.driver_state_version,
			json(json_remove(p.driver_state,'$.observed.observedAtMs')))
			FROM bindings b JOIN identity_session_preferences p ON p.identity_id=b.identity_id WHERE b.identity_id=?`,
			old.Incarnation.PID, old.Incarnation.Start, appPID, appProcess.Incarnation.Start, identity).Scan(&row.Session, &row.Refusal, &row.Document)
		if err != nil {
			t.Fatal(err)
		}
		row.Badge = badge(storedPane)
		if got := badge(appPane.PaneID); got != "" {
			t.Fatalf("the app-server pane gained a badge: %q", got)
		}
		return row
	}
	var results []result
	step := func(source, thread, model string) result {
		t.Helper()
		name := fmt.Sprintf("event-%d", len(results)+1)
		payload := map[string]string{"hook_event_name": "SessionStart", "source": source, "session_id": thread}
		if model != "" {
			payload["model"] = model
		}
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		publishFixtureFile(t, filepath.Join(world, name), body)
		readFile(name + ".done")
		row := read()
		row.Stdout = strings.ReplaceAll(readFile(name+".out"), identity, "<identity>")
		row.Stderr = readFile(name + ".err")
		results = append(results, row)
		return row
	}
	before := read()
	quiet := func(row result) {
		t.Helper()
		if row != before {
			t.Fatalf("unattributed thread changed output or state: %+v, before %+v", row, before)
		}
	}
	for _, source := range []string{"resume", "startup", "clear", "fork"} {
		quiet(step(source, foreign, "foreign-model"))
	}
	seed("Ambiguous Reader")
	for _, source := range []string{"resume", "startup", "clear", "fork"} {
		quiet(step(source, session, "ambiguous-model"))
	}
	write(`UPDATE bindings SET observed_provider_session_id=? WHERE identity_id=(SELECT id FROM identities WHERE name='Ambiguous Reader')`, foreign)
	refused := func(row result, reason, mode string) {
		t.Helper()
		if row.Session != session || row.Stdout != "" || row.Badge != before.Badge ||
			!strings.Contains(row.Stderr, "lifecycle context unavailable; continuing without context.") ||
			!strings.Contains(row.Document, `"old","`+session+`"`) ||
			!strings.Contains(row.Refusal, `"reason":"`+reason+`"`) ||
			!strings.Contains(row.Document, `"`+mode+`","`+session+`",null,null,null,1,{"model":"old-model"}`) {
			t.Fatalf("expected a fenced %s refusal: %+v", reason, row)
		}
	}
	for _, source := range []string{"resume", "startup", "clear", "fork"} {
		refused(step(source, session, "live-model"), "shared_runtime", "embedded")
	}
	setMode := func(mode string) {
		t.Helper()
		write("UPDATE identity_session_preferences SET runtime_mode=? WHERE identity_id=?", mode, identity)
	}
	setMode("shared")
	refused(step("resume", session, "live-model"), "shared_runtime", "shared")

	compactRefused := func(reason string) {
		t.Helper()
		write("UPDATE bindings SET runtime_start_refusal=NULL WHERE identity_id=?", identity)
		before := read()
		if before.Refusal != "null" {
			t.Fatalf("expected an empty refusal before Compact: %+v", before)
		}
		row := step("compact", session, "foreign-model")
		wantWarning := filepath.Base(executable) + ": lifecycle context unavailable; continuing without context.\n"
		if row.Stderr != wantWarning {
			t.Fatalf("different-incarnation Compact warning = %q, want %q", row.Stderr, wantWarning)
		}
		var refusal map[string]string
		want := map[string]string{"driver": "codex", "session": session, "reason": reason}
		if err := json.Unmarshal([]byte(row.Refusal), &refusal); err != nil || !maps.Equal(refusal, want) {
			t.Fatalf("fresh Compact refusal = %s, want %v: %v", row.Refusal, want, err)
		}
		got := row
		got.Refusal, got.Stderr = "null", ""
		if got != before {
			t.Fatalf("different-incarnation Compact changed the stored thread: got %+v, before %+v", got, before)
		}
		row.Stderr = strings.TrimPrefix(wantWarning, filepath.Base(executable))
		results[len(results)-1] = row
	}
	write("UPDATE bindings SET runtime_state='running',last_transition='started' WHERE identity_id=?", identity)
	compactRefused("shared_runtime")
	write("UPDATE bindings SET runtime_state='unknown',last_transition='ended' WHERE identity_id=?", identity)
	setMode("embedded")
	stopped, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: "/bin/kill", Env: env, Dir: world,
		Args: []string{"-STOP", strconv.Itoa(incumbent.Process.Pid)}, Timeout: time.Second, MaxOut: 4096})
	if err != nil || stopped.ExitCode != 0 {
		t.Fatalf("stop private incumbent: %+v, %v", stopped, err)
	}
	waitForPrivateFake(t, ctx, func() (bool, error) {
		identity, err := observer.Observe(ctx, old.Incarnation.PID)
		return identity.State == runtime.Suspended && identity.Incarnation == old.Incarnation, err
	})
	for _, source := range []string{"resume", "startup", "clear", "fork"} {
		refused(step(source, session, "stopped-model"), "shared_runtime", "embedded")
	}
	setMode("shared")
	refused(step("resume", session, "stopped-model"), "shared_runtime", "shared")
	compactRefused("shared_runtime")
	if err := incumbent.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = incumbent.Wait()
	if current, err := observer.Observe(ctx, old.Incarnation.PID); err != nil || current.Match(old.Incarnation) != runtime.Gone {
		t.Fatalf("incumbent was not reaped: %+v, %v", current, err)
	}
	refused(step("clear", session, "gone-model"), "admission_refused", "shared")
	compactRefused("admission_refused")
	for _, source := range []string{"resume", "compact"} {
		row := step(source, session, "shared-model")
		transition := map[string]string{"resume": "resumed", "compact": "compacted"}[source]
		if row.Session != session || row.Stderr != "" || !strings.Contains(row.Stdout, "<identity>") ||
			!strings.Contains(row.Badge, "fg=green") ||
			!strings.Contains(row.Document, `["running","`+transition+`","app-server","`+session+`"`) ||
			!strings.Contains(row.Document, `"shared","`+session+`"`) {
			t.Fatalf("shared %s did not settle on the stored pane: %+v", source, row)
		}
	}
	startInPlace := func(source, transition string) {
		t.Helper()
		row := step(source, session, "")
		if row.Session != session || row.Stderr != "" || !strings.Contains(row.Stdout, "<identity>") ||
			!strings.Contains(row.Badge, "fg=green") ||
			!strings.Contains(row.Document, `["running","`+transition+`","app-server","`+session+`"`) ||
			!strings.Contains(row.Document, `"shared","`+session+`",null,null,null,1,{"model":"shared-model"}`) {
			t.Fatalf("shared %s did not preserve the thread and model on the stored pane: %+v", source, row)
		}
	}
	for _, mode := range []string{"embedded", "legacy"} {
		for _, row := range []struct{ source, transition string }{
			{"resume", "resumed"}, {"startup", "started"}, {"fork", "forked"},
			{"clear", "cleared"}, {"compact", "compacted"},
		} {
			setMode(mode)
			startInPlace(row.source, row.transition)
		}
	}
	startInPlace("resume", "resumed")
	write("UPDATE bindings SET runtime_state='unknown',last_transition='ended' WHERE identity_id=?", identity)
	startInPlace("resume", "resumed")
	startInPlace("startup", "started")
	startInPlace("fork", "forked")
	startInPlace("clear", "cleared")
	write("UPDATE bindings SET runtime_state='unknown',last_transition='ended' WHERE identity_id=?", identity)
	startInPlace("clear", "cleared")
	write("UPDATE bindings SET runtime_state='ended',last_transition='ended' WHERE identity_id=?", identity)
	beforeEnded := read()
	for _, source := range []string{"resume", "startup", "clear", "fork"} {
		ended := step(source, session, "")
		if ended.Session != session || ended.Stdout != "" || ended.Badge != beforeEnded.Badge ||
			!strings.Contains(ended.Stderr, "lifecycle context unavailable; continuing without context.") ||
			!strings.Contains(ended.Refusal, `"reason":"admission_refused"`) ||
			!strings.Contains(ended.Document, `["ended","ended","app-server","`+session+`"`) ||
			!strings.Contains(ended.Document, `"shared","`+session+`",null,null,null,1,{"model":"shared-model"}`) {
			t.Fatalf("same-process %s changed an ended runtime: %+v", source, ended)
		}
	}
	for _, row := range []struct{ source, transition string }{{"startup", "started"}, {"fork", "forked"}} {
		write(`UPDATE bindings SET runtime_state='unknown',last_transition='ended',runtime_pid=?,
			runtime_start_identity=?,runtime_start_refusal=NULL WHERE identity_id=?`, old.Incarnation.PID, old.Incarnation.Start, identity)
		setMode("embedded")
		startInPlace(row.source, row.transition)
	}
	data, err := json.Marshal(results)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
