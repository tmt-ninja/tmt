//go:build darwin || linux

package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/providerblock"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// busyWorld is a computer that is too busy to record an agent in the launch's
// first time for it (#9066).
type busyWorld struct {
	t                       *testing.T
	ctx                     context.Context
	dir, executable, stderr string
	path, plainPath         string
	server                  *tmuxtest.Server
	root                    home.Root
	host                    tmux.Client
	env                     []string
}

func newBusyWorld(t *testing.T, ctx context.Context, scripts map[string]string) *busyWorld {
	t.Helper()
	dir := t.TempDir()
	bin, fakes, plain := filepath.Join(dir, "bin"), filepath.Join(dir, "fakes"), filepath.Join(dir, "plain")
	for _, name := range []string{bin, fakes, plain} {
		if err := os.Mkdir(name, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	w := &busyWorld{t: t, ctx: ctx, dir: dir, executable: filepath.Join(bin, flavor.Binary), stderr: filepath.Join(dir, "stderr"),
		server: tmuxtest.Start(t), root: storagetest.Seed(t, filepath.Join(dir, "state"))}
	buildPrivateFixture(t, ctx, w.executable, "../../cmd/tmt")
	for name, script := range scripts {
		script = strings.ReplaceAll(script, "$W", dir)
		if err := os.WriteFile(filepath.Join(fakes, name), []byte("#!/bin/sh\n"+script), 0o700); err != nil {
			t.Fatal(err)
		}
		if name == "claude" {
			if err := os.WriteFile(filepath.Join(plain, name), []byte("#!/bin/sh\n"+script), 0o700); err != nil {
				t.Fatal(err)
			}
		}
	}
	var err error
	if w.host, err = newTmuxClient(); err != nil {
		t.Fatal(err)
	}
	if w.path, err = providerblock.Guard(fakes + ":" + bin + ":" + clitest.ToolPath); err != nil {
		t.Fatal(err)
	}
	if w.plainPath, err = providerblock.Guard(plain + ":" + bin + ":" + clitest.ToolPath); err != nil {
		t.Fatal(err)
	}
	w.env = append(tmuxtest.GuardEnv(), "HOME="+dir, flavor.EnvHome+"="+w.root.Dir,
		"TMT_EXECUTABLE="+w.executable, "XDG_CONFIG_HOME="+filepath.Join(dir, "config"),
		"CLAUDE_CONFIG_DIR="+filepath.Join(dir, "claude-config"))
	return w
}

// start opens a pane that adds the member, waits for the go file and runs its agent.
func (w *busyWorld) start(name string) ports.PaneRef {
	w.t.Helper()
	pane, err := w.host.Launch(w.ctx, ports.LaunchSpec{Server: w.server.Socket, Session: "t-" + name, Window: name, Dir: w.dir,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$5"; export PATH
"$1" add "$TMUX_PANE" "$2" -s --json > "$3.$2.add" 2>&1 || exit 1
: > "$3.$2.added"
while [ ! -e "$4" ]; do sleep 0.1; done
"$1" run "$2" claude 2> "$3.$2"
: > "$3.$2.left"
IFS= read -r keep
`, "fixture", w.executable, name, w.stderr, filepath.Join(w.dir, "go"), w.path},
			Env: clitest.RequireEnvironment(w.t, append(w.env, "PATH="+w.plainPath))}})
	if err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() {
		// Each launch writes to the store until it has left.
		if err := os.WriteFile(filepath.Join(w.dir, "over"), nil, 0o600); err != nil {
			w.t.Error(err)
		}
		for end := time.Now().Add(15 * time.Second); w.exists("go") == 1 && w.exists("stderr."+name+".left") == 0; time.Sleep(50 * time.Millisecond) {
			if time.Now().After(end) {
				w.t.Errorf("the launch of %s did not end", name)
				return
			}
		}
	})
	return pane
}

func (w *busyWorld) launch() {
	w.t.Helper()
	if err := os.WriteFile(filepath.Join(w.dir, "go"), nil, 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *busyWorld) waitFor(what string, within time.Duration, done func() bool) {
	w.t.Helper()
	for end := time.Now().Add(within); !done(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) || w.ctx.Err() != nil {
			files, _ := filepath.Glob(w.stderr + ".*")
			for _, file := range files[:min(len(files), 6)] {
				said, _ := os.ReadFile(file)
				w.t.Logf("%s: %s", filepath.Base(file), said)
			}
			w.t.Fatalf("not in time: %s", what)
		}
	}
}

func (w *busyWorld) exists(pattern string) int {
	found, _ := filepath.Glob(filepath.Join(w.dir, pattern))
	return len(found)
}

func (w *busyWorld) said(name string) string {
	said, _ := os.ReadFile(w.stderr + "." + name)
	return string(said)
}

func (w *busyWorld) tmt(args ...string) (string, int) {
	w.t.Helper()
	command := exec.CommandContext(w.ctx, w.executable, args...)
	command.Dir, command.Env = w.dir, clitest.RequireEnvironment(w.t, append(w.env, "PATH="+w.plainPath))
	out, err := clitest.CombinedOutput(command)
	if err != nil && command.ProcessState == nil {
		w.t.Fatal(err)
	}
	return string(out), command.ProcessState.ExitCode()
}

// tmux answers more slowly than the launch's first time to record its agent.
// The agent runs, so its record comes later. Until then nobody is told to start
// the member a second time.
func TestALaunchRecordsItsAgentAfterABusyStart(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	// Until the agent has run for 6 s, each tmux call takes longer than
	// foregroundStartupBudget.
	w := newBusyWorld(t, ctx, map[string]string{
		"claude": ": > $W/up\nsleep 6\n: > $W/calm\nwhile [ ! -e $W/over ]; do sleep 0.2; done\n",
		"tmux":   "[ -e $W/go ] && [ ! -e $W/calm ] && sleep 3.3\nPATH='" + clitest.ToolPath + "' exec tmux \"$@\"\n",
	})
	w.start("Busy")
	w.waitFor("the member is added", 20*time.Second, func() bool { return w.exists("stderr.Busy.added") == 1 })
	w.launch()
	w.waitFor("the agent runs", 60*time.Second, func() bool { return w.exists("up") == 1 })
	time.Sleep(foregroundStartupBudget)
	var listed struct {
		Identities []struct {
			Starting bool `json:"starting"`
		} `json:"identities"`
	}
	out, _ := w.tmt("ls", "--json")
	if row := exitedLaunchRowOf(t, ctx, w.root, "busy", ""); w.exists("calm") == 0 && strings.HasPrefix(row, "running/") {
		t.Fatalf("the agent was recorded in the first time, so this proves nothing: %s", row)
	}
	if err := json.Unmarshal([]byte(out), &listed); err != nil || len(listed.Identities) != 1 || !listed.Identities[0].Starting {
		t.Errorf("tmt ls does not say that the member is starting: %v %s", err, out)
	}
	if out, _ := w.tmt("ls"); strings.Contains(out, "tmt resume") || !strings.Contains(out, "agent not recorded yet") {
		t.Errorf("tmt ls says: %s", out)
	}
	w.waitFor("the late record", 40*time.Second, func() bool {
		return strings.HasPrefix(exitedLaunchRowOf(t, ctx, w.root, "busy", ""), "running/")
	})
	if row := exitedLaunchRowOf(t, ctx, w.root, "busy", ""); !strings.Contains(row, "/runtime=true/") || !strings.Contains(row, "/owner=true/") {
		t.Errorf("the late record is %s", row)
	}
	if said := w.said("Busy"); strings.Contains(said, "recorded") {
		t.Errorf("the launch gave up in between: %s", said)
	}
}

// Another command writes to the store for longer than the launch's first time
// while a whole team starts.
func TestAWholeTeamIsRecordedAfterABusyStore(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Second)
	defer cancel()
	const members = 30
	w := newBusyWorld(t, ctx, map[string]string{"claude": ": > $W/up.$$\nwhile [ ! -e $W/over ]; do sleep 0.2; done\n"})
	for n := range members {
		w.start(fmt.Sprintf("M%02d", n))
	}
	w.waitFor("all members are added", 60*time.Second, func() bool { return w.exists("stderr.*.added") == members })
	db, err := sql.Open("sqlite", w.root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	w.launch()
	w.waitFor("the first agents run", 40*time.Second, func() bool { return w.exists("up.*") >= 1 })
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if _, err = conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err == nil {
			break
		} else if time.Now().After(end) {
			t.Fatal(err)
		}
	}
	recorded := func() (count int) {
		if err := conn.QueryRowContext(ctx, "SELECT count(*) FROM bindings WHERE runtime_state='running'").Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	// Longer than one wait for the store too, so that starts which have no agent
	// yet have to try again.
	time.Sleep(6500 * time.Millisecond)
	before, ran := recorded(), w.exists("up.*")
	if _, err := conn.ExecContext(ctx, "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	t.Logf("while the store was held %d agents ran, and %d were recorded", ran, before)
	if ran == before && ran == members {
		t.Errorf("nothing had to wait, so this proves nothing")
	}
	var last int
	for end := time.Now().Add(40 * time.Second); last != members; time.Sleep(200 * time.Millisecond) {
		if last = recorded(); time.Now().After(end) {
			for n := range members {
				if said := w.said(fmt.Sprintf("M%02d", n)); strings.Contains(said, "warning") || strings.Contains(said, "error") {
					t.Logf("M%02d: %s", n, said)
				}
			}
			t.Fatalf("%d of %d members are recorded, %d agents ran", last, members, w.exists("up.*"))
		}
	}
}

// An agent that ends while its record is late frees its pane at once.
func TestALateRecordDoesNotHoldUpTheExit(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	w := newBusyWorld(t, ctx, map[string]string{
		"claude": ": > $W/up\nsleep 8\n: > $W/end\n",
		"tmux":   "[ -e $W/up ] && sleep 30\n[ -e $W/go ] && sleep 3.3\nPATH='" + clitest.ToolPath + "' exec tmux \"$@\"\n",
	})
	w.start("Ends")
	w.waitFor("the member is added", 20*time.Second, func() bool { return w.exists("stderr.Ends.added") == 1 })
	w.launch()
	w.waitFor("the agent has ended", 60*time.Second, func() bool { return w.exists("end") == 1 })
	ended := time.Now()
	if marks, err := filepath.Glob(filepath.Join(w.root.Dir, "starting", "*")); err != nil || len(marks) != 0 {
		t.Errorf("the start's mark outlived the start of its agent: %v, %v", marks, err)
	}
	if row := exitedLaunchRowOf(t, ctx, w.root, "ends", ""); strings.HasPrefix(row, "running/") {
		t.Fatalf("the agent was recorded, so this proves nothing: %s", row)
	}
	w.waitFor("the launch ends", 20*time.Second, func() bool { return w.exists("stderr.Ends.left") == 1 })
	if took := time.Since(ended); took > 3*time.Second {
		t.Errorf("the pane was free only %s after the agent ended", took)
	}
}
