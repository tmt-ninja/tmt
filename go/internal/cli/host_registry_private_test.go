package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// TestRegistersExternalHostsLikeNativeMain pins native main.rs's order:
// every command reaching main.rs:173 registers the approved hosts, api
// included; discover and guarded add register the drivers they admitted
// themselves, and providers show returns first.
func TestRegistersExternalHostsLikeNativeMain(t *testing.T) {
	for _, row := range []struct {
		args []string
		want bool
	}{
		{[]string{"run", "Worker", "claude"}, true},
		{[]string{"stop", "Worker"}, true},
		{[]string{"talk", "Worker", "hi"}, true},
		{[]string{"ls"}, true},
		{[]string{"add", "%1", "Worker"}, true},
		{[]string{"workspace", "show"}, true},
		{[]string{"driver", "ls"}, true},
		{[]string{"mcp", "--identity", "Worker"}, true},
		{[]string{"add", "%1", "Worker", "--expect", strings.Repeat("a", 64)}, false},
		{[]string{"discover"}, false},
		{[]string{"providers", "show"}, false},
	} {
		inv, failure := parse(row.args)
		if failure != nil {
			t.Fatalf("parse %q: %+v", row.args, failure)
		}
		if got := registersExternalHosts(inv); got != row.want {
			t.Errorf("registersExternalHosts(%q) = %t, want %t", row.args, got, row.want)
		}
	}
}

// TestApprovedHostTargetIsNoNameMatchesNative pins native validate_name and
// identity resolution through the registered hosts (CLI-42): with a herdr
// driver approved whose target is h{n}, 'run h1 claude' and 'stop h1' read
// h1 in that host's syntax on both runtimes.
func TestApprovedHostTargetIsNoNameMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native, "TMT_HOME"})
	}
	results := map[string]string{}
	for _, rt := range runtimes {
		world := t.TempDir()
		state := filepath.Join(world, "state")
		if err := os.Mkdir(state, 0o700); err != nil {
			t.Fatal(err)
		}
		env := append(tmuxtest.GuardEnv(), "HOME="+filepath.Join(world, "home"), "XDG_CONFIG_HOME="+filepath.Join(world, "config"),
			rt.rootKey+"="+state, "PATH="+clitest.ToolPath, "TMT_PTY_PANE=", "TMT_PTY_SOCKET=")
		driver := filepath.Join(world, "tmt-driver-herdr")
		if err := os.WriteFile(driver, []byte(herdrFixtureDriver), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(world, "capabilities"), []byte(`{"ok":{"protocols":[1],"kind":"host","name":"herdr","version":"0.0.0-test","ops":["caller","server","snapshot","publish","clear"],"paneId":{"prefix":"herdr-"},"target":"h{n}","callerEnv":["FIXTURE_HERDR_PANE"],"conditionalPublish":true}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		run := func(args ...string) string {
			res, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: rt.executable, Args: args, Env: env, Dir: world,
				Timeout: 20 * time.Second, MaxOut: 1 << 16})
			if err != nil {
				t.Fatalf("%s %q: %v", rt.name, args, err)
			}
			text := strings.ReplaceAll(string(res.Stdout)+"|"+string(res.Stderr), filepath.Base(rt.executable), "<tmt>")
			return fmt.Sprintf("%q -> %d %s", strings.Join(args, " "), res.ExitCode, strings.ReplaceAll(text, world, "<world>"))
		}
		if out := run("driver", "install", driver, "--yes"); !strings.Contains(out, "-> 0 ") {
			t.Fatalf("%s driver install: %s", rt.name, out)
		}
		var rows []string
		for _, args := range [][]string{
			{"run", "h1", "claude", "--json"},
			{"stop", "h1", "--json"},
			{"identity", "create", "h1", "--json"},
		} {
			rows = append(rows, run(args...))
		}
		results[rt.name] = strings.Join(rows, "\n")
		t.Logf("%s:\n%s", rt.name, results[rt.name])
	}
	// Native validate_name refuses the target as a new name; stop's
	// resolve_identity (stop_command.rs:84) only finds no identity.
	for _, want := range []string{
		`"identity create h1 --json" -> 1 {"error":{"code":"INVALID_NAME","message":"Identity name must not look like a pane target."}}`,
		`"stop h1 --json" -> 3 {"error":{"code":"NAME_NOT_FOUND","message":"Identity 'h1' was not found."}}`,
		"Identity name must not look like a pane target",
	} {
		if !strings.Contains(results["go"], want) {
			t.Fatalf("Go with the approved target h1, missing %s:\n%s", want, results["go"])
		}
	}
	if native, ok := results["native"]; ok && native != results["go"] {
		t.Fatalf("approved target h1\nGo:\n%s\nnative:\n%s", results["go"], native)
	}
}
