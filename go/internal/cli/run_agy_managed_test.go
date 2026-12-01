//go:build darwin || linux

package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestManagedAgyLaunchMatchesNative(t *testing.T) {
	world := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	goBinary := filepath.Join(world, flavor.Binary)
	fake := filepath.Join(world, "agy")
	buildPrivateFixture(t, ctx, goBinary, "../../cmd/tmt-go")
	buildPrivateFixture(t, ctx, fake, "../../test/fixtures/fakeprovider")
	var goRows string
	t.Run("Go", func(t *testing.T) {
		goRows = managedAgyLaunch(t, ctx, world, goBinary, flavor.EnvHome, hookLaunchEnv, fake)
	})
	t.Run("Rust", func(t *testing.T) {
		native := os.Getenv("TMT_GO_PARITY_NATIVE")
		if !flavor.NativeCompatible || native == "" {
			t.Skip("nativecompat and configured native oracle required")
		}
		nativeRows := managedAgyLaunch(t, ctx, world, native, "TMT_HOME", "TMT_LAUNCH_OBSERVATION", fake)
		if goRows != nativeRows {
			t.Fatalf("managed startup rows differ\nGo:   %s\nRust: %s", goRows, nativeRows)
		}
	})
}

func managedAgyLaunch(t *testing.T, ctx context.Context, world, executable, rootKey, scope, fake string) string {
	t.Helper()
	private := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(private, "state"))
	server := tmuxtest.Start(t)
	env := append(tmuxtest.GuardEnv(), "HOME="+filepath.Join(private, "home"),
		"XDG_CONFIG_HOME="+filepath.Join(private, "config"), rootKey+"="+root.Dir,
		"PATH="+world+":"+clitest.ToolPath)
	fixture := filepath.Join(private, "fixture")
	if err := os.Mkdir(fixture, 0700); err != nil {
		t.Fatal(err)
	}
	status := filepath.Join(private, "status")
	diagnostics := filepath.Join(private, "diagnostics")
	// The provider fixture is found by PATH before the provider blocker. The
	// launched fixture records the exact path rather than only its basename.
	script := "export " + core.CommandWord("TMT_GO_AGY_DIGEST_FIXTURE="+fixture) +
		" " + core.CommandWord("TMT_GO_AGY_MANAGED_SCOPE="+scope) +
		" " + core.CommandWord("TMT_EXECUTABLE="+executable) +
		" " + core.CommandWord("ANTIGRAVITY_APP_DATA_DIR="+filepath.Join(private, "agy-home")) + "; " +
		"/bin/stty -echo && " + core.CommandWord(executable) +
		" run --host tmux --no-channel --save -- Member agy --project update -- " +
		core.CommandWord("initial prompt") + " 2>" + core.CommandWord(diagnostics) +
		`; printf '%s\n' "$?" > ` + core.CommandWord(status) + "; IFS= read -r ignored"
	options := append([]string{"new-window", "-d", "-t", "=t:", "-P", "-F", "#{pane_id}"}, clitest.PaneEnvironment(t, env)...)
	pane := strings.TrimSpace(server.Run(append(options, "/bin/sh -c "+core.CommandWord(script))...))
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("pane:\n%s", server.Run("capture-pane", "-p", "-t", pane))
			raw, _ := os.ReadFile(diagnostics)
			t.Logf("diagnostics: %s", raw)
		}
	})
	read := func(name string) string {
		t.Helper()
		var data []byte
		waitForPrivateFake(t, ctx, func() (bool, error) {
			raw, err := os.ReadFile(filepath.Join(fixture, name))
			if os.IsNotExist(err) {
				if result, statusErr := os.ReadFile(status); statusErr == nil && len(result) != 0 {
					t.Fatalf("Antigravity exited before %s: %q", name, result)
				}
				return false, nil
			}
			data = raw
			return err == nil, err
		})
		return string(data)
	}
	send := func(stage string) {
		t.Helper()
		server.Run("send-keys", "-t", pane, "-l", stage)
		server.Run("send-keys", "-t", pane, "Enter")
	}
	pid := read("provider-ready")
	var args []string
	wantPath, err := filepath.EvalSymlinks(fake)
	if err != nil {
		t.Fatal(err)
	}
	rawArgs := read("argv")
	if err := json.Unmarshal([]byte(rawArgs), &args); err != nil || len(args) == 0 {
		t.Fatalf("fake Antigravity argv = %s: %v", rawArgs, err)
	}
	actualPath, err := filepath.EvalSymlinks(args[0])
	wantArgs := []string{"--project", "update", "--add-dir", root.Dir, "--", "initial prompt"}
	if err != nil || actualPath != wantPath || !reflect.DeepEqual(args[1:], wantArgs) {
		t.Fatalf("Antigravity launch = %q: %v, want executable %s and args %q", args, err, wantPath, wantArgs)
	}

	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, "PRAGMA busy_timeout=1000"); err != nil {
		t.Fatal(err)
	}
	snapshot := func() string {
		t.Helper()
		var rows string
		err := db.QueryRowContext(ctx, `SELECT json_array(
			b.runtime_state,b.last_transition,b.observed_provider_session_id,
			CAST(b.runtime_pid AS TEXT)=?,b.runtime_start_identity IS NOT NULL,
			b.launch_owner_pid IS NOT NULL,b.launch_owner_start_identity IS NOT NULL,
			p.preferred_harness,p.channel,p.remembered_harness,p.runtime_mode,p.provider_session_id,
			p.driver_state_version,json_remove(p.driver_state,'$.observed.observedAtMs','$.noStartupIdle.pid','$.noStartupIdle.start'),
			COALESCE(json_extract(p.driver_state,'$.noStartupIdle.pid')=b.runtime_pid AND
			json_extract(p.driver_state,'$.noStartupIdle.start')=b.runtime_start_identity,0),
			l.status,l.step,l.reason,l.provider_pid,l.provider_session)
			FROM identities i JOIN bindings b ON b.identity_id=i.id
			JOIN launch_observations l ON l.binding_id=b.id
			LEFT JOIN identity_session_preferences p ON p.identity_id=i.id`, pid).Scan(&rows)
		if err == sql.ErrNoRows {
			return ""
		}
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	const sessionless = `["running","started",null,1,1,1,1,"agy",0,null,null,null,null,null,0,"intent","input","not_admitted",null,null]`
	waitForPrivateFake(t, ctx, func() (bool, error) {
		return snapshot() == sessionless, nil
	})
	send("managed-forged")
	if got := read("managed-forged"); got != "{}" || snapshot() != sessionless {
		t.Fatalf("forged scope changed sessionless foreground: %q %s", got, snapshot())
	}
	send("startup")
	if got := read("startup"); !strings.Contains(got, "systemMessage") || !strings.Contains(got, "Member") {
		t.Fatalf("late Antigravity startup context = %q", got)
	}
	running := snapshot()
	if !strings.Contains(running, `"running","started","agy-fixture-session",1,1,1,1,"agy",0,"agy","default","agy-fixture-session",6`) ||
		!strings.Contains(running, `"noStartupIdle":{"session":"agy-fixture-session"}`) ||
		!strings.Contains(running, `1,"admitted",null,null,null,null`) ||
		strings.Contains(running, "activity") {
		t.Fatalf("learned Antigravity rows or initial activity = %s", running)
	}
	send("quit")
	waitForPrivateFake(t, ctx, func() (bool, error) {
		raw, err := os.ReadFile(status)
		if os.IsNotExist(err) {
			return false, nil
		}
		if err == nil && string(raw) != "0\n" {
			t.Fatalf("Antigravity exit = %q", raw)
		}
		return err == nil, err
	})
	ended := snapshot()
	wantEnded := strings.NewReplacer(`"running","started"`, `"ended","ended"`, `"admitted"`, `"settled"`).Replace(running)
	if ended != wantEnded {
		t.Fatalf("Antigravity exit changed the wrong rows: %s", ended)
	}
	return sessionless + "\n" + running + "\n" + ended
}
