package cli

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
	// Every tmux command of a hook goes through the tracing wrapper.
	trace := tmuxtest.TraceWrapper(t, bin)
	// The provider is a compiled process named claude: the caller proof
	// reads the process name, which for a script is its interpreter's on
	// macOS (ps comm of a '#!/bin/sh' file is /bin/sh).
	claudeFake := filepath.Join(bin, "claude")
	buildPrivateFixture(t, ctx, claudeFake, "../../test/fixtures/fakeclaude")
	type runtimeCase struct{ name, executable string }
	runtimes := []runtimeCase{{"go", launcher}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native})
	}
	results := map[string][]string{}
	for _, rt := range runtimes {
		results[rt.name], _ = claudeFormStepOutcomes(t, ctx, bin, rt.executable, claudeFake, trace, false)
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
	// Every observed event reaches tmux for its caller proof; the
	// workspace note adds no command in the hook's window on either arm.
	for _, step := range []int{3, 4, 5, 6, 8} {
		if line := results["go"][step-1]; !strings.Contains(line, " tmux=some ") {
			t.Errorf("Go step %d issued no tmux command: %s", step, line)
		}
	}
	// A finished tool while the session works (step 7) reads the stored
	// state and stops: no tmux command at all, as native's shortcut
	// (:2484-2507). The two events that are not activity (steps 9, 10)
	// observe nothing either.
	for _, step := range []int{7, 9, 10} {
		if line := results["go"][step-1]; !strings.Contains(line, " tmux=none ") {
			t.Errorf("Go step %d issued tmux commands: %s", step, line)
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

// TestClaudeActivityThroughALinkedTmuxSocketMatchesNative is the same
// observation with the provider's TMUX naming the server by a symbolic link
// to its socket. Both arms compare the path in TMUX with the path tmux
// prints for the server, as text: native's display-message proof
// (tmux/caller.rs resolve :82-131, fields[1] == context.socket) and Go's
// scoped list (cli/caller.go, snapshot.Pane.Server == socket). So neither
// arm is expected to observe any event: the stored activity stays as the
// bind left it and no form is stored. The arms are compared line by line,
// each hook's status and output included.
func TestClaudeActivityThroughALinkedTmuxSocketMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 240*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	trace := tmuxtest.TraceWrapper(t, bin)
	claudeFake := filepath.Join(bin, "claude")
	buildPrivateFixture(t, ctx, claudeFake, "../../test/fixtures/fakeclaude")
	// The events that need the caller proof: the start, the prompt and the
	// four activity events. Native refuses each once and quietly: one
	// display-message, no output (resolve returns unavailable, which
	// observe_main_event ends as Stop::UnboundSession,
	// provider_hook_command.rs :2543-2562). A finished tool while nothing
	// waits and the two events that are not activity reach no tmux.
	proved := map[int]bool{1: true, 2: true, 3: true, 4: true, 5: true, 8: true}
	check := func(arm string, lines []string, issued [][]string, command string) {
		t.Helper()
		for i, line := range lines {
			n := i + 1
			t.Logf("%s: %s", arm, line)
			if !strings.Contains(line, " activity=none kinds=[] ") {
				t.Errorf("%s observed an event through a linked socket path: %s", arm, line)
			}
			if n > 2 && !strings.Contains(line, ` status=0 output="" `) {
				t.Errorf("%s step %d: a refused caller is quiet; got %s", arm, n, line)
			}
			want := []string{}
			if proved[n] {
				want = []string{command}
			}
			if got := issued[i]; len(got) != len(want) || (command != "" && !slices.Equal(got, want)) {
				t.Errorf("%s step %d issued %d tmux commands %v, want %d %v", arm, n, len(got), got, len(want), want)
			}
		}
	}
	// Go's one command may be its scoped list-panes where native's is
	// display-message (the recorded difference in kind at the same count):
	// with no command named, check pins its count alone.
	goLines, goIssued := claudeFormStepOutcomes(t, ctx, bin, launcher, claudeFake, trace, true)
	check("go", goLines, goIssued, "")
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if !flavor.NativeCompatible || native == "" {
		return
	}
	nativeLines, nativeIssued := claudeFormStepOutcomes(t, ctx, bin, native, claudeFake, trace, true)
	check("native", nativeLines, nativeIssued, "display-message")
	for i := range max(len(nativeLines), len(goLines)) {
		var g, n string
		if i < len(goLines) {
			g = goLines[i]
		}
		if i < len(nativeLines) {
			n = nativeLines[i]
		}
		if g != n {
			t.Errorf("step %d\nGo:     %s\nnative: %s", i+1, g, n)
		}
	}
}

// With linked set, the provider is started with a TMUX whose socket path is
// a symbolic link to the server's own socket: the caller is bound under the
// path tmux gave its pane, and every hook then names the server by the link.
// The second result is each step's tmux commands, in order.
func claudeFormStepOutcomes(t *testing.T, ctx context.Context, bin, executable, claudeFake, trace string, linked bool) ([]string, [][]string) {
	t.Helper()
	// The shared fake's own session.
	const session = "55555555-5555-4555-8555-555555555555"
	server := tmuxtest.Start(t)
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	claudeDir := filepath.Join(world, "claude-fixture")
	if err := os.Mkdir(claudeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Started by hand in a bound pane, with no launch hooks of TMT's.
	env := append(tmuxtest.GuardEnv(), "HOME="+world, flavor.EnvHome+"="+root.Dir, "PATH="+bin+":"+clitest.ToolPath,
		"TMT_EXECUTABLE="+executable, "TMT_FAKE_CLAUDE_WRAPPED=1",
		"CLAUDE_CONFIG_DIR="+filepath.Join(world, "claude-config"), "TMT_FAKE_CLAUDE="+claudeDir)
	if flavor.NativeCompatible {
		env = append(env, "TMT_HOME="+root.Dir)
	}
	panePath, err := providerblock.Guard(bin + ":" + clitest.ToolPath)
	if err != nil {
		t.Fatal(err)
	}
	hook := func(event, rest string) string {
		return `{"hook_event_name":"` + event + `","session_id":"` + session + `"` + rest + `}`
	}
	question := `,"tool_name":"AskUserQuestion","tool_use_id":"toolu_q","tool_input":{"questions":[{"question":"Which file?","header":"File",` +
		`"multiSelect":false,"options":[{"label":"a.txt","description":"first"},{"label":"b.txt"}]}]}`
	// Steps 1 and 2 are the fake's own start and prompt.
	payloads := []string{
		hook("PreToolUse", question),
		hook("PreToolUse", question),
		hook("PermissionRequest", `,"tool_name":"Bash","tool_input":{"command":"ls <dir> & wait","timeout":1.50}`),
		hook("PostToolUse", `,"tool_name":"AskUserQuestion","tool_use_id":"toolu_q"`),
		hook("PostToolUse", `,"tool_name":"Bash"`),
		hook("PreToolUse", `,"tool_name":"ExitPlanMode","tool_use_id":"toolu_p","tool_input":{"plan":"1. write hello.txt"}`),
		hook("PreToolUse", `,"agent_id":"sub"`+question),
		hook("PreToolUse", `,"tool_name":"Bash","tool_input":{"command":"ls"}`),
	}
	steps := []string{"startup", "context-prompt"}
	for i, payload := range payloads {
		name := fmt.Sprintf("s%d", i+3)
		if err := os.WriteFile(filepath.Join(claudeDir, name+".json"), []byte(payload), 0o600); err != nil {
			t.Fatal(err)
		}
		steps = append(steps, "payload "+name)
	}
	marks := filepath.Join(world, "step")
	var link string
	if linked {
		link = filepath.Join(world, "socket-link")
		if err := os.Symlink(server.Socket, link); err != nil {
			t.Fatal(err)
		}
	}
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "forms", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$4"; export PATH
[ "$(command -v claude)" = "$2" ] || { printf '97\n' > "$3.name"; exit 97; }
/bin/stty -echo || exit
"$1" name Form -s > "$3.name.out" 2>&1; printf '%s\n' "$?" > "$3.name.tmp" && /bin/mv "$3.name.tmp" "$3.name"
[ -z "$5" ] || { TMUX="$5,${TMUX#*,}"; export TMUX; }
claude 2> "$3.err"
IFS= read -r keep
`, "fixture", executable, claudeFake, marks, panePath, link},
			Env: clitest.RequireEnvironment(t, env)}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(server.Run("capture-pane", "-p", "-t", pane.PaneID))
		}
	})
	wait := func(path, what string) string {
		t.Helper()
		for {
			if data, err := os.ReadFile(path); err == nil {
				return strings.TrimSpace(string(data))
			}
			select {
			case <-ctx.Done():
				stderr, _ := os.ReadFile(marks + ".err")
				t.Fatalf("%s: %s: %v; claude stderr %q", filepath.Base(executable), what, ctx.Err(), stderr)
			case <-time.After(25 * time.Millisecond):
			}
		}
	}
	if status := wait(marks+".name", "the bind"); status != "0" {
		out, _ := os.ReadFile(marks + ".name.out")
		t.Fatalf("%s: bind status %s: %s", filepath.Base(executable), status, out)
	}
	wait(filepath.Join(claudeDir, "ready"), "claude ready")
	var outcomes []string
	var issued [][]string
	for i, step := range steps {
		n := i + 1
		if err := os.WriteFile(trace, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		server.Run("send-keys", "-t", pane.PaneID, "-l", step)
		server.Run("send-keys", "-t", pane.PaneID, "Enter")
		reported := wait(filepath.Join(claudeDir, strings.TrimPrefix(step, "payload ")), fmt.Sprintf("hook %d", n))
		// A start and a prompt print each arm's own context; from the first
		// activity event on the hook's status and output are compared.
		if n <= 2 {
			reported = ""
		}
		// A hook's workspace note is captured after its output: the trace
		// is read once it has kept its size across 25 polls.
		size, quiet := int64(-1), 0
		for quiet < 25 {
			info, err := os.Stat(trace)
			if err != nil || ctx.Err() != nil {
				t.Fatalf("trace after hook %d: %v, %v", n, err, ctx.Err())
			}
			if info.Size() != size {
				size, quiet = info.Size(), 0
			} else {
				quiet++
			}
			time.Sleep(20 * time.Millisecond)
		}
		traced, err := os.ReadFile(trace)
		if err != nil {
			t.Fatal(err)
		}
		// The arms are compared on whether a hook reached tmux at all. Which
		// commands the caller observation issues is not this pair's: native
		// asks display-message and list-panes where Go asks list-panes
		// (run 47897581687; an open PORTING line), so the list is logged.
		commands := "none"
		list := tmuxtest.TraceCommands(traced)
		issued = append(issued, list)
		if len(list) != 0 {
			commands = "some"
			t.Logf("%s: step %d tmux commands: %s", filepath.Base(executable), n, strings.Join(list, " "))
		}
		// Through a linked socket the arms are compared on how many
		// commands a hook costs, not only on whether it reached tmux.
		if linked {
			commands = fmt.Sprint(len(list))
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
		outcomes = append(outcomes, fmt.Sprintf("step %d %s activity=%s kinds=[%s] tmux=%s forms=[%s]", n, reported, activity,
			strings.Join(kinds, " "), commands, strings.Join(forms, " | ")))
	}
	server.Run("send-keys", "-t", pane.PaneID, "-l", "exit")
	server.Run("send-keys", "-t", pane.PaneID, "Enter")
	return outcomes, issued
}

// TestLaunchedClaudeActivityEventsStoreFormsLikeNative is the same
// observation for a Claude that TMT launched ('run'): its hooks carry the
// launch's owner, so the caller is proved through the launch capture and not
// through the ownerless pane (cli/hook_claude_activity.go, the launched
// branch). The shared fake Claude sends each payload on request.
func TestLaunchedClaudeActivityEventsStoreFormsLikeNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 240*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	claudeFake := filepath.Join(bin, "claude")
	buildPrivateFixture(t, ctx, claudeFake, "../../test/fixtures/fakeclaude")
	tmuxtest.TraceWrapper(t, bin)
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native, "TMT_HOME"})
	}
	results := map[string][]string{}
	for _, rt := range runtimes {
		results[rt.name] = launchedClaudeFormOutcomes(t, ctx, rt.executable, rt.rootKey, bin, claudeFake)
		for _, line := range results[rt.name] {
			t.Logf("%s: %s", rt.name, line)
		}
	}
	for i, state := range []string{"working kinds=[]", "waiting kinds=[question]", "waiting kinds=[question permission]",
		"working kinds=[question permission]", "waiting kinds=[planApproval]"} {
		if line := results["go"][i]; !strings.Contains(line, " activity="+state+" ") {
			t.Errorf("Go %s\nwant activity=%s", line, state)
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

func launchedClaudeFormOutcomes(t *testing.T, ctx context.Context, executable, rootKey, bin, claudeFake string) []string {
	t.Helper()
	// The shared fake's own session.
	const session = "55555555-5555-4555-8555-555555555555"
	server := tmuxtest.Start(t)
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	claudeDir := filepath.Join(world, "claude-fixture")
	if err := os.Mkdir(claudeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	hook := func(event, rest string) string {
		return `{"hook_event_name":"` + event + `","session_id":"` + session + `"` + rest + `}`
	}
	steps := []struct{ name, payload string }{
		{"question", hook("PreToolUse", `,"tool_name":"AskUserQuestion","tool_use_id":"toolu_q","tool_input":{"questions":[{"question":"Which file?",`+
			`"options":[{"label":"a.txt"},{"label":"b.txt"}]}]}`)},
		// A repeated member reaches the hook as written (the fake sends the
		// file's bytes): the summary keeps it once, first place, last value.
		{"permission", hook("PermissionRequest", `,"tool_name":"Bash","tool_input":{"command":"ls","timeout":1.0,"command":"ls -l"}`)},
		// An envelope member the typed decoder does not name, given twice:
		// both arms take the event (serde ignores a member its struct has
		// not, each time; hook_protocol.rs decode_activity :152-175).
		{"finished", hook("PostToolUse", `,"tool_name":"Bash","cwd":"/first","cwd":"/second"`)},
		{"plan", hook("PreToolUse", `,"tool_name":"ExitPlanMode","tool_use_id":"toolu_p","tool_input":{"plan":"1. write hello.txt"}`)},
	}
	for _, step := range steps {
		if err := os.WriteFile(filepath.Join(claudeDir, step.name+".json"), []byte(step.payload), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	env := append(tmuxtest.GuardEnv(), "HOME="+world, rootKey+"="+root.Dir, flavor.EnvHome+"="+root.Dir,
		"PATH="+bin+":"+clitest.ToolPath, "TMT_EXECUTABLE="+executable,
		"CLAUDE_CONFIG_DIR="+filepath.Join(world, "claude-config"), "TMT_FAKE_CLAUDE="+claudeDir)
	panePath, err := providerblock.Guard(bin + ":" + clitest.ToolPath)
	if err != nil {
		t.Fatal(err)
	}
	marks := filepath.Join(world, "step")
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "claude-forms", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$4"; export PATH
[ "$(command -v claude)" = "$2" ] || { printf '97\n' > "$3.run"; exit 97; }
/bin/stty -echo || exit
"$1" run --save Worker claude 2> "$3.err"; printf '%s\n' "$?" > "$3.run.tmp" && /bin/mv "$3.run.tmp" "$3.run"
printf '0\n' > "$3.settled.tmp" && /bin/mv "$3.settled.tmp" "$3.settled"
IFS= read -r keep
`, "fixture", executable, claudeFake, marks, panePath},
			Env: clitest.RequireEnvironment(t, env)}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(server.Run("capture-pane", "-p", "-t", pane.PaneID))
		}
	})
	t.Cleanup(func() { waitPrivateLaunchSettled(t, marks+".settled", root) })
	poll := func(what string, ready func() bool) {
		t.Helper()
		for !ready() {
			select {
			case <-ctx.Done():
				stderr, _ := os.ReadFile(marks + ".err")
				t.Fatalf("%s: %s: %v; run stderr %q", filepath.Base(executable), what, ctx.Err(), stderr)
			case <-time.After(25 * time.Millisecond):
			}
		}
	}
	exists := func(path string) func() bool {
		return func() bool { _, err := os.Stat(path); return err == nil }
	}
	send := func(text string) {
		server.Run("send-keys", "-t", pane.PaneID, "-l", text)
		server.Run("send-keys", "-t", pane.PaneID, "Enter")
	}
	stored := func(what, reported string) string {
		var activity string
		var kinds, forms []string
		queryStore(t, root, false, func(db *sql.DB) error {
			if err := db.QueryRowContext(ctx, `SELECT COALESCE((SELECT json_extract(driver_state,'$.activity.state')
				FROM identity_session_preferences WHERE provider_session_id=?),'none')`, session).Scan(&activity); err != nil {
				return err
			}
			rows, err := db.QueryContext(ctx, `SELECT kind, kind || ' ' || document || ' version=' || COALESCE(provider_version,'none')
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
		return fmt.Sprintf("%s %s activity=%s kinds=[%s] forms=[%s]", what, reported, activity, strings.Join(kinds, " "), strings.Join(forms, " | "))
	}
	poll("claude ready", exists(filepath.Join(claudeDir, "ready")))
	poll("claude admitted", func() bool { return claudeWorkerRunning(t, ctx, root) })
	send("startup")
	poll("claude startup", exists(filepath.Join(claudeDir, "startup")))
	// The fake's own prompt step: a prompt of its session, which opens the turn.
	send("context-prompt")
	poll("claude prompt", exists(filepath.Join(claudeDir, "context-prompt")))
	// The prompt's context differs by arm's wording elsewhere; only the
	// stored state after it is compared.
	outcomes := []string{stored("prompt", "")}
	for _, step := range steps {
		send("payload " + step.name)
		poll("hook "+step.name, exists(filepath.Join(claudeDir, step.name)))
		reported, err := os.ReadFile(filepath.Join(claudeDir, step.name))
		if err != nil {
			t.Fatal(err)
		}
		outcomes = append(outcomes, stored(step.name, string(reported)))
	}
	send("exit")
	poll("claude run exit", exists(marks+".run"))
	return outcomes
}
