//go:build linux

package cli

import (
	"context"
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

// TestRunSuspendedHoldsNoStorageMatchesNative is the Go proof of TypeScript
// run-harness.e2e.test.ts:1075 ('defers immediate terminal suspension until
// launch storage releases its close lock'), whose LD_PRELOAD gate
// (fixtures/sqlite-close-gate.c) cannot load into a CGO-free static binary.
// Native run_command closes launch storage once the program is admitted, so a
// terminal Ctrl-Z never freezes a run that still holds the database: after
// admission the run and its program hold no descriptor on the store, and a
// suspended run still holds none. Both arms run the same scenario in a
// private tmux server, under a job-control shell as TypeScript's pane is:
// without one the run's process group is orphaned and the terminal's
// SIGTSTP is discarded. Each arm must really stop the run (/proc state T)
// before its descriptors are read; tmt's own durable state is compared
// between the arms, never against a constant.
func TestRunSuspendedHoldsNoStorageMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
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
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native, "TMT_HOME"})
	}
	results := map[string]string{}
	for _, rt := range runtimes {
		results[rt.name] = runSuspendedStorageOutcome(t, ctx, rt.executable, rt.rootKey, bin)
		t.Logf("%s: %s", rt.name, results[rt.name])
	}
	if native, ok := results["native"]; ok && native != results["go"] {
		t.Fatalf("run suspended\nGo:     %s\nnative: %s", results["go"], native)
	}
}

func runSuspendedStorageOutcome(t *testing.T, ctx context.Context, executable, rootKey, bin string) string {
	t.Helper()
	server := tmuxtest.Start(t)
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	if err := os.WriteFile(filepath.Join(world, "trapper"), []byte(plainTrapper), 0o700); err != nil {
		t.Fatal(err)
	}
	env := append(tmuxtest.GuardEnv(), "HOME="+world, rootKey+"="+root.Dir, flavor.EnvHome+"="+root.Dir,
		"PATH="+bin+":"+clitest.ToolPath, "TMT_EXECUTABLE="+executable)
	panePath, err := providerblock.Guard(bin + ":" + clitest.ToolPath)
	if err != nil {
		t.Fatal(err)
	}
	steps := filepath.Join(world, "step")
	program := steps + ".p"
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "run", Dir: world,
		// bash -m gives the run its own foreground process group and returns
		// to the script when the terminal stops it; fg continues it.
		Command: ports.ProcessSpec{Path: "/bin/bash", Args: []string{"-m", "-c", `
PATH="$3"; export PATH
"$1" run Worker "$4/trapper" "$2.p" 2> "$2.err"
printf '%s\n' "$?" > "$2.tmp" && /bin/mv "$2.tmp" "$2.stop"
until [ -e "$2.cont" ]; do /bin/sleep 0.05; done
fg > /dev/null 2>&1
printf '%s\n' "$?" > "$2.tmp" && /bin/mv "$2.tmp" "$2.out"
IFS= read -r keep
`, "fixture", executable, steps, panePath, world},
			Env: clitest.RequireEnvironment(t, env)}})
	if err != nil {
		t.Fatal(err)
	}
	exists := func(path string) bool { _, err := os.Stat(path); return err == nil }
	poll := func(what string, within time.Duration, ready func() bool) bool {
		t.Helper()
		deadline := time.Now().Add(within)
		for !ready() {
			if ctx.Err() != nil || time.Now().After(deadline) {
				return false
			}
			time.Sleep(25 * time.Millisecond)
		}
		return true
	}
	fatal := func(what string) {
		t.Helper()
		stderr, _ := os.ReadFile(steps + ".err")
		t.Fatalf("%s: %s; stderr %q; pane %q", filepath.Base(executable), what, stderr,
			server.Run("capture-pane", "-p", "-t", pane.PaneID))
	}
	if !poll("program ready", 30*time.Second, func() bool { return exists(program+".ready") && exists(program+".run") }) {
		fatal("program never started")
	}
	raw, err := os.ReadFile(program + ".run")
	if err != nil {
		t.Fatal(err)
	}
	owner, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || owner <= 1 {
		t.Fatalf("run PID %q: %v", raw, err)
	}
	admitted := "none"
	if poll("admission", 10*time.Second, func() bool { return strings.HasPrefix(plainSessionRow(t, ctx, root), "running/") }) {
		admitted = "running"
	}
	// Running is committed before the store's final close; wait for that
	// close as TypeScript does, then suspend from the terminal.
	released := func() bool { return !processTreeHoldsFile(owner, root) }
	if !poll("launch storage close", 5*time.Second, released) {
		fatal("the admitted run still holds its store: " + processTreeStoreHolders(owner, root))
	}
	server.Run("send-keys", "-t", pane.PaneID, "C-z")
	// The proof needs a run that is really stopped when its descriptors are
	// read: wait for the terminal's stop to reach the run process itself.
	if !poll("suspension", 10*time.Second, func() bool { return procState(owner) == "T" }) {
		fatal("Ctrl-Z never stopped the run process (state " + procState(owner) + ")")
	}
	if !poll("shell continuation", 10*time.Second, func() bool { return exists(steps + ".stop") }) {
		fatal("the job-control shell never resumed after the stop")
	}
	if !released() {
		fatal("the suspended run holds its store: " + processTreeStoreHolders(owner, root))
	}
	// tmt's own durable state and the shell's status for the stopped job
	// are compared between the arms.
	suspended := strings.SplitN(plainSessionRow(t, ctx, root), "/", 2)[0]
	stop, _ := os.ReadFile(steps + ".stop")
	// Let the program finish, then continue the stopped job.
	if err := os.WriteFile(program+".go", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(steps+".cont", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !poll("run exit", 30*time.Second, func() bool { return exists(steps + ".out") }) {
		fatal("run never exited after continue")
	}
	exit, _ := os.ReadFile(steps + ".out")
	return "admitted=" + admitted + " os=T store=released durable=" + suspended +
		" stop=" + strings.TrimSpace(string(stop)) + " exit=" + strings.TrimSpace(string(exit))
}

// processTreeHoldsFile reports whether pid or any descendant holds an open
// descriptor on root's database file (TypeScript processTreeHasOpenFile).
func processTreeHoldsFile(pid int, root home.Root) bool {
	pending := []int{pid}
	for len(pending) > 0 {
		current := pending[0]
		pending = pending[1:]
		fds, _ := os.ReadDir("/proc/" + strconv.Itoa(current) + "/fd")
		for _, fd := range fds {
			if link, err := os.Readlink("/proc/" + strconv.Itoa(current) + "/fd/" + fd.Name()); err == nil && link == root.Database {
				return true
			}
		}
		tasks, _ := os.ReadDir("/proc/" + strconv.Itoa(current) + "/task")
		for _, task := range tasks {
			children, _ := os.ReadFile("/proc/" + strconv.Itoa(current) + "/task/" + task.Name() + "/children")
			for _, field := range strings.Fields(string(children)) {
				if child, err := strconv.Atoi(field); err == nil {
					pending = append(pending, child)
				}
			}
		}
	}
	return false
}

// processTreeStoreHolders names each process in pid's tree holding root's
// database open, with its command line, for a failure message.
func processTreeStoreHolders(pid int, root home.Root) string {
	var holders []string
	pending := []int{pid}
	for len(pending) > 0 {
		current := pending[0]
		pending = pending[1:]
		if processTreeHoldsFileOnly(current, root) {
			cmdline, _ := os.ReadFile("/proc/" + strconv.Itoa(current) + "/cmdline")
			holders = append(holders, strconv.Itoa(current)+"="+strings.ReplaceAll(string(cmdline), "\x00", " "))
		}
		tasks, _ := os.ReadDir("/proc/" + strconv.Itoa(current) + "/task")
		for _, task := range tasks {
			children, _ := os.ReadFile("/proc/" + strconv.Itoa(current) + "/task/" + task.Name() + "/children")
			for _, field := range strings.Fields(string(children)) {
				if child, err := strconv.Atoi(field); err == nil {
					pending = append(pending, child)
				}
			}
		}
	}
	return "owner " + strconv.Itoa(pid) + "; holders " + strings.Join(holders, "; ")
}

func processTreeHoldsFileOnly(pid int, root home.Root) bool {
	fds, _ := os.ReadDir("/proc/" + strconv.Itoa(pid) + "/fd")
	for _, fd := range fds {
		if link, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/fd/" + fd.Name()); err == nil && link == root.Database {
			return true
		}
	}
	return false
}

// procStat is /proc/<pid>/stat's fields after the command name.
func procStat(pid int) []string {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return nil
	}
	text := string(raw)
	return strings.Fields(text[strings.LastIndexByte(text, ')')+1:])
}

func procState(pid int) string {
	if fields := procStat(pid); len(fields) > 0 {
		return fields[0]
	}
	return ""
}
