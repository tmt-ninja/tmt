//go:build darwin || linux

package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// A start whose host never says which pane it runs in ends after five seconds,
// launches nothing, and gives the command to run again.
func TestStartInAHostThatNeverAnswers(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	world := t.TempDir()
	launcher := filepath.Join(world, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	env := clitest.RequireEnvironment(t, append(tmuxtest.GuardEnv(), "HOME="+world, "XDG_CONFIG_HOME="+filepath.Join(world, "config"),
		flavor.EnvHome+"="+root.Dir, "PATH="+world+":"+clitest.ToolPath, "FAKE_PANE_ID=f1"))
	drivers := filepath.Join(world, "driver")
	if err := os.Mkdir(drivers, 0o755); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{
		filepath.Join(drivers, "tmt-driver-fake"): nestedFakeDriver,
		filepath.Join(drivers, "capabilities"):    `{"ok":{"protocols":[1],"kind":"host","name":"fake","version":"0.0.0-test","ops":["caller","server","snapshot","publish","clear"],"paneId":{"prefix":"fake-"},"target":"f{n}","callerEnv":["FAKE_PANE_ID"]}}`,
		filepath.Join(world, "agent"):             "#!/bin/sh\ntouch " + filepath.Join(world, "launched") + "\n",
	} {
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) (ports.Bounded, time.Duration) {
		t.Helper()
		began := time.Now()
		res, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: launcher, Args: args, Env: env, Dir: world, Timeout: 30 * time.Second, MaxOut: 1 << 20})
		if err != nil {
			t.Fatalf("%q: %v", args, err)
		}
		return res, time.Since(began)
	}
	if res, _ := run("driver", "install", filepath.Join(drivers, "tmt-driver-fake"), "--yes"); res.ExitCode != 0 {
		t.Fatalf("driver install: %+v", res)
	}
	if err := os.WriteFile(filepath.Join(drivers, "caller-delay"), []byte("60"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"run", "--save", "worker", "agent"}, {"resume", "--", "worker"}} {
		res, took := run(args...)
		text := string(res.Stderr)
		if res.ExitCode != 3 || !strings.Contains(text, "fake did not answer within 5 s which pane this is, so no agent was launched") ||
			!strings.Contains(text, "run again: "+flavor.Binary+" "+strings.Join(args, " ")) {
			t.Errorf("%q = exit %d: %s", args, res.ExitCode, text)
		}
		if took < 5*time.Second {
			t.Errorf("%q gave up after %s", args, took)
		}
		calls, err := os.ReadFile(filepath.Join(drivers, "calls"))
		if err != nil || strings.Count(string(calls), "caller\n") < 2 {
			t.Errorf("%q asked the driver %q (%v), want again", args, calls, err)
		}
		if err := os.Remove(filepath.Join(drivers, "calls")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(world, "launched")); err == nil {
		t.Error("the agent was launched")
	}
}
