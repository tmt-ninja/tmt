//go:build darwin || linux

package cli

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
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

// PROBE (not for merge): the embedded Codex after-end start table of
// TestPrivateEmbeddedCodexSessionEndThenResume, run on Go and native in a
// private tmux server, comparing each stage's binding row and output.
func TestProbeEmbeddedCodexAfterEndMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher, fake := filepath.Join(bin, flavor.Binary), filepath.Join(bin, "codex")
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	buildPrivateFixture(t, ctx, fake, "../../test/fixtures/fakeprovider")
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tmuxPath, filepath.Join(bin, "tmux")); err != nil {
		t.Fatal(err)
	}
	runtimes := [][2]string{{"go", launcher}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, [2]string{"native", native})
	}
	results := map[string][]string{}
	for _, rt := range runtimes {
		t.Logf("arm %s", rt[0])
		results[rt[0]] = probeEmbeddedAfterEnd(t, ctx, rt[0], rt[1], bin, fake)
	}
	for i, row := range results["go"] {
		t.Logf("go     %s", row)
		if native, ok := results["native"]; ok && i < len(native) {
			t.Logf("native %s", native[i])
		}
	}
	if native, ok := results["native"]; ok && strings.Join(native, "\n") != strings.Join(results["go"], "\n") {
		t.Fatal("embedded Codex after-end table differs from native")
	}
}

func probeEmbeddedAfterEnd(t *testing.T, ctx context.Context, name, executable, bin, fake string) []string {
	t.Helper()
	server := tmuxtest.Start(t)
	world := t.TempDir()
	providerHome := filepath.Join(world, "codex-home")
	if err := os.Mkdir(providerHome, 0700); err != nil {
		t.Fatal(err)
	}
	installPrivateCodexStop(t, providerHome, executable)
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "probe-" + name, Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-ic", `
PATH="$1"; export PATH
[ "$(command -v codex)" = "$3" ] || exit 91
/bin/stty -echo || exit
"$2" run --save Worker "$3"
printf '%s\n' "$?" > "$4/run-exit.tmp" && /bin/mv "$4/run-exit.tmp" "$4/run-exit" || exit
IFS= read -r keep
`, "fixture", bin, executable, fake, world},
			Env: clitest.RequireEnvironment(t, append(tmuxtest.GuardEnv(), flavor.EnvHome+"="+root.Dir, "TMT_HOME="+root.Dir,
				"HOME="+world, "CODEX_HOME="+providerHome, "TMT_GO_CODEX_HOOK_FIXTURE="+world, "TMT_EXECUTABLE="+executable))}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(server.Run("capture-pane", "-p", "-t", pane.PaneID))
		}
	})
	row := func() string {
		db, err := sql.Open("sqlite", piSnapshotDSN(root))
		if err != nil {
			return "db:" + err.Error()
		}
		defer db.Close()
		var state, transition, session, refusal sql.NullString
		_ = db.QueryRowContext(ctx, `SELECT runtime_state, last_transition, observed_provider_session_id, runtime_start_refusal FROM bindings`).
			Scan(&state, &transition, &session, &refusal)
		thread := strings.NewReplacer("60000000-0000-4000-8000-000000000001", "1", "60000000-0000-4000-8000-000000000002", "2").
			Replace(session.String)
		return state.String + "/" + transition.String + "/" + thread + "/" + refusal.String
	}
	readStage := func(stage string) string {
		t.Helper()
		var data []byte
		waitForPrivateFake(t, ctx, func() (bool, error) {
			var err error
			data, err = os.ReadFile(filepath.Join(world, stage))
			if os.IsNotExist(err) {
				return false, nil
			}
			return err == nil, err
		})
		return string(data)
	}
	_ = readStage("provider-ready")
	waitForPrivateFake(t, ctx, func() (bool, error) { return strings.HasPrefix(row(), "running/"), nil })
	var rows []string
	for _, stage := range []string{"start", "end", "resume", "stale-end", "compact", "stale-compact", "resume-end",
		"clear", "stale-fork", "clear-end", "fork"} {
		server.Run("send-keys", "-t", pane.PaneID, "-l", stage)
		server.Run("send-keys", "-t", pane.PaneID, "Enter")
		output := readStage(stage)
		kind := "empty"
		switch {
		case strings.Contains(output, "lifecycle context unavailable"):
			kind = "unavailable"
		case strings.Contains(output, "hookSpecificOutput"):
			kind = "context"
		case output != "":
			kind = "other:" + output
		}
		rows = append(rows, stage+"="+row()+" ["+kind+"]")
	}
	server.Run("send-keys", "-t", pane.PaneID, "-l", "quit")
	server.Run("send-keys", "-t", pane.PaneID, "Enter")
	_ = readStage("run-exit")
	return rows
}
