//go:build darwin || linux

package cli

import (
	"context"
	"database/sql"
	"fmt"
	"os"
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

func TestPrivateAgyStartupMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	world := t.TempDir()
	fake, launcher := filepath.Join(world, "agy"), filepath.Join(world, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	buildPrivateFixture(t, ctx, fake, "../../test/fixtures/fakeprovider")
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	server := tmuxtest.Start(t)
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	native := ""
	if flavor.NativeCompatible {
		native = os.Getenv("TMT_GO_PARITY_NATIVE")
	}
	env := append(tmuxtest.GuardEnv(), "HOME="+world, flavor.EnvHome+"="+root.Dir, "PATH="+clitest.ToolPath,
		"TMT_EXECUTABLE="+launcher, "TMT_GO_AGY_DIGEST_FIXTURE="+world, "TMT_GO_AGY_NATIVE_ORACLE="+native)
	pane, err := host.Launch(ctx, ports.LaunchSpec{
		Server: server.Socket, Session: "t", Window: "agy-startup", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh",
			Args: []string{"-c", `/bin/stty -echo && "$1"; printf '\nfixture-agy-exit=%s\n' "$?"; IFS= read -r keep`, "fixture", fake},
			Env:  clitest.RequireEnvironment(t, env)},
	})
	if err != nil {
		t.Fatal(err)
	}
	readStage := func(name string) string {
		t.Helper()
		var data []byte
		waitForPrivateFake(t, ctx, func() (bool, error) {
			raw, err := os.ReadFile(filepath.Join(world, name))
			if os.IsNotExist(err) {
				return false, nil
			}
			data = raw
			return err == nil, err
		})
		return string(data)
	}
	send := func(stage string) {
		t.Helper()
		server.Run("send-keys", "-t", pane.PaneID, "-l", stage)
		server.Run("send-keys", "-t", pane.PaneID, "Enter")
	}
	readStage("provider-ready")
	if _, err := host.EnsureServerID(ctx, pane.Server); err != nil {
		t.Fatal(err)
	}
	probe, err := host.ProbeBinding(ctx, pane)
	if err != nil || probe.State != core.EndpointProbeLive || len(probe.Panes) != 1 || probe.Panes[0].Incarnation == nil {
		t.Fatalf("private pane probe = %+v, %v", probe, err)
	}
	identity := core.Identity{ID: "44444444-4444-4444-8444-444444444444", Name: "Worker", CanonicalName: "worker", Lifetime: core.LifetimeSaved}
	binding := core.Binding{ID: "77777777-7777-4777-8777-777777777777", IdentityID: identity.ID,
		Server: probe.Server, PaneID: pane.PaneID, PanePID: probe.Panes[0].PID, PaneIncarnation: probe.Panes[0].Incarnation}
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		return tx.Identities().Insert(identity, hookNowMs())
	}); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	execSQL := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatal(err)
		}
	}
	execSQL(`INSERT INTO bindings(id,identity_id,transport,pane_id,server_id,socket_path,server_pid,server_start_time,
		pane_pid,pane_incarnation,bound_at,last_verified_at) VALUES (?,?,'tmux',?,?,?,?,?,?,?,'2100','2100')`,
		binding.ID, identity.ID, pane.PaneID, binding.Server.ID, binding.Server.Socket, binding.Server.PID,
		binding.Server.StartTime, binding.PanePID, *binding.PaneIncarnation)
	if published, err := host.PublishBinding(ctx, binding, identity); err != nil || !published {
		t.Fatalf("private binding marker = %t, %v", published, err)
	}
	forged, err := clitest.RunSpec(ctx, ports.ProcessSpec{
		Path: launcher, Args: []string{"__hook", "agy"}, Dir: world,
		Env:   append(env, fmt.Sprintf("TMUX=%s,%d,0", server.Socket, binding.Server.PID), "TMUX_PANE="+pane.PaneID),
		Stdin: []byte(`{"conversationId":"agy-fixture-session","hookEventName":"SessionStart"}`), Timeout: 3 * time.Second, MaxOut: 4096,
	})
	if err != nil || forged.ExitCode != 0 || len(forged.Stdout) != 0 {
		t.Fatalf("forged callback: %+v, %v", forged, err)
	}
	var count int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM identity_session_preferences").Scan(&count); err != nil || count != 0 {
		t.Fatalf("forged callback wrote %d preference rows: %v", count, err)
	}

	type result struct{ output, binding, prefs, modelDocument string }
	run := func(stage string) result {
		t.Helper()
		start := hookNowMs()
		send(stage)
		got := result{output: readStage(stage)}
		if !strings.HasPrefix(got.output, `{"injectSteps":[{"systemMessage":{"systemMessage":`) ||
			!strings.Contains(got.output, string(identity.ID)) {
			t.Fatalf("%s context = %q", stage, got.output)
		}
		if err := db.QueryRowContext(ctx, `SELECT json_array(id,identity_id,transport,pane_id,server_id,socket_path,
			server_pid,server_start_time,pane_pid,pane_incarnation,bound_at,last_verified_at,runtime_state,last_transition,
			runtime_pid,runtime_start_identity,observed_provider_session_id,launch_owner_pid,launch_owner_start_identity,
			runtime_start_refusal,plain_program) FROM bindings WHERE id=?`, binding.ID).Scan(&got.binding); err != nil {
			t.Fatal(err)
		}
		var stamp uint64
		if err := db.QueryRowContext(ctx, `SELECT json_array(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,
			driver_state_version,stale_at_ms,resume_pending_at_ms,channel), driver_state,
			json_extract(driver_state,'$.observed.observedAtMs') FROM identity_session_preferences WHERE identity_id=?`, identity.ID).
			Scan(&got.prefs, &got.modelDocument, &stamp); err != nil || stamp < start || stamp > hookNowMs() {
			t.Fatalf("%s preferences = %q, timestamp = %d, %v", stage, got.prefs, stamp, err)
		}
		// The same live process is used by both binaries. Only the wall-clock
		// observation differs, so compare the rest of the persisted JSON bytes.
		stampToken := fmt.Sprintf(`"observedAtMs":%d`, stamp)
		if strings.Count(got.modelDocument, stampToken) != 1 {
			t.Fatalf("%s stored observation bytes = %q", stage, got.modelDocument)
		}
		got.modelDocument = strings.Replace(got.modelDocument, stampToken, `"observedAtMs":0`, 1)
		return got
	}
	got := run("startup")
	if !strings.Contains(got.binding, `"running","started"`) ||
		!strings.Contains(got.prefs, `"agy","agy","default","agy-fixture-session"`) ||
		got.modelDocument != `{"model":"gemini-2.5-pro-high","observed":{"model":"gemini-2.5-pro-high","observedAtMs":0}}` {
		t.Fatalf("started binding = %s, preferences = %s, model = %s", got.binding, got.prefs, got.modelDocument)
	}
	if native != "" {
		execSQL(`UPDATE bindings SET runtime_state='unknown',last_transition=NULL,runtime_pid=NULL,runtime_start_identity=NULL,
			observed_provider_session_id=NULL WHERE id=?`, binding.ID)
		execSQL("DELETE FROM identity_session_preferences WHERE identity_id=?", identity.ID)
		want := run("native-startup")
		if got != want {
			t.Fatalf("Go startup = %+v\nnative startup = %+v", got, want)
		}
		t.Log("native startup output, binding and preferences matched")
	} else {
		t.Log("native pair not run: nativecompat and configured native oracle required")
	}
	send("quit")
	waitForPrivateFake(t, ctx, func() (bool, error) {
		return strings.Contains(server.Run("capture-pane", "-p", "-t", pane.PaneID), "fixture-agy-exit=0\n"), nil
	})
}
