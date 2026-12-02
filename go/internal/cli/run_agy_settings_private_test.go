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
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// TestRunAgyEffortRefusalMatchesNative pins native run.rs
// new_launch_settings_admitted for Antigravity: AgyLifecycle::resume_settings
// refuses any effort, before the channel and before anything starts.
func TestRunAgyEffortRefusalMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	// A launched agy would only leave its mark; none is expected.
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte("#!/bin/sh\n: > \"$TMT_AGY_MARK\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native, "TMT_HOME"})
	}
	rows := map[string][]string{
		"effort":         {"run", "--effort", "high", "Member", "agy"},
		"effort-channel": {"run", "--effort", "high", "--channel", "Member", "agy"},
		"model-effort":   {"run", "--model", "m", "--effort", "high", "Member", "agy"},
	}
	results := map[string]map[string]string{}
	for _, rt := range runtimes {
		results[rt.name] = map[string]string{}
		for row, args := range rows {
			world := t.TempDir()
			root := storagetest.Seed(t, filepath.Join(world, "state"))
			mark := filepath.Join(world, "agy-ran")
			// Channels are enabled, so the effort refusal is what answers first.
			if err := os.WriteFile(root.Config, []byte(`{"experimental":{"channel":true}}`), 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(ctx, rt.executable, args...)
			cmd.Dir = world
			cmd.Env = clitest.RequireEnvironment(t, append(tmuxtest.GuardEnv(), "HOME="+world,
				rt.rootKey+"="+root.Dir, flavor.EnvHome+"="+root.Dir, "PATH="+bin+":"+clitest.ToolPath,
				"TMT_AGY_MARK="+mark, "TMT_PTY_PANE=", "TMT_PTY_SOCKET="))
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
			results[rt.name][row] = "exit=" + strconv.Itoa(status) + " " + text + " identities=" + strconv.Itoa(identities) +
				" bindings=" + strconv.Itoa(bindings) + " agy-ran=" + strconv.FormatBool(ran == nil)
			t.Logf("%s %s: %s", rt.name, row, results[rt.name][row])
		}
	}
	want := "exit=1 error: --model and --effort need a known agent whose driver can apply them; pass other flags after the command instead. No agent was launched identities=0 bindings=0 agy-ran=false"
	for row := range rows {
		if results["go"][row] != want {
			t.Fatalf("Go %s = %s; want %s", row, results["go"][row], want)
		}
	}
	if native, ok := results["native"]; ok {
		for row := range rows {
			if native[row] != results["go"][row] {
				t.Fatalf("run %s\nGo:     %s\nnative: %s", row, results["go"][row], native[row])
			}
		}
	}
}
