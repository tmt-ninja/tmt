package cli

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/providerblock"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// TestBindRecoversADeadPublishersReservationLikeNative pins native reserve
// (binding/operations.rs:540-569) on both arms in a private tmux pane: a
// publisher that died between reserving and publishing leaves a reservation
// whose lease has not run out. Native finishes it and binds at once, for
// the pane's own reservation (no marker on the pane) and for a reservation
// of the same identity for another pane. The stale row is seeded in the
// store on each arm, with the exact server and pane a real bind recorded.
func TestBindRecoversADeadPublishersReservationLikeNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 180*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tmuxPath, filepath.Join(bin, "tmux")); err != nil {
		t.Fatal(err)
	}
	type runtimeCase struct{ name, executable string }
	runtimes := []runtimeCase{{"go", launcher}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native})
	}
	for _, scenario := range []string{"pane", "identity elsewhere"} {
		results := map[string]string{}
		for _, rt := range runtimes {
			results[rt.name] = staleReservationOutcome(t, ctx, bin, rt.executable, scenario)
			t.Logf("%s, %s: %s", scenario, rt.name, results[rt.name])
		}
		// The bind succeeds, one binding is stored and no reservation is left.
		if got := results["go"]; !strings.HasPrefix(got, "status=0 ") || !strings.HasSuffix(got, " bindings=1 reservations=0") {
			t.Errorf("%s: Go did not recover: %s", scenario, got)
		}
		if native, ok := results["native"]; ok && native != results["go"] {
			t.Errorf("%s\nGo:     %s\nnative: %s", scenario, results["go"], native)
		}
	}
}

func staleReservationOutcome(t *testing.T, ctx context.Context, bin, executable, scenario string) string {
	t.Helper()
	server := tmuxtest.Start(t)
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	env := append(tmuxtest.GuardEnv(), "HOME="+world, flavor.EnvHome+"="+root.Dir, "PATH="+bin+":"+clitest.ToolPath)
	if flavor.NativeCompatible {
		env = append(env, "TMT_HOME="+root.Dir)
	}
	panePath, err := providerblock.Guard(bin + ":" + clitest.ToolPath)
	if err != nil {
		t.Fatal(err)
	}
	// The contender binds another name on the reserved pane, or the reserved
	// identity's own name while its reservation names another pane.
	contender := "Other"
	if scenario == "identity elsewhere" {
		contender = "Warm"
	}
	steps := filepath.Join(world, "step")
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "bind", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$3"; export PATH
"$1" name Warm -s > "$2.warm" 2>&1; printf '%s\n' "$?" > "$2.warm.status.tmp"; mv "$2.warm.status.tmp" "$2.warm.status"
until [ -e "$2.unbind.go" ]; do sleep 0.05; done
"$1" unbind > "$2.unbind" 2>&1; printf '%s\n' "$?" > "$2.unbind.status.tmp"; mv "$2.unbind.status.tmp" "$2.unbind.status"
/bin/sh -c 'printf "%s\n" "$$"' > "$2.dead.tmp"; mv "$2.dead.tmp" "$2.dead"
: > "$2.unbound"
until [ -e "$2.bind.go" ]; do sleep 0.05; done
"$1" name "$4" --json > "$2.bind.out" 2> "$2.bind.err"; printf '%s\n' "$?" > "$2.bind.status.tmp"; mv "$2.bind.status.tmp" "$2.bind.status"
IFS= read -r keep
`, "fixture", executable, steps, panePath, contender},
			Env: clitest.RequireEnvironment(t, env)}})
	if err != nil {
		t.Fatal(err)
	}
	wait := func(path, what string) string {
		t.Helper()
		deadline := time.Now().Add(60 * time.Second)
		for {
			if data, err := os.ReadFile(path); err == nil {
				return strings.TrimSpace(string(data))
			}
			if ctx.Err() != nil || time.Now().After(deadline) {
				t.Fatalf("%s: %s never happened: %q", filepath.Base(executable), what,
					server.Run("capture-pane", "-p", "-t", pane.PaneID))
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	if status := wait(steps+".warm.status", "the first bind"); status != "0" {
		out, _ := os.ReadFile(steps + ".warm")
		t.Fatalf("%s: first bind status %s: %s", filepath.Base(executable), status, out)
	}
	// The exact server and pane a real bind recorded.
	var identity, serverID, socket, serverStart, paneID string
	var serverPID, panePID int64
	queryStore(t, root, false, func(db *sql.DB) error {
		return db.QueryRowContext(ctx, `SELECT identity_id, server_id, socket_path, server_pid, server_start_time, pane_id, pane_pid
			FROM bindings`).Scan(&identity, &serverID, &socket, &serverPID, &serverStart, &paneID, &panePID)
	})
	if err := os.WriteFile(steps+".unbind.go", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	wait(steps+".unbound", "the unbind")
	if status := wait(steps+".unbind.status", "the unbind status"); status != "0" {
		out, _ := os.ReadFile(steps + ".unbind")
		t.Fatalf("%s: unbind status %s: %s", filepath.Base(executable), status, out)
	}
	// A publisher that is gone: a shell that printed its PID and exited,
	// under a start no live process has. The lease has ten minutes left.
	dead, err := strconv.ParseInt(wait(steps+".dead", "the dead publisher PID"), 10, 64)
	if err != nil || dead <= 1 {
		t.Fatalf("dead publisher PID: %v", err)
	}
	reservedPane := paneID
	if scenario == "identity elsewhere" {
		reservedPane = "%999"
	}
	now := time.Now().UnixMilli()
	queryStore(t, root, true, func(db *sql.DB) error {
		_, err := db.ExecContext(ctx, `INSERT INTO binding_reservations(target_binding_id,identity_id,transport,server_id,socket_path,
			server_pid,server_start_time,pane_id,pane_pid,publisher_pid,publisher_start,created_at_ms,expires_at_ms)
			VALUES ('77777777-7777-4777-8777-777777777777',?,'tmux',?,?,?,?,?,?,?,'ps-v1:Thu Jan 1 00:00:01 1970',?,?)`,
			identity, serverID, socket, serverPID, serverStart, reservedPane, panePID, dead, now-1000, now+600_000)
		return err
	})
	if err := os.WriteFile(steps+".bind.go", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	status := wait(steps+".bind.status", "the contending bind")
	read := func(path string) string {
		data, _ := os.ReadFile(path)
		// Each arm has its own private tmux server; its socket path, which
		// the pane-border hint names, is the one test-chosen value masked.
		text := strings.ReplaceAll(strings.TrimSpace(string(data)), server.Socket, "<socket>")
		text = strings.ReplaceAll(text, filepath.Base(executable)+" ", "<tmt> ")
		return strings.ReplaceAll(text, "\n", "\\n")
	}
	var bindings, reservations int
	queryStore(t, root, false, func(db *sql.DB) error {
		return db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM bindings), (SELECT count(*) FROM binding_reservations)`).
			Scan(&bindings, &reservations)
	})
	// The JSON document carries generated IDs; its error code, or a bound
	// result, is what the arms share.
	outcome := "bound"
	if document := read(steps + ".bind.out"); strings.Contains(document, `"error"`) {
		outcome = document
	}
	return fmt.Sprintf("status=%s %s stderr=%q bindings=%d reservations=%d", status, outcome, read(steps+".bind.err"), bindings, reservations)
}

// queryStore opens the fixture's database between the pane's commands.
func queryStore(t *testing.T, root home.Root, write bool, use func(*sql.DB) error) {
	t.Helper()
	dsn := storagetest.ReadOnlyOracleDSN(root.Database)
	if write {
		dsn = (&url.URL{Scheme: "file", Path: root.Database, RawQuery: "mode=rw&_pragma=busy_timeout(5000)"}).String()
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := use(db); err != nil {
		t.Fatal(err)
	}
}
