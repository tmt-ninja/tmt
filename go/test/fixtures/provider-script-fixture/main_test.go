//go:build unix

package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// fixture builds this command once per test into a private directory.
func fixture(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "provider-script-fixture")
	if out, err := clitest.FixtureBuild(t.Context(), "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	return binary
}

// private is a fixture run's environment: its own homes and /bin/sh.
func private(t *testing.T) []string {
	t.Helper()
	private := t.TempDir()
	return []string{"PATH=" + clitest.ToolPath, "HOME=" + private, "XDG_CONFIG_HOME=" + filepath.Join(private, "xdg"),
		"TMT_HOME=" + filepath.Join(private, "state"), "TMT_GO_HOME=" + filepath.Join(private, "state-go"),
		"TMT_TEST_PROVIDER_INTERPRETER=/bin/sh"}
}

// kill runs /bin/kill with args and reports whether it succeeded.
func kill(t *testing.T, args ...string) bool {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "/bin/kill", args...)
	cmd.Env = private(t)
	return clitest.Run(cmd) == nil
}

func TestInterpreterReceivesLiteralArgumentsAndStdioAndKeepsTheExitStatus(t *testing.T) {
	binary, world := fixture(t), t.TempDir()
	script := filepath.Join(world, "peer.sh")
	if err := os.WriteFile(script, []byte("read -r line\nprintf '%s|%s' \"$1\" \"$line\"\nprintf 'diagnostic' >&2\nexit 37\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The managed Codex prefix and hook override are consumed; the rest is literal.
	cmd := exec.CommandContext(t.Context(), binary, "--no-daemon", "--add-dir", world, script, "$(not a shell) ' spaced", "-c", "hooks={Stop=[]}")
	cmd.Env = private(t)
	cmd.Stdin = strings.NewReader("literal input\n")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := clitest.Run(cmd)
	if code := cmd.ProcessState.ExitCode(); err == nil || code != 37 {
		t.Fatalf("exit %d (%v)", code, err)
	}
	if stdout.String() != "$(not a shell) ' spaced|literal input" || stderr.String() != "diagnostic" {
		t.Fatalf("stdout %q, stderr %q", &stdout, &stderr)
	}
	for _, env := range []string{"TMT_TEST_PROVIDER_INTERPRETER=", "TMT_TEST_PROVIDER_INTERPRETER=sh"} {
		cmd := exec.CommandContext(t.Context(), binary, script)
		cmd.Env = append(private(t), env)
		if out, err := clitest.CombinedOutput(cmd); err == nil || !strings.Contains(string(out), "TMT_TEST_PROVIDER_INTERPRETER must") {
			t.Fatalf("%s: %q (%v)", env, out, err)
		}
	}
}

func TestForwardsEachTeardownSignalAndReapsTheInterpreter(t *testing.T) {
	binary := fixture(t)
	for _, signal := range []struct {
		name   string
		number int
	}{{"TERM", 15}, {"INT", 2}, {"HUP", 1}} {
		t.Run(signal.name, func(t *testing.T) {
			world := t.TempDir()
			ready, staged := filepath.Join(world, "ready"), filepath.Join(world, "ready.tmp")
			peer := filepath.Join(world, "peer.sh")
			body := "printf '%s' \"$$\" > '" + staged + "'\nmv '" + staged + "' '" + ready + "'\nexec /bin/sleep 60\n"
			if err := os.WriteFile(peer, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			parent := exec.CommandContext(t.Context(), binary, peer)
			parent.Env = private(t)
			if err := clitest.Start(parent); err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			go func() { _ = parent.Wait(); close(done) }()
			child := 0
			for deadline := time.Now().Add(5 * time.Second); child == 0 && time.Now().Before(deadline); {
				if raw, err := os.ReadFile(ready); err == nil {
					child, _ = strconv.Atoi(string(raw))
				} else {
					time.Sleep(10 * time.Millisecond)
				}
			}
			stop := func() {
				if child > 0 {
					kill(t, "-s", "KILL", strconv.Itoa(child))
				}
				_ = parent.Process.Kill()
				<-done
			}
			if child == 0 {
				stop()
				t.Fatal("the interpreter never became ready")
			}
			if !kill(t, "-s", signal.name, strconv.Itoa(parent.Process.Pid)) {
				stop()
				t.Fatalf("could not send %s", signal.name)
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				stop()
				t.Fatal("the fixture did not end within its bound")
			}
			if code, want := parent.ProcessState.ExitCode(), 128+signal.number; code != want {
				t.Fatalf("fixture exit = %d, want %d", code, want)
			}
			if kill(t, "-0", strconv.Itoa(child)) {
				t.Fatalf("interpreter %d was not reaped", child)
			}
		})
	}
}
