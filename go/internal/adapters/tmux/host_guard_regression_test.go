package tmux

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

const hostGuardChildEnv = "TMT_GO_HOST_GUARD_CHILD"

// A test suite started from an agent pane inherits TMUX and TMUX_PANE that
// name the host server. The guard must drop both from the test process,
// refuse a tmux spawn aimed at that host socket before the server sees any
// command, fail the suite, and keep both out of every child environment.
func TestInheritedHostTmuxIsDroppedAndRefusedBeforeSpawn(t *testing.T) {
	if os.Getenv(hostGuardChildEnv) == "1" {
		hostGuardChild(t)
		return
	}
	dir := t.TempDir()
	hostDir := filepath.Join(dir, "host")
	if err := os.Mkdir(hostDir, 0o700); err != nil {
		t.Fatal(err)
	}
	hostSocket := filepath.Join(hostDir, "default")
	spawned := filepath.Join(dir, "spawned")
	fake := filepath.Join(dir, "tmux")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + spawned + "'\nexit 1\n"
	if err := os.WriteFile(fake, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(dir, "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	// Built from scratch so only the fake host variables reach the child.
	env := []string{
		"PATH=" + clitest.ToolPath,
		"HOME=" + home,
		"TMT_GO_HOME=" + filepath.Join(home, "tmt-go"),
		"TMPDIR=" + os.TempDir(),
		"TMUX=" + hostSocket + ",4242,0",
		"TMUX_PANE=%7",
		hostGuardChildEnv + "=1",
		"TMT_GO_HOST_GUARD_FAKE=" + fake,
		"TMT_GO_HOST_GUARD_SOCKET=" + hostSocket,
	}
	// A direct re-exec, not clitest: the child must start as a top-level suite
	// with no inherited guard, so its own TestMain records the fake host.
	// clitest would pin the parent's namespace onto it.
	cmd := exec.Command(os.Args[0], "-test.run=^TestInheritedHostTmuxIsDroppedAndRefusedBeforeSpawn$")
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("child suite passed; the guard did not fail it for the refused host socket:\n%s", out)
	}
	if !strings.Contains(string(out), "CHILD-ASSERTIONS-OK") {
		t.Fatalf("child assertions did not complete: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), invoke.ErrTestHostTmux.Error()) {
		t.Fatalf("child suite failed without the host refusal:\n%s", out)
	}
	if data, err := os.ReadFile(spawned); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("tmux ran against the host socket before the refusal: %q %v", data, err)
	}
	if _, err := os.Lstat(hostSocket); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a host socket appeared: %v", err)
	}
}

func hostGuardChild(t *testing.T) {
	for _, name := range []string{"TMUX", "TMUX_PANE"} {
		if value, ok := os.LookupEnv(name); ok {
			t.Fatalf("guarded test process kept %s=%q", name, value)
		}
	}
	client := Client{Path: os.Getenv("TMT_GO_HOST_GUARD_FAKE"), Process: process.Runner{}}
	_, err := client.MarkedPane(context.Background(), os.Getenv("TMT_GO_HOST_GUARD_SOCKET"))
	if !errors.Is(err, invoke.ErrTestHostTmux) {
		t.Fatalf("host socket query = %v, want the guard refusal", err)
	}
	printEnv := exec.Command("/usr/bin/env")
	printEnv.Env = append(os.Environ(), "TMT_GO_HOME="+filepath.Join(os.Getenv("HOME"), "tmt-go"))
	out, err := clitest.Output(printEnv)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "TMUX=") || strings.HasPrefix(line, "TMUX_PANE=") {
			t.Fatalf("child environment kept %q", line)
		}
	}
	fmt.Println("CHILD-ASSERTIONS-OK")
}
