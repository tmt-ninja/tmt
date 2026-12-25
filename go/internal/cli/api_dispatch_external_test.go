package cli

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

const (
	dispatchFixtureSender     = "11111111-1111-4111-8111-111111111111"
	dispatchFixtureWorker     = "22222222-2222-4222-8222-222222222222"
	dispatchFixtureBinding    = "33333333-3333-4333-8333-333333333333"
	dispatchFixtureServer     = "44444444-4444-4444-8444-444444444444"
	dispatchFixtureGeneration = "55555555-5555-4555-8555-555555555555"
	dispatchFixtureSession    = "66666666-6666-4666-8666-666666666666"
)

// The only host endpoint is a private shell driver. The test process supplies
// the observed PIDs and a private fake Claude channel acknowledges the frame.
func TestExternalDispatchDriverOperations(t *testing.T) {
	if !flavor.NativeCompatible {
		t.Skip("requires the merged nativecompat build")
	}
	// The Claude socket must fit the shortest Unix path bound.
	t.Setenv("TMPDIR", "/tmp")
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	goCLI := filepath.Join(t.TempDir(), "tmt")
	buildPrivateFixture(t, ctx, goCLI, "../../cmd/tmt")
	probe, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, clitest.PaneProgram(t))
	if err != nil || probe.State != runtime.Alive || !probe.Incarnation.Valid() {
		t.Fatalf("observe private fixture process: %+v, %v", probe, err)
	}
	for _, scenario := range []struct {
		name     string
		enrolled bool
		want     []string
	}{
		{"prompt", false, []string{"snapshot", "snapshot", "prompt"}},
		{"claude", true, []string{"snapshot", "snapshot"}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			world := newExternalDispatchWorld(t, ctx, goCLI, probe.Incarnation, scenario.enrolled)
			for i := range 3 {
				world.dispatch(t, ctx, i, scenario.enrolled, scenario.want)
			}
		})
	}
}

type externalDispatchWorld struct {
	root            home.Root
	dir, bin, trace string
	env             []string
}

func newExternalDispatchWorld(t *testing.T, ctx context.Context, bin string, peer runtime.Incarnation, enrolled bool) externalDispatchWorld {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "tmt-dd-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	root := storagetest.Seed(t, filepath.Join(dir, "state"))
	socket, trace := filepath.Join(dir, "driver.sock"), filepath.Join(dir, "calls")
	env := clitest.RequireEnvironment(t, []string{"HOME=" + dir, "XDG_CONFIG_HOME=" + filepath.Join(dir, "config"),
		"TMT_HOME=" + root.Dir, "TMT_GO_HOME=" + root.Dir, "PATH=" + clitest.ToolPath, "FIXTURE_TRACE=" + trace})
	seed := func(name, body string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(name, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO identities(id,name,canonical_name,created_at,updated_at)
		VALUES(?1,'Sender','sender','1','1'),(?2,'Worker','worker','1','1');
		INSERT INTO bindings(id,identity_id,transport,pane_id,server_id,socket_path,server_pid,server_start_time,
			pane_pid,pane_incarnation,bound_at,last_verified_at,runtime_state, runtime_pid,runtime_start_identity,
			observed_provider_session_id,launch_owner_pid,launch_owner_start_identity)
		VALUES(?3,?2,'fixture','fixture_1',?4,?5,?6,?7,?6,?7,'1','1','running',?6,?7,?8,?6,?7);
		INSERT INTO host_servers(server_id,host,socket_path,server_pid,server_start_time,first_seen_at_ms)
		VALUES(?4,'fixture',?5,?6,?7,1);
		INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id)
		VALUES (?2,'claude','claude','default',?8)`,
		dispatchFixtureSender, dispatchFixtureWorker, dispatchFixtureBinding, dispatchFixtureServer, socket, peer.PID, peer.Start, dispatchFixtureSession)
	if closeErr := db.Close(); err != nil || closeErr != nil {
		t.Fatalf("fixture store: %v, close %v", err, closeErr)
	}
	marker := fmt.Sprintf(`{"name":"Worker","canonicalName":"worker","identityId":%q,"bindingId":%q,"serverId":%q,"panePid":%d}`, dispatchFixtureWorker, dispatchFixtureBinding, dispatchFixtureServer, peer.PID)
	driver := filepath.Join(dir, "fixture-driver")
	seed(driver, fmt.Sprintf(`#!/bin/sh
set -eu
[ "$1/$2" = '__tmt-driver/1' ] && [ "$TMT_DRIVER_CALL" = 1 ]
request=$(cat)
printf '%%s\n' "$3" >> "$FIXTURE_TRACE"
case "$3" in
capabilities) printf '%%s\n' '{"ok":{"protocols":[1],"kind":"host","name":"fixture","version":"0.1","ops":["server","snapshot","input","prompt"],"paneId":{"prefix":"fixture_"},"target":"fx{n}"}}' ;;
server) printf '%%s\n' '{"ok":{"server":{"socket":%q,"pid":%d,"startTime":"fixture"}}}' ;;
snapshot) printf '%%s\n' '{"ok":{"panes":[{"id":"fixture_1","target":"fx1","cwd":null,"command":"claude","panePid":%d,"suggestedName":null,"marker":%s}]}}' ;;
prompt) printf '%%s\n' '{"ok":{}}' ;;
*) exit 92 ;;
esac
`, socket, peer.PID, peer.PID, marker), 0700)
	w := externalDispatchWorld{root: root, dir: dir, bin: bin, trace: trace, env: env}
	if got, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: bin, Env: env, Dir: dir,
		Args: []string{"driver", "install", driver, "--yes", "--json"}, Timeout: 5 * time.Second, MaxOut: 8192}); err != nil || got.ExitCode != 0 {
		t.Fatalf("private driver approval: %s %s (%v)", got.Stdout, got.Stderr, err)
	}
	if enrolled {
		channelDir := channel.ClaudeDirectory(root)
		if err := os.MkdirAll(channelDir, 0700); err != nil {
			t.Fatal(err)
		}
		record := fmt.Sprintf(`{"version":1,"bindingId":%q,"identityId":%q,"generation":%q,"launchOwner":{"pid":%d,"start":%q},"claude":{"pid":%d,"start":%q}}`, dispatchFixtureBinding, dispatchFixtureWorker, dispatchFixtureGeneration, peer.PID, peer.Start, peer.PID, peer.Start)
		seed(filepath.Join(channelDir, dispatchFixtureBinding+".json"), record, 0600)
	}
	return w
}

func (w *externalDispatchWorld) dispatch(t *testing.T, ctx context.Context, i int, enrolled bool, want []string) {
	t.Helper()
	passed := t.Run(fmt.Sprintf("%s-%d", filepath.Base(w.dir), i), func(t *testing.T) {
		if err := os.WriteFile(w.trace, nil, 0600); err != nil {
			t.Fatal(err)
		}
		frame := make(chan string, 1)
		if enrolled {
			startCheckUnixAdvisory(t, ctx, filepath.Join(channel.ClaudeDirectory(w.root), dispatchFixtureBinding+".sock"), "claude", dispatchFixtureGeneration, os.Getpid(), frame)
		}
		message := fmt.Sprintf("fixture dispatch %d", i)
		body := fmt.Sprintf(`{"version":1,"operation":"dispatch.create","identity":"Sender","input":{"operationId":"77777777-7777-4777-8777-%012d","recipientIds":[%q],"message":%q}}`+"\n", i, dispatchFixtureWorker, message)
		got, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: w.bin, Env: w.env, Dir: w.dir, Args: []string{"api"}, Stdin: []byte(body), Timeout: 10 * time.Second, MaxOut: 8192})
		if err != nil || got.ExitCode != 0 || !strings.Contains(string(got.Stdout), `"acceptance":"queued"`) {
			t.Fatalf("dispatch was not queued: %s %s (%v)", got.Stdout, got.Stderr, err)
		}
		raw, err := os.ReadFile(w.trace)
		if err != nil {
			t.Fatal(err)
		}
		calls := strings.Fields(string(raw))
		if enrolled {
			select {
			case content := <-frame:
				if !strings.Contains(content, message) {
					t.Fatalf("wrong channel frame: %q", content)
				}
			default:
				t.Fatalf("no channel frame; calls=%v response=%s", calls, got.Stdout)
			}
			if slices.Contains(calls, "prompt") || slices.Contains(calls, "input") {
				t.Fatalf("channel fell back to host input: %v", calls)
			}
		} else if len(calls) == 0 || calls[len(calls)-1] != "prompt" || slices.Contains(calls, "input") {
			t.Fatalf("host did not complete the typed prompt path: %v; %s", calls, got.Stdout)
		}
		if !slices.Equal(calls, want) {
			t.Fatalf("driver operations = %v, want %v", calls, want)
		}
	})
	if !passed {
		t.FailNow()
	}
}
