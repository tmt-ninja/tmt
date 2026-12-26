//go:build darwin || linux

package testend_test

import (
	"bufio"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestMain(m *testing.M) { os.Exit(clitest.RunGuarded(m, false)) }

const stopped = "TMT_TEST_END_STOPPED"

// Whatever ends a test process, its programs end and its folder goes: those of
// a private tmux server, a suspended one, one in a session of its own, one
// that has lost its parent, and a server that is itself suspended.
func TestAStoppedTestLeavesNothing(t *testing.T) {
	if how := os.Getenv(stopped); how != "" {
		leaveBehind(t, how)
		return
	}
	for how, stop := range map[string]func(*os.Process) error{
		"end":       nil,
		"failure":   nil,
		"panic":     nil,
		"limit":     nil,
		"interrupt": func(p *os.Process) error { return p.Signal(os.Interrupt) },
		"kill":      (*os.Process).Kill,
	} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			if _, err := exec.LookPath("tmux"); err != nil {
				t.Skip("tmux not installed")
			}
			// Not through clitest: with this run's mark the child would leave its
			// end to this process.
			cmd := exec.Command(os.Args[0], "-test.run=^TestAStoppedTestLeavesNothing$")
			cmd.Args = append(cmd.Args, "-test.timeout="+map[bool]string{true: "15s", false: "60s"}[how == "limit"])
			home := t.TempDir()
			cmd.Env = []string{"PATH=" + clitest.ToolPath, "HOME=" + home, "TMT_GO_HOME=" + filepath.Join(home, "tmt-go"), stopped + "=" + how}
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			seen, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			var folder, said string
			pids := map[int]string{}
			for lines := bufio.NewScanner(out); lines.Scan(); {
				said += lines.Text() + "\n"
				name, value, _ := strings.Cut(lines.Text(), "=")
				if pid, err := strconv.Atoi(value); err == nil && strings.HasPrefix(name, "PID ") {
					pids[pid] = name
				}
				if name == "FOLDER" {
					folder = value
					for pid, name := range pids {
						if syscall.Kill(pid, 0) != nil {
							t.Errorf("%s did not run", name)
						}
					}
					// Only now may the child end, and its keeper end the programs.
					if _, err := io.WriteString(seen, "\n"); err != nil {
						t.Error(err)
					}
					if stop != nil {
						if err := stop(cmd.Process); err != nil {
							t.Error(err)
						}
					}
				}
			}
			err = cmd.Wait()
			if folder == "" || len(pids) != 8 || (err == nil) != (how == "end") {
				t.Fatalf("the child said %q and ended with %v", said, err)
			}
			for limit := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
				left := ""
				for pid, name := range pids {
					if syscall.Kill(pid, 0) == nil {
						left += name + " "
					}
				}
				if _, err := os.Lstat(folder); err == nil {
					left += folder
				}
				if left == "" {
					return
				}
				if time.Now().After(limit) {
					t.Fatalf("still there: %s\n%s", left, said)
				}
			}
		})
	}
}

// leaveBehind starts one program of each kind, says which, and ends as how says.
func leaveBehind(t *testing.T, how string) {
	dir := t.TempDir()
	pid := func(name string) string {
		for limit := time.Now().Add(20 * time.Second); time.Now().Before(limit); time.Sleep(10 * time.Millisecond) {
			if raw, err := os.ReadFile(filepath.Join(dir, name)); err == nil && strings.HasSuffix(string(raw), "\n") {
				return strings.TrimSpace(string(raw))
			}
		}
		t.Fatalf("%s did not start", name)
		return ""
	}
	// A program says its ID, and goes on as rest says.
	program := func(name, rest string) string {
		path := filepath.Join(dir, name+".sh")
		if err := os.WriteFile(path, []byte("echo $$ > "+filepath.Join(dir, name)+"\n"+rest+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	const forever = "while :; do /bin/sleep 0.2; done"
	server, hung := tmuxtest.Start(t), tmuxtest.Start(t)
	pane := func(name, rest string) string {
		server.Run("new-window", "-d", "/bin/sh "+program(name, rest))
		return pid(name)
	}
	say := func(name, id string) { os.Stdout.WriteString("PID " + name + "=" + id + "\n") }
	say("in a pane", pane("pane", "trap '' HUP TERM\n"+forever))
	// tmux goes on with a pane's own program when it is suspended.
	say("with a suspended one", pane("shell", "/bin/sh "+program("suspended", "kill -STOP $$")+" &\n"+forever))
	say("suspended", pid("suspended"))
	// The shell in between ends, so that the program has no parent of the run.
	say("without a parent", pane("orphan-start", "(/bin/sh "+program("orphan", "trap '' HUP\n"+forever)+" &)\n"+forever))
	say("lost its parent", pid("orphan"))
	say("server", strings.TrimSpace(server.Run("display-message", "-p", "#{pid}")))
	if err := process.StartResident("/bin/sh", []string{program("resident", forever)}, os.Environ()); err != nil {
		t.Fatal(err)
	}
	say("in its own session", pid("resident"))
	id := strings.TrimSpace(hung.Run("display-message", "-p", "#{pid}"))
	say("another server", id)
	stops := how == "limit" || how == "interrupt" || how == "kill"
	if number, err := strconv.Atoi(id); err != nil || stops && syscall.Kill(number, syscall.SIGSTOP) != nil {
		t.Fatalf("suspend server %q: %v", id, err)
	}
	// The programs run now. This process ends only after the parent has seen them.
	os.Stdout.WriteString("FOLDER=" + os.Getenv("TMPDIR") + "\n")
	if _, err := os.Stdin.Read(make([]byte, 1)); err != nil {
		t.Fatalf("wait for the parent's look: %v", err)
	}
	switch {
	case stops:
		time.Sleep(time.Minute)
	case how == "panic":
		panic("as asked")
	case how == "failure":
		t.Fatal("as asked")
	}
}
