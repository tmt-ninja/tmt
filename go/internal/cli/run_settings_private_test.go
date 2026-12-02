package cli

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/providerblock"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// TestRunLaunchSettingsAdmissionMatchesNative pins native run.rs
// new_launch_settings_admitted: after the channel switch and before the host
// or any executable lookup, --model and --effort need a driver with a runtime
// (claude, codex, pi, agy) whose resume_settings accepts each value
// (valid_model); Antigravity accepts no effort, other commands neither.
func TestRunLaunchSettingsAdmissionMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	tools := t.TempDir()
	launcher := filepath.Join(tools, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native, "TMT_HOME"})
	}
	type row struct {
		args    []string
		fakes   []string // marker programs in the private wrapper directory
		channel bool     // experimental.channel=true
		resume  bool     // tmt resume instead of tmt run
	}
	rows := map[string]row{
		"agy-effort":          {args: []string{"--effort", "high", "Member", "agy"}, fakes: []string{"agy"}, channel: true},
		"agy-effort-channel":  {args: []string{"--effort", "high", "--channel", "Member", "agy"}, fakes: []string{"agy"}, channel: true},
		"agy-model-effort":    {args: []string{"--model", "m", "--effort", "high", "Member", "agy"}, fakes: []string{"agy"}, channel: true},
		"missing-agy-effort":  {args: []string{"--effort", "high", "Member", "agy"}},
		"missing-plain-model": {args: []string{"--model", "m", "Member", "no-such-program"}},
		"gemini-model":        {args: []string{"--model", "m", "Member", "gemini"}, fakes: []string{"gemini"}},
		"claude-bad-model":    {args: []string{"--model", "bad!", "Member", "claude"}, fakes: []string{"claude"}},
		"codex-dash-effort":   {args: []string{"--effort=-x", "Member", "codex"}, fakes: []string{"codex"}},
		// Order: the channel switch answers before the settings, and the
		// settings before the host.
		"channel-off-gemini": {args: []string{"--channel", "--model", "m", "Member", "gemini"}, fakes: []string{"gemini"}},
		"host-gemini":        {args: []string{"--host", "tmux", "--model", "m", "Member", "gemini"}, fakes: []string{"gemini"}},
		// Accepted settings pass on to the caller pane check.
		"host-claude-model": {args: []string{"--host", "tmux", "--model", "m", "Member", "claude"}, fakes: []string{"claude"}},
		// An explicit herdr host the caller is not in, after the settings.
		"herdr-run":           {args: []string{"--host", "herdr", "Member", "claude"}, fakes: []string{"claude"}},
		"herdr-resume":        {args: []string{"--host", "herdr", "Member"}, resume: true},
		"herdr-refused-model": {args: []string{"--host", "herdr", "--model", "bad!", "Member", "claude"}, fakes: []string{"claude"}},
		// The same caller pane refusal for a resume outside tmux.
		"resume-host-tmux": {args: []string{"--host", "tmux", "Member"}, resume: true},
	}
	results := map[string]map[string]string{}
	for _, rt := range runtimes {
		results[rt.name] = map[string]string{}
		for name, r := range rows {
			world := t.TempDir()
			root := storagetest.Seed(t, filepath.Join(world, "state"))
			if r.channel {
				if err := os.WriteFile(root.Config, []byte(`{"experimental":{"channel":true}}`), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			wrapper := filepath.Join(world, "bin")
			if err := os.Mkdir(wrapper, 0o700); err != nil {
				t.Fatal(err)
			}
			mark := filepath.Join(world, "ran")
			for _, fake := range r.fakes {
				if err := os.WriteFile(filepath.Join(wrapper, fake), []byte("#!/bin/sh\n: > \"$TMT_FAKE_MARK\"\n"), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			// No provider outside the wrapper directory resolves; the blocker
			// shadows any later one.
			path, err := providerblock.Guard(wrapper + ":/usr/bin:/bin")
			if err != nil {
				t.Fatal(err)
			}
			verb := "run"
			if r.resume {
				verb = "resume"
			}
			cmd := exec.CommandContext(ctx, rt.executable, append([]string{verb}, r.args...)...)
			cmd.Dir = world
			cmd.Env = clitest.RequireEnvironment(t, append(tmuxtest.GuardEnv(), "HOME="+world,
				rt.rootKey+"="+root.Dir, flavor.EnvHome+"="+root.Dir, "PATH="+path,
				"TMT_FAKE_MARK="+mark, "TMT_PTY_PANE=", "TMT_PTY_SOCKET="))
			out, err := clitest.CombinedOutput(cmd)
			status := 0
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				status = exit.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite", piSnapshotDSN(root))
			if err != nil {
				t.Fatal(err)
			}
			var identities, bindings int
			_ = db.QueryRowContext(ctx, `SELECT count(*) FROM identities`).Scan(&identities)
			_ = db.QueryRowContext(ctx, `SELECT count(*) FROM bindings`).Scan(&bindings)
			_ = db.Close()
			_, ran := os.Stat(mark)
			text := strings.ReplaceAll(strings.Join(strings.Fields(string(out)), " "), filepath.Base(rt.executable)+":", "<tmt>:")
			results[rt.name][name] = "exit=" + strconv.Itoa(status) + " " + text + " identities=" + strconv.Itoa(identities) +
				" bindings=" + strconv.Itoa(bindings) + " ran=" + strconv.FormatBool(ran == nil)
			t.Logf("%s %s: %s", rt.name, name, results[rt.name][name])
		}
	}
	refused := "exit=1 error: --model and --effort need a known agent whose driver can apply them; pass other flags after the command instead. No agent was launched identities=0 bindings=0 ran=false"
	for name := range rows {
		got := results["go"][name]
		switch name {
		case "channel-off-gemini":
			if got != "exit=1 error: Message channels require experimental.channel=true identities=0 bindings=0 ran=false" {
				t.Fatalf("Go %s = %s", name, got)
			}
		case "herdr-run", "herdr-resume":
			if got != "exit=3 error: The caller is not in the requested herdr host; no member was launched and no fallback was used "+
				"hint: Run the same command in a pane of the requested host, or select the built-in host identities=0 bindings=0 ran=false" {
				t.Fatalf("Go %s = %s", name, got)
			}
		case "host-claude-model", "resume-host-tmux":
			if got != "exit=3 error: The caller pane could not be verified; no member was launched and no fallback was used identities=0 bindings=0 ran=false" {
				t.Fatalf("Go %s = %s", name, got)
			}
		default:
			if got != refused {
				t.Fatalf("Go %s = %s; want %s", name, got, refused)
			}
		}
	}
	if native, ok := results["native"]; ok {
		for name := range rows {
			if native[name] != results["go"][name] {
				t.Fatalf("run %s\nGo:     %s\nnative: %s", name, results["go"][name], native[name])
			}
		}
	}
}

// TestRunInHerdrStaysUnported pins the CLI-25 slice 2 gap (Go only): a caller
// in a herdr pane keeps the not-available refusal until the external launch
// is ported, so nothing proceeds half-ported.
func TestRunInHerdrStaysUnported(t *testing.T) {
	inv := invocation{path: []string{"run"}, options: map[string]string{"host": "herdr"}, operands: []string{"Member", "claude"}}
	_, failure := prepareAgentRun(t.Context(), home.Root{Dir: t.TempDir()}, inv, func() bool { return true })
	if failure == nil || failure.Code != "HOST_NOT_AVAILABLE" || failure.Status != 3 ||
		failure.Message != "The requested launch host is not available in "+flavor.Binary+"." {
		t.Fatalf("herdr caller = %+v", failure)
	}
}
