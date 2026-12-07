package cli

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/providerblock"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// fakeDirectClaude is an independently started Claude for caller-session
// discovery: run plainly it runs one ordinary command as its child with
// Claude's documented caller variables (CLAUDE_PID is itself); run with
// --resume it records its argv and exits, as direct-session.e2e's resume
// wrapper does.
const fakeDirectClaude = `#!/bin/sh
if [ "$1" = "--resume" ]; then
  printf '%s\n' "$*" > "$FAKE_DIRECT_DIR/resume-args"
  exit 0
fi
CLAUDE_PID=$$ CLAUDE_CODE_SESSION_ID="$FAKE_DIRECT_SESSION" "$FAKE_DIRECT_TMT" config show > /dev/null 2> "$FAKE_DIRECT_DIR/observe.err"
printf '%s\n' "$?" > "$FAKE_DIRECT_DIR/observe.status"
`

// TestCallerSessionCommitThenResumeMatchesNative is the pair behind
// direct-session.e2e's Claude 'main' rows (:619): after the post-output
// worker admits an independently started Claude's session, the committed
// binding and session-preference rows, and a later 'resume Direct'
// (status, output and the provider argv), must match native's.
func TestCallerSessionCommitThenResumeMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 180*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tmuxPath, filepath.Join(bin, "tmux")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(fakeDirectClaude), 0o700); err != nil {
		t.Fatal(err)
	}
	type runtimeCase struct{ name, executable string }
	runtimes := []runtimeCase{{"go", launcher}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native})
	}
	results := map[string][]string{}
	for _, rt := range runtimes {
		results[rt.name] = callerSessionResumeOutcome(t, ctx, bin, rt.executable)
		for _, line := range results[rt.name] {
			t.Logf("%s: %s", rt.name, line)
		}
	}
	if native, ok := results["native"]; ok {
		for i := range max(len(native), len(results["go"])) {
			var g, n string
			if i < len(results["go"]) {
				g = results["go"][i]
			}
			if i < len(native) {
				n = native[i]
			}
			if g != n {
				t.Errorf("step %d\nGo:     %s\nnative: %s", i, g, n)
			}
		}
	}
}

func callerSessionResumeOutcome(t *testing.T, ctx context.Context, bin, executable string) []string {
	t.Helper()
	server := tmuxtest.Start(t)
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	const session = "50fec1a2-581c-4adc-924d-15c31cef4da4"
	env := append(tmuxtest.GuardEnv(), "HOME="+world, flavor.EnvHome+"="+root.Dir, "PATH="+bin+":"+clitest.ToolPath,
		"FAKE_DIRECT_DIR="+world, "FAKE_DIRECT_SESSION="+session, "FAKE_DIRECT_TMT="+executable)
	if flavor.NativeCompatible {
		env = append(env, "TMT_HOME="+root.Dir)
	}
	panePath, err := providerblock.Guard(bin + ":" + clitest.ToolPath)
	if err != nil {
		t.Fatal(err)
	}
	steps := filepath.Join(world, "step")
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "direct", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$3"; export PATH
"$1" name Direct -s > "$2.name" 2>&1; printf '%s\n' "$?" > "$2.name.status"
claude
: > "$2.observed"
until [ -e "$2.resume.go" ]; do sleep 0.05; done
"$1" resume Direct > "$2.resume.out" 2> "$2.resume.err"; printf '%s\n' "$?" > "$2.resume.status"
IFS= read -r keep
`, "fixture", executable, steps, panePath},
			Env: clitest.RequireEnvironment(t, env)}})
	if err != nil {
		t.Fatal(err)
	}
	wait := func(path, what string) {
		t.Helper()
		deadline := time.Now().Add(60 * time.Second)
		for {
			if _, err := os.Stat(path); err == nil {
				return
			}
			if ctx.Err() != nil || time.Now().After(deadline) {
				t.Fatalf("%s: %s never happened: %q", filepath.Base(executable), what,
					server.Run("capture-pane", "-p", "-t", pane.PaneID))
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	read := func(path string) string {
		data, _ := os.ReadFile(path)
		text := strings.TrimSpace(string(data))
		text = strings.ReplaceAll(text, world, "<world>")
		text = strings.ReplaceAll(text, filepath.Base(executable)+":", "<tmt>:")
		return strings.ReplaceAll(text, "\n", "\\n")
	}
	wait(steps+".observed", "the Claude caller's ordinary command")
	// The worker commits within its 500 ms budget before the command exits.
	outcome := []string{
		"name=" + read(steps+".name.status"),
		"observe=" + read(filepath.Join(world, "observe.status")) + " stderr=" + read(filepath.Join(world, "observe.err")),
		"binding " + callerSessionRow(t, ctx, root, "bindings"),
		"preferences " + callerSessionRow(t, ctx, root, "identity_session_preferences"),
	}
	if err := os.WriteFile(steps+".resume.go", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	wait(steps+".resume.status", "resume")
	return append(outcome,
		"resume="+read(steps+".resume.status")+" stdout="+read(steps+".resume.out")+" stderr="+read(steps+".resume.err"),
		"provider argv="+read(filepath.Join(world, "resume-args")))
}

// callerSessionRow is the table's single row as sorted column=value pairs,
// with process, time and generated coordinates reduced to set or null.
func callerSessionRow(t *testing.T, ctx context.Context, root home.Root, table string) string {
	t.Helper()
	db, err := sql.Open("sqlite", piSnapshotDSN(root))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, "SELECT * FROM "+table)
	if err != nil {
		return "error " + err.Error()
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			t.Fatal(err)
		}
		var fields []string
		for i, column := range columns {
			value := values[i]
			text := fmt.Sprint(value)
			if b, ok := value.([]byte); ok {
				text = string(b)
			}
			switch {
			case value == nil:
				text = "<null>"
			case strings.Contains(column, "pid") || strings.Contains(column, "_at") || strings.Contains(column, "start") ||
				strings.Contains(column, "time") || strings.Contains(column, "id") && column != "provider_session_id" &&
				column != "observed_provider_session_id" || strings.Contains(column, "socket") ||
				strings.Contains(column, "incarnation") || strings.Contains(column, "verified") || strings.Contains(column, "owner"):
				text = "<set>"
			}
			fields = append(fields, column+"="+text)
		}
		sort.Strings(fields)
		out = append(out, strings.Join(fields, " "))
	}
	return "[" + strings.Join(out, " | ") + "]"
}
