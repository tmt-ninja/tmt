package cli

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/providerblock"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// fakeFormClaude is an independently started Claude that reports one hook
// event at a time, when the test asks for it: CLAUDE_PID is itself, the
// payload is the step's file, and the hook's streams and status are kept.
const fakeFormClaude = `#!/bin/sh
n=0
while :; do
  n=$((n+1))
  until [ -e "$FAKE_FORM_DIR/go.$n" ] || [ -e "$FAKE_FORM_DIR/stop" ]; do sleep 0.05; done
  [ -e "$FAKE_FORM_DIR/stop" ] && exit 0
  CLAUDE_PID=$$ "$FAKE_FORM_TMT" __hook claude < "$FAKE_FORM_DIR/step.$n.json" > "$FAKE_FORM_DIR/out.$n" 2> "$FAKE_FORM_DIR/err.$n"
  printf '%s\n' "$?" > "$FAKE_FORM_DIR/status.$n.tmp"
  mv "$FAKE_FORM_DIR/status.$n.tmp" "$FAKE_FORM_DIR/status.$n"
done
`

// TestClaudeActivityEventsStoreFormsLikeNative is the pair behind
// activity-hooks.e2e's 'Claude form hooks record forms that close with
// waiting' (#6424), for what that row cannot show: after each hook of an
// independently started Claude, the stored activity and the provider_forms
// rows on both arms. Native: provider_hook_command.rs observe_activity_event
// :2473-2512 and the form record :2917-2980; hook_protocol.rs :152-175;
// provider_form.rs decode_claude.
//
// The steps: a start and a prompt admit the session (working); a question
// form opens a waiting period; the same tool call again is the same form; a
// permission request in that period is a second form; a finished tool ends
// the period; a finished tool while working changes nothing; a plan approval
// opens the next period, whose record drops the earlier period's forms; a
// subagent's question and another tool's PreToolUse are not forms.
func TestClaudeActivityEventsStoreFormsLikeNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 240*time.Second)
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
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(fakeFormClaude), 0o700); err != nil {
		t.Fatal(err)
	}
	type runtimeCase struct{ name, executable string }
	runtimes := []runtimeCase{{"go", launcher}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native})
	}
	results := map[string][]string{}
	for _, rt := range runtimes {
		results[rt.name] = claudeFormStepOutcomes(t, ctx, bin, rt.executable)
		for _, line := range results[rt.name] {
			t.Logf("%s: %s", rt.name, line)
		}
	}
	// What the Go arm must show whether or not native runs beside it.
	want := []string{"working kinds=[]", "waiting kinds=[question]", "waiting kinds=[question]", "waiting kinds=[question permission]",
		"working kinds=[question permission]", "working kinds=[question permission]", "waiting kinds=[planApproval]",
		"waiting kinds=[planApproval]", "waiting kinds=[planApproval]"}
	for i, state := range want {
		// Steps are numbered from the start; the first admits the session.
		if line := results["go"][i+1]; !strings.Contains(line, " activity="+state+" ") {
			t.Errorf("Go step %d: %s\nwant activity=%s", i+2, line, state)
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
				t.Errorf("step %d\nGo:     %s\nnative: %s", i+1, g, n)
			}
		}
	}
}

func claudeFormStepOutcomes(t *testing.T, ctx context.Context, bin, executable string) []string {
	t.Helper()
	server := tmuxtest.Start(t)
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	const session = "33333333-3333-4333-8333-333333333333"
	env := append(tmuxtest.GuardEnv(), "HOME="+world, flavor.EnvHome+"="+root.Dir, "PATH="+bin+":"+clitest.ToolPath,
		"FAKE_FORM_DIR="+world, "FAKE_FORM_TMT="+executable)
	if flavor.NativeCompatible {
		env = append(env, "TMT_HOME="+root.Dir)
	}
	panePath, err := providerblock.Guard(bin + ":" + clitest.ToolPath)
	if err != nil {
		t.Fatal(err)
	}
	hook := func(event, rest string) string {
		return `{"hook_event_name":"` + event + `","session_id":"` + session + `","source":"startup"` + rest + `}`
	}
	question := `,"tool_name":"AskUserQuestion","tool_use_id":"toolu_q","tool_input":{"questions":[{"question":"Which file?","header":"File",` +
		`"multiSelect":false,"options":[{"label":"a.txt","description":"first"},{"label":"b.txt"}]}]}`
	steps := []string{
		hook("SessionStart", ""),
		hook("UserPromptSubmit", `,"prompt":"work"`),
		hook("PreToolUse", question),
		hook("PreToolUse", question),
		hook("PermissionRequest", `,"tool_name":"Bash","tool_input":{"command":"ls <dir> & wait","timeout":1.50}`),
		hook("PostToolUse", `,"tool_name":"AskUserQuestion","tool_use_id":"toolu_q"`),
		hook("PostToolUse", `,"tool_name":"Bash"`),
		hook("PreToolUse", `,"tool_name":"ExitPlanMode","tool_use_id":"toolu_p","tool_input":{"plan":"1. write hello.txt"}`),
		hook("PreToolUse", `,"agent_id":"sub"`+question),
		hook("PreToolUse", `,"tool_name":"Bash","tool_input":{"command":"ls"}`),
	}
	for i, step := range steps {
		if err := os.WriteFile(filepath.Join(world, fmt.Sprintf("step.%d.json", i+1)), []byte(step), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "forms", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$3"; export PATH
"$1" name Form -s > "$2/name.out" 2>&1; printf '%s\n' "$?" > "$2/name.status"
claude
IFS= read -r keep
`, "fixture", executable, world, panePath},
			Env: clitest.RequireEnvironment(t, env)}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.WriteFile(filepath.Join(world, "stop"), nil, 0o600) })
	wait := func(path, what string) string {
		t.Helper()
		deadline := time.Now().Add(60 * time.Second)
		for {
			if data, err := os.ReadFile(path); err == nil {
				return strings.TrimSpace(string(data))
			}
			if ctx.Err() != nil || time.Now().After(deadline) {
				t.Fatalf("%s: %s never happened: %q", filepath.Base(executable), what,
					server.Run("capture-pane", "-p", "-t", pane.PaneID))
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	if status := wait(filepath.Join(world, "name.status"), "the bind"); status != "0" {
		out, _ := os.ReadFile(filepath.Join(world, "name.out"))
		t.Fatalf("%s: bind status %s: %s", filepath.Base(executable), status, out)
	}
	read := func(path string) string {
		data, _ := os.ReadFile(path)
		text := strings.ReplaceAll(strings.TrimSpace(string(data)), world, "<world>")
		text = strings.ReplaceAll(text, filepath.Base(executable)+":", "<tmt>:")
		return strings.ReplaceAll(text, "\n", "\\n")
	}
	var outcomes []string
	for i := range steps {
		n := i + 1
		if err := os.WriteFile(filepath.Join(world, fmt.Sprintf("go.%d", n)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		status := wait(filepath.Join(world, fmt.Sprintf("status.%d", n)), fmt.Sprintf("hook %d", n))
		// The hook's own output is compared from the first activity event
		// on: a start and a prompt print each arm's context.
		streams := ""
		if n > 2 {
			streams = fmt.Sprintf(" stdout=%q stderr=%q", read(filepath.Join(world, fmt.Sprintf("out.%d", n))),
				read(filepath.Join(world, fmt.Sprintf("err.%d", n))))
		}
		var activity string
		var kinds, forms []string
		queryStore(t, root, false, func(db *sql.DB) error {
			if err := db.QueryRowContext(ctx, `SELECT COALESCE((SELECT json_extract(driver_state,'$.activity.state')
				FROM identity_session_preferences WHERE provider_session_id=?),'none')`, session).Scan(&activity); err != nil {
				return err
			}
			// A form of the period shows its kind, its whole document, its
			// session and whether a provider version and a sent time are set.
			rows, err := db.QueryContext(ctx, `SELECT kind, kind || ' ' || document || ' session=' || provider_session ||
				' version=' || COALESCE(provider_version,'none') || ' sent=' || COALESCE(sent_ms,'none')
				FROM provider_forms ORDER BY opened_ms, kind`)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var kind, form string
				if err := rows.Scan(&kind, &form); err != nil {
					return err
				}
				kinds, forms = append(kinds, kind), append(forms, form)
			}
			return rows.Err()
		})
		outcomes = append(outcomes, fmt.Sprintf("step %d status=%s%s activity=%s kinds=[%s] forms=[%s]", n, status, streams, activity,
			strings.Join(kinds, " "), strings.Join(forms, " | ")))
	}
	return outcomes
}
