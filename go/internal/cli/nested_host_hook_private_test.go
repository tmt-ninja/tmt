package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// nestedFakeDriver is nested-host-hooks.e2e.test.ts approveDriver: an
// approved host driver whose caller op prints the file caller beside it.
const nestedFakeDriver = `#!/bin/sh
d=$(dirname "$0")
echo "$3" >> "$d/calls"
cat > /dev/null
case "$3" in
  capabilities) cat "$d/capabilities" ;;
  caller) cat "$d/caller" ;;
  *) printf '{"error":{"code":"unsupported","message":"no %s"}}' "$3" ;;
esac
`

// TestNestedExternalHookMatchesNative pairs nested-host-hooks.e2e.test.ts
// (#3583): a hand-started Claude in a private tmux pane that also carries an
// approved external host's locator. Native host/nested.rs for_nested_caller
// lets the tmux pane own the caller when the driver's pane is off the
// caller's ancestry, and refuses (the lifecycle-unavailable line, no tmux
// fallback) when the driver cannot answer.
func TestNestedExternalHookMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	fake := filepath.Join(bin, "claude")
	buildPrivateFixture(t, ctx, fake, "../../test/fixtures/fakehookcaller")
	type engine struct{ name, binary, rootKey string }
	engines := []engine{{"go", launcher, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && !flavor.Trial && native != "" {
		engines = append(engines, engine{"native", native, "TMT_HOME"})
	}
	rows := map[string]string{
		"off-chain": `{"ok":{"pane":{"id":"fake-1","socket":"/tmp/fake.sock","shellPid":999999}}}`,
		"failing":   `{"error":{"code":"failed","message":"host is wedged"}}`,
	}
	results := map[string]string{}
	for _, rt := range engines {
		for _, row := range []string{"off-chain", "failing"} {
			t.Run(rt.name+"/"+row, func(t *testing.T) {
				results[rt.name+" "+row] = nestedHookRow(t, ctx, fake, rt.binary, rt.rootKey, rows[row])
				t.Logf("%s %s: %s", rt.name, row, results[rt.name+" "+row])
			})
		}
	}
	unavailable := flavor.Binary + ": lifecycle context unavailable; continuing without context.\n"
	if got := results["go off-chain"]; !strings.Contains(got, "event=SessionStart stdout=<json>") ||
		!strings.Contains(got, "stderr=\"\"") || !strings.Contains(got, "session=33333333-3333-4333-8333-333333333333") ||
		!strings.Contains(got, "asked-caller=true") {
		t.Errorf("Go nested hook with an off-chain external pane: %s", got)
	}
	if got := results["go failing"]; !strings.Contains(got, fmt.Sprintf("stdout=\"\" stderr=%q", unavailable)) ||
		!strings.Contains(got, "session=none") {
		t.Errorf("Go nested hook with a failing driver: %s", got)
	}
	for _, row := range []string{"off-chain", "failing"} {
		if native, ok := results["native "+row]; ok && native != results["go "+row] {
			t.Errorf("nested hook %s differs\n    go: %s\nnative: %s", row, results["go "+row], native)
		}
	}
}

func nestedHookRow(t *testing.T, ctx context.Context, fake, launcher, rootKey, caller string) string {
	t.Helper()
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	server := tmuxtest.Start(t)
	env := clitest.RequireEnvironment(t, append(tmuxtest.GuardEnv(),
		"HOME="+world, "XDG_CONFIG_HOME="+filepath.Join(world, "config"), rootKey+"="+root.Dir,
		"PATH="+world+":"+clitest.ToolPath, "TMT_HOOK_CALLER_DIR="+world, "TMT_EXECUTABLE="+launcher))
	if err := invoke.CheckTmuxTestObservedSocket(server.Socket, env); err != nil {
		t.Fatal(err)
	}
	drivers := filepath.Join(world, "nested-driver")
	if err := os.Mkdir(drivers, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"tmt-driver-fake": nestedFakeDriver,
		"capabilities":    `{"ok":{"protocols":[1],"kind":"host","name":"fake","version":"0.0.0-test","ops":["caller","server","snapshot","publish","clear"],"paneId":{"prefix":"fake-"},"target":"f{n}","callerEnv":["FAKE_PANE_ID"]}}`,
		"caller":          caller,
	} {
		if err := os.WriteFile(filepath.Join(drivers, name), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	run := func(env []string, args ...string) (int, string, string) {
		t.Helper()
		res, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: launcher, Args: args, Env: env, Dir: world,
			Timeout: 20 * time.Second, MaxOut: 1 << 20})
		if err != nil {
			t.Fatalf("%q: %v", args, err)
		}
		return res.ExitCode, string(res.Stdout), string(res.Stderr)
	}
	if code, out, errText := run(env, "driver", "install", filepath.Join(drivers, "tmt-driver-fake"), "--yes"); code != 0 {
		t.Fatalf("driver install = %d %s %s", code, out, errText)
	}
	paneEnvBase := invoke.OverlayEnv(env, []string{"FAKE_PANE_ID=f1"})
	tmux, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	pane, err := tmux.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "nested", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Env: paneEnvBase, Args: []string{"-c", `
"$1"
printf '%s\n' "$?" > "$2.tmp" && /bin/mv "$2.tmp" "$2"
IFS= read -r keep
`, "fixture", fake, filepath.Join(world, "caller-exit")}}})
	if err != nil {
		t.Fatal(err)
	}
	read := func(name string) string {
		t.Helper()
		var data []byte
		waitForPrivateFake(t, ctx, func() (bool, error) {
			var err error
			data, err = os.ReadFile(filepath.Join(world, name))
			if os.IsNotExist(err) {
				return false, nil
			}
			return err == nil, err
		})
		return string(data)
	}
	t.Cleanup(func() {
		publishFixtureFile(t, filepath.Join(world, "stop"), nil)
		waitPrivateLaunchSettled(t, filepath.Join(world, "caller-exit"), root)
	})
	read("ready")
	serverPID := strings.TrimSpace(server.Run("display-message", "-p", "-t", pane.PaneID, "#{pid}"))
	paneEnv := invoke.OverlayEnv(paneEnvBase, []string{"TMUX=" + server.Socket + "," + serverPID + ",0", "TMUX_PANE=" + pane.PaneID})
	if code, out, errText := run(paneEnv, "name", "Nested Reader", "-s", "--json"); code != 0 {
		t.Fatalf("name = %d %s %s", code, out, errText)
	}
	const session = "33333333-3333-4333-8333-333333333333"
	publishFixtureFile(t, filepath.Join(world, "event-1"),
		[]byte(fmt.Sprintf(`{"hook_event_name":"SessionStart","session_id":%q,"source":"startup"}`, session)))
	read("event-1.done")
	stdout, stderr := read("event-1.out"), read("event-1.err")
	var hook struct {
		HookSpecificOutput struct{ HookEventName string } `json:"hookSpecificOutput"`
	}
	event := "none"
	if stdout != "" {
		if err := json.Unmarshal([]byte(stdout), &hook); err != nil {
			t.Fatalf("hook stdout is not JSON: %q", stdout)
		}
		event = hook.HookSpecificOutput.HookEventName
	}
	calls, _ := os.ReadFile(filepath.Join(drivers, "calls"))
	// Observe the session from the same nested provider as the hook. The
	// fixture appends a diagnostic to stderr on any unsuccessful exit.
	publishFixtureFile(t, filepath.Join(world, "event-2.cmd"), []byte("ls\n--json"))
	publishFixtureFile(t, filepath.Join(world, "event-2"), nil)
	read("event-2.done")
	listed := read("event-2.out")
	if diagnostic := read("event-2.err"); diagnostic != "" {
		t.Fatalf("ls = %q %q", listed, diagnostic)
	}
	recorded := nestedSession(t, listed)
	status, outside, diagnostic := run(env, "ls", "--json")
	if status != 0 || nestedSession(t, outside) != recorded {
		t.Fatalf("outside list disagrees with nested session %q: %d %q %q", recorded, status, outside, diagnostic)
	}
	stderr = strings.ReplaceAll(stderr, filepath.Base(launcher)+":", flavor.Binary+":")
	if stdout == "" {
		return fmt.Sprintf("event=%s stdout=%q stderr=%q session=%s asked-caller=%t", event, stdout, stderr, recorded,
			strings.Contains(string(calls), "caller"))
	}
	return fmt.Sprintf("event=%s stdout=<json> stderr=%q session=%s asked-caller=%t", event, stderr, recorded,
		strings.Contains(string(calls), "caller"))
}

func nestedSession(t *testing.T, listed string) string {
	t.Helper()
	var identities struct {
		Identities []struct {
			Name   string
			Resume *struct{ Session string }
		}
	}
	if err := json.Unmarshal([]byte(listed), &identities); err != nil {
		t.Fatalf("ls = %q (%v)", listed, err)
	}
	for _, identity := range identities.Identities {
		if identity.Name == "Nested Reader" {
			if identity.Resume == nil {
				return "none"
			}
			return identity.Resume.Session
		}
	}
	t.Fatalf("nested identity absent: %s", listed)
	return ""
}
