//go:build darwin || linux

package cli

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// CLI-26's open row: a bare registered Pi ('run pi', no name) launches under
// an automatic temporary name like native run.rs naming and select_command,
// reports it before the spawn (run.rs:688-695) and records the started
// session on that automatic identity.
func TestRunBarePiMatchesNative(t *testing.T) {
	world := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	goBinary := filepath.Join(world, flavor.Binary)
	buildPrivateFixture(t, ctx, goBinary, "../../cmd/tmt-go")
	fakePi := filepath.Join(world, "bin", "pi")
	if err := os.Mkdir(filepath.Dir(fakePi), 0o700); err != nil {
		t.Fatal(err)
	}
	buildPrivateFixture(t, ctx, fakePi, "../../test/fixtures/fakepi")
	type runtimeCase struct{ name, executable, rootKey, scope string }
	runtimes := []runtimeCase{{"go", goBinary, flavor.EnvHome, hookLaunchEnv}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native, "TMT_HOME", "TMT_LAUNCH_OBSERVATION"})
	}
	results := map[string]string{}
	for _, rt := range runtimes {
		results[rt.name] = barePiOutcome(t, ctx, world, rt.name, rt.executable, rt.rootKey, rt.scope, fakePi)
		t.Logf("%s: %s", rt.name, results[rt.name])
	}
	for _, part := range []string{"run=0 ", "<tmt>: Temporary name: pi-<auto>; name this agent with <tmt> this <name>",
		"identities=pi-<auto>/temporary", "session=11111111-1111-4111-8111-111111111111"} {
		if !strings.Contains(results["go"], part) {
			t.Fatalf("Go bare pi = %s; missing %q", results["go"], part)
		}
	}
	if native, ok := results["native"]; ok && native != results["go"] {
		t.Fatalf("bare pi\nGo:     %s\nnative: %s", results["go"], native)
	}
}

var barePiAutoName = regexp.MustCompile(`pi-[0-9a-f]{12}`)

func barePiOutcome(t *testing.T, ctx context.Context, world, name, executable, rootKey, scope, fakePi string) string {
	t.Helper()
	private := filepath.Join(world, name+"-bare")
	dir := filepath.Join(private, "pi")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	root := storagetest.Seed(t, filepath.Join(private, "state"))
	server := tmuxtest.Start(t)
	env := append(tmuxtest.GuardEnv(), "HOME="+filepath.Join(private, "home"),
		"XDG_CONFIG_HOME="+filepath.Join(private, "config"), rootKey+"="+root.Dir,
		"PATH="+filepath.Dir(fakePi)+":"+clitest.ToolPath)
	word := core.CommandWord
	var exports string
	for _, assignment := range []string{"PI_CODING_AGENT_DIR=" + filepath.Join(private, "pi-home"),
		"TMT_PI_FIXTURE_DIR=" + dir, "TMT_PI_FIXTURE_SCOPE=" + scope, "TMT_EXECUTABLE=" + executable,
		"TMT_PI_FIXTURE_MODEL=fixture/model", "TMT_PI_FIXTURE_TRANSCRIPT=1"} {
		exports += "export " + word(assignment) + "; "
	}
	status, stderr := filepath.Join(private, "run.status"), filepath.Join(private, "run.err")
	// The pane must resolve pi to the fake, never a real Pi (exit 97).
	script := `[ "$(command -v pi)" = ` + word(fakePi) + ` ] || { printf '97\n' > ` + word(status) + `; exit 97; }; ` +
		exports + word(executable) + " run pi 2>" + word(stderr) + `; printf '%s\n' "$?" > ` + word(status) +
		"; IFS= read -r ignored"
	options := append([]string{"new-window", "-d", "-t", "=t:", "-P", "-F", "#{pane_id}"}, clitest.PaneEnvironment(t, env)...)
	pane := strings.TrimSpace(server.Run(append(options, "/bin/sh -c "+word(script))...))
	t.Cleanup(func() {
		if t.Failed() {
			text, _ := os.ReadFile(stderr)
			t.Logf("%s pane:\n%s\nrun stderr: %s", name, server.Run("capture-pane", "-p", "-t", pane), text)
		}
	})
	exists := func(path string) func() bool {
		return func() bool { _, err := os.Stat(path); return err == nil }
	}
	trigger := func(step string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, step), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	query := func(sqlText string, scan ...any) bool {
		db, err := sql.Open("sqlite", piSnapshotDSN(root))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		return db.QueryRowContext(ctx, sqlText).Scan(scan...) == nil
	}
	waitForManagedPi(t, ctx, exists(filepath.Join(dir, "ready")))
	for _, step := range []string{"forged", "startup"} {
		trigger(step)
		waitForManagedPi(t, ctx, exists(filepath.Join(dir, step+".done")))
	}
	var session string
	waitForManagedPi(t, ctx, func() bool {
		return query(`SELECT observed_provider_session_id FROM bindings WHERE observed_provider_session_id IS NOT NULL`, &session)
	})
	var identities, lifetime string
	query(`SELECT canonical_name, lifetime FROM identities WHERE retired_at_ms IS NULL ORDER BY canonical_name`, &identities, &lifetime)
	trigger("stop")
	waitForManagedPi(t, ctx, func() bool {
		data, err := os.ReadFile(status)
		return err == nil && len(data) != 0
	})
	code, _ := os.ReadFile(status)
	text, _ := os.ReadFile(stderr)
	var lines []string
	for line := range strings.Lines(string(text)) {
		// The border hint names each run's private tmux socket.
		if !strings.Contains(line, "pane borders are off") {
			lines = append(lines, strings.TrimSpace(line))
		}
	}
	report := strings.ReplaceAll(strings.Join(lines, " | "), filepath.Base(executable)+":", "<tmt>:")
	report = strings.ReplaceAll(report, " "+filepath.Base(executable)+" this", " <tmt> this")
	return barePiAutoName.ReplaceAllString("run="+strings.TrimSpace(string(code))+" stderr="+report+
		" identities="+identities+"/"+lifetime+" session="+session, "pi-<auto>")
}
