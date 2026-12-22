package cli

import (
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// builtInOwner ends the built-in supervisor of one test member by exact PID.
//
// The supervisor detaches from the test and keeps the member's terminal after
// its program ends, and `rm --force` refuses a running agent, so a test that
// fails mid-scenario must end the process itself. A killed test process runs
// no cleanup; for it a watchdog holds the PID and signals it when the pipe
// from the test closes.
type builtInOwner struct {
	w          *cliProcessWorld
	name       string
	supervisor int64
	watchdog   *exec.Cmd
	pipe       io.WriteCloser
}

// ownBuiltInMember takes a caller of the member's world and must be called
// before the member is launched. Call record
// from the scenario's first checkpoint, once the member is bound.
func ownBuiltInMember(t *testing.T, w *cliProcessWorld, name string) *builtInOwner {
	t.Helper()
	watchdog := exec.Command("/bin/sh", "-c",
		`pids=; while read -r pid; do pids="$pids $pid"; done; for pid in $pids; do kill "$pid"; done`)
	watchdog.Env = []string{"PATH=" + clitest.ToolPath, "HOME=" + w.sandbox, flavor.EnvHome + "=" + w.root}
	pipe, err := watchdog.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := clitest.Start(watchdog); err != nil {
		t.Fatal(err)
	}
	owner := &builtInOwner{w: w, name: name, watchdog: watchdog, pipe: pipe}
	t.Cleanup(func() { owner.end(t) })
	return owner
}

// record learns the supervisor's PID from the member's binding.
func (o *builtInOwner) record() {
	o.w.t.Helper()
	if o.supervisor != 0 {
		return
	}
	rows := o.w.rows("SELECT b.server_pid AS pid FROM bindings b JOIN identities i ON i.id = b.identity_id WHERE i.name = " + sqlText(o.name))
	if len(rows) != 1 {
		return
	}
	pid, ok := rows[0]["pid"].(int64)
	if !ok || pid <= 1 {
		o.w.t.Fatalf("%s binding names no supervisor: %v", o.name, rows)
	}
	o.supervisor = pid
	if _, err := io.WriteString(o.pipe, strconv.FormatInt(pid, 10)+"\n"); err != nil {
		o.w.t.Fatal(err)
	}
}

func (o *builtInOwner) end(t *testing.T) {
	// The watchdog is only for a test that never gets here.
	defer func() {
		_ = o.watchdog.Process.Kill()
		_ = o.watchdog.Wait()
	}()
	// Nothing of the member's terminal may stay under the state root.
	defer func() {
		if sockets, _ := filepath.Glob(filepath.Join(o.w.root, "pty", "*.sock")); len(sockets) != 0 {
			t.Errorf("built-in terminals left open: %v", sockets)
		}
	}()
	o.record()
	// Removing the member closes its terminal and removes its socket. It is
	// refused while the agent runs, so stop that first; a member with no
	// recorded session cannot be stopped and is removed as it is.
	if len(o.w.rows("SELECT id FROM identities WHERE name = "+sqlText(o.name)+" AND retired_at_ms IS NULL")) != 0 {
		stopped := o.w.run("stop", o.name)
		if removed := o.w.run("rm", "--force", "--json", o.name); removed.ExitCode != 0 {
			t.Errorf("rm %s: %d %s %s; stop: %d %s", o.name, removed.ExitCode, removed.Stdout, removed.Stderr, stopped.ExitCode, stopped.Stderr)
		}
	}
	if o.supervisor == 0 || !o.w.processAlive(o.supervisor) {
		return
	}
	children := o.children()
	if killed := o.w.tool("/bin/kill", "-TERM", strconv.FormatInt(o.supervisor, 10)); killed.ExitCode != 0 {
		t.Errorf("end %s supervisor %d: %s", o.name, o.supervisor, killed.Stderr)
		return
	}
	left := append(children, o.supervisor)
	for deadline := time.Now().Add(10 * time.Second); len(left) != 0; time.Sleep(25 * time.Millisecond) {
		left = slices.DeleteFunc(left, func(pid int64) bool { return !o.w.processAlive(pid) })
		if time.Now().After(deadline) {
			t.Errorf("%s left processes %v", o.name, left)
			return
		}
	}
}

// children are the supervisor's descendants, read before it is signalled: a
// process whose parent ended can no longer be found from it.
func (o *builtInOwner) children() []int64 {
	table := o.w.tool("/bin/ps", "-A", "-o", "pid=,ppid=")
	below := map[int64][]int64{}
	for _, line := range strings.Split(string(table.Stdout), "\n") {
		if fields := strings.Fields(line); len(fields) == 2 {
			pid, _ := strconv.ParseInt(fields[0], 10, 64)
			parent, _ := strconv.ParseInt(fields[1], 10, 64)
			below[parent] = append(below[parent], pid)
		}
	}
	found := below[o.supervisor]
	for index := 0; index < len(found); index++ {
		found = append(found, below[found[index]]...)
	}
	return found
}
