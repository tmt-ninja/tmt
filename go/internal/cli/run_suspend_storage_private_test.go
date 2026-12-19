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
// suspended run still holds none. Use a private tmux server under a
// job-control shell as TypeScript's pane does:
// without one the run's process group is orphaned and the terminal's
// SIGTSTP is discarded. The test must really stop both the launcher and its
// direct child (/proc state T) before reading descriptors. This catches a
// launcher that leaves SIGTSTP caught after storage closes.
func TestRunSuspendedHoldsNoStorageMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tmuxPath, filepath.Join(bin, "tmux")); err != nil {
		t.Fatal(err)
	}
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	results := map[string]string{}
	for _, rt := range runtimes {
		t.Run(rt.name+"/launcher_and_child_stop_after_close", func(t *testing.T) {
			results[rt.name] = runSuspendedStorageOutcome(t, ctx, rt.executable, rt.rootKey, bin)
			t.Logf("%s: %s", rt.name, results[rt.name])
		})
	}
}

func runSuspendedStorageOutcome(t *testing.T, ctx context.Context, executable, rootKey, bin string) string {
	t.Helper()
	server := tmuxtest.Start(t)
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	// Leave the direct child in a terminal read. A shell forking sleep in
	// a loop can be waiting for a stopped grandchild when Ctrl-Z arrives.
	const trapper = `#!/bin/sh
printf '%s\n' "$PPID" > "$1.run"
printf '%s\n' "$$" > "$1.child"
: > "$1.ready"
IFS= read -r line && [ "$line" = finish ] || exit 97
exit 3
`
	if err := os.WriteFile(filepath.Join(world, "trapper"), []byte(trapper), 0o700); err != nil {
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
IFS= read -r action && [ "$action" = continue ] || exit 98
fg > /dev/null 2>&1
printf '%s\n' "$?" > "$2.tmp" && /bin/mv "$2.tmp" "$2.out"
IFS= read -r keep
`, "fixture", executable, steps, panePath, world},
			Env: clitest.RequireEnvironment(t, env)}})
	if err != nil {
		t.Fatal(err)
	}
	exists := func(path string) bool { _, err := os.Stat(path); return err == nil }
	poll := func(within time.Duration, ready func() bool) bool {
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
	if !poll(30*time.Second, func() bool { return exists(program+".ready") && exists(program+".run") }) {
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
	rawChild, err := os.ReadFile(program + ".child")
	if err != nil {
		t.Fatal(err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(string(rawChild)))
	if err != nil || child <= 1 || child == owner {
		t.Fatalf("foreground child PID %q for launcher %d: %v", rawChild, owner, err)
	}
	if fields := procStat(child); len(fields) < 2 || fields[1] != strconv.Itoa(owner) {
		t.Fatalf("recorded process %d is not a direct child of launcher %d: %v", child, owner, fields)
	}
	if !poll(10*time.Second, func() bool { return strings.HasPrefix(plainSessionRow(t, ctx, root), "running/") }) {
		fatal("the foreground child was never admitted")
	}
	// Running is committed before the store's final close; wait for that
	// close as TypeScript does, then suspend from the terminal.
	released := func() bool { return !processTreeHoldsFile(owner, root) }
	if !poll(5*time.Second, released) {
		fatal("the admitted run still holds its store: " + processTreeStoreHolders(owner, root))
	}
	// /proc/stat after the command name starts with state, ppid, pgrp,
	// session, tty_nr and tpgid. A foreground shell blocked in read has
	// no fork or filesystem work left before the terminal stops it.
	reading := func() bool {
		fields := procStat(child)
		return len(fields) >= 6 && fields[0] == "S" && fields[2] == fields[5]
	}
	if !poll(10*time.Second, reading) {
		fatal("child never blocked in the foreground before Ctrl-Z")
	}
	server.Run("send-keys", "-t", pane.PaneID, "C-z")
	// A stopped child by itself does not prove the launcher preserved Ctrl-Z.
	if !poll(10*time.Second, func() bool { return procState(owner) == "T" && procState(child) == "T" }) {
		fatal("Ctrl-Z did not stop both processes: launcher=" + procState(owner) + ", child=" + procState(child))
	}
	if !poll(10*time.Second, func() bool { return exists(steps + ".stop") }) {
		fatal("the job-control shell never resumed after the stop")
	}
	if !released() {
		fatal("the suspended run holds its store: " + processTreeStoreHolders(owner, root))
	}
	suspended := strings.SplitN(plainSessionRow(t, ctx, root), "/", 2)[0]
	if suspended != "running" || plainRuntimePID(t, ctx, root) != child {
		fatal("suspension lost the admitted foreground child")
	}
	stop, _ := os.ReadFile(steps + ".stop")
	// Wait for fg to return the terminal to the resumed job before input.
	server.Run("send-keys", "-t", pane.PaneID, "continue", "Enter")
	if !poll(10*time.Second, reading) {
		fatal("child did not regain the foreground after fg")
	}
	server.Run("send-keys", "-t", pane.PaneID, "finish", "Enter")
	if !poll(30*time.Second, func() bool { return exists(steps + ".out") }) {
		fatal("run never exited after continue")
	}
	exit, _ := os.ReadFile(steps + ".out")
	if strings.TrimSpace(string(exit)) != "3" {
		fatal("resumed child did not consume finish: " + string(exit))
	}
	return "admitted=running os=T store=released durable=" + suspended +
		" stop=" + strings.TrimSpace(string(stop)) + " exit=" + strings.TrimSpace(string(exit))
}

// processTreeHoldsFile reports whether pid or any descendant holds an open
// descriptor on root's database file. Like TypeScript's
// processTreeHasOpenFile, which is given tmt.db alone, it matches that one
// path and not its -wal and -shm siblings.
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
