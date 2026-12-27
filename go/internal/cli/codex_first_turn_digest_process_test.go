package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
)

// The bottom of a resumed Codex in a window of 60 columns, where its status row
// takes two lines, with IN for its input line.
var codexFirstTurnFrame = "• the earlier answer\r\n\r\n" + strings.Repeat("─", 60) + "\r\nIN\r\n" + strings.Repeat("─", 60) + "\r\n" +
	"  GPT-6.3 Astra low fast · ~/dev/tmux-team · Approve for me\r\n  · Context 0% used · weekly 95% left\r\n" +
	"  ← for agents · ? for shortcuts  ⚠ 9 warnings · f2 to view\r\n"

// A resumed Codex sends its first hook with its first turn, so it never
// reports that it is idle. A message that the Digest held reaches it without a
// typed turn, but not while a dialog, a draft, a running turn or an unknown
// screen is in front of it.
func TestResumedCodexGetsItsHeldMessageBeforeItsFirstTurn(t *testing.T) {
	for _, host := range []string{"tmux", "pty"} {
		t.Run(host, func(t *testing.T) {
			runCLIWorlds(t, false, func(t *testing.T, w *cliProcessWorld) {
				codexFirstTurnDigest(t, w, host)
			})
		})
	}
}

func codexFirstTurnDigest(t *testing.T, w *cliProcessWorld, host string) {
	scenario := w.providerScenario()
	owner := scenario.owner()
	member := field(owner.jsonCommand("identity", "create", "Member"), "identity.id").(string)
	turns, home := filepath.Join(w.sandbox, "turns"), filepath.Join(w.sandbox, "home")
	for _, dir := range []string{turns, home} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	bin := filepath.Join(w.sandbox, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	codex := filepath.Join(bin, "codex")
	buildPrivateFixture(t, w.ctx, codex, "../../test/fixtures/fakeprovider")
	pane := scenario.shell()
	env := scenario.paneEnv(home)
	env["PATH"] = bin + string(os.PathListSeparator) + env["PATH"]
	env["TMT_TEST_TURN_DIR"], env["TMT_EXECUTABLE"] = turns, w.executable
	keys := func(text string) {
		scenario.server.Run("send-keys", "-t", pane, "-l", text)
		scenario.server.Run("send-keys", "-t", pane, "Enter")
	}
	wait := func(what string, done func() bool) {
		t.Helper()
		for deadline := time.Now().Add(15 * time.Second); !done(); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s did not happen; pane:\n%s", what, scenario.server.Run("capture-pane", "-p", "-t", pane))
			}
		}
	}
	running := func() (pid int64) {
		rows := w.rows(`SELECT b.runtime_pid AS pid FROM bindings b JOIN identities i ON i.id=b.identity_id
			WHERE i.name='Member' AND b.runtime_state='running' AND b.launch_owner_pid IS NOT NULL`)
		if len(rows) == 1 {
			pid, _ = rows[0]["pid"].(int64)
		}
		return pid
	}
	hook := func(step string, input map[string]any) {
		t.Helper()
		input["session_id"], input["model"], input["turn_id"] = codexHookSession, "gpt-6", "first-turn"
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		writeFixture(t, filepath.Join(turns, step), string(body))
		keys(step)
		wait(step, func() bool { _, err := os.Stat(filepath.Join(turns, step+".done")); return err == nil })
	}

	// The first process has one turn and ends.
	first := filepath.Join(w.sandbox, "first.log")
	scenario.typeCommand(pane, env, first, w.executable, "run", "--no-channel", "-s", "Member", codex)
	wait("the first start", func() bool { return running() != 0 })
	old := running()
	hook("start", map[string]any{"hook_event_name": "SessionStart", "source": "startup"})
	hook("prompt", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "hello"})
	hook("stop", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "done"})
	keys("exit")
	if status := scenario.exitStatus(first); status != "0" {
		t.Fatalf("first run exit = %s", status)
	}

	lead := field(owner.jsonCommand("identity", "create", "Lead"), "identity.id").(string)
	owner.jsonCommand("identity", "create", "Peer")
	if policy := owner.api("digest.policy.set", map[string]any{"identityId": member, "ownerIdentityId": lead, "setterIdentityId": lead,
		"expectedRevision": 0, "untilMs": time.Now().Add(10 * time.Minute).UnixMilli()}, ""); policy.status != 0 {
		t.Fatalf("digest policy: %d %v", policy.status, policy.body)
	}

	var builtIn *builtInOwner
	if host == "pty" {
		builtIn = ownBuiltInMember(t, owner, "Member")
	}
	resumed := filepath.Join(w.sandbox, "resumed.log")
	scenario.typeCommand(pane, env, resumed, w.executable, "resume", "--host", host, "--no-channel", "Member")
	wait("the resume", func() bool { pid := running(); return pid != 0 && pid != old })
	if builtIn != nil {
		builtIn.record()
	}
	request := field(owner.jsonCommand("talk", "Member", "held note", "--detach", "--identity", "Peer"), "requestId").(string)
	if due := owner.api("digest.checklist.dueNow", map[string]any{"identityId": member}, ""); due.status != 0 || due.body["heldCount"] != float64(1) {
		t.Fatalf("held before the first turn: %d %v", due.status, due.body)
	}

	bound := w.rows("SELECT pane_id FROM bindings WHERE identity_id=" + sqlText(member))
	if len(bound) != 1 {
		t.Fatalf("binding = %v", bound)
	}
	place := bound[0]["pane_id"].(string)
	screen := func() string {
		if host == "tmux" {
			return scenario.server.Run("capture-pane", "-p", "-t", place)
		}
		text, err := pty.CapturePane(context.Background(), filepath.Join(w.root, "pty", place+".sock"), place, 0)
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	// The stand-in prints nothing: the test draws on its terminal.
	tty := "/dev/" + strings.TrimSpace(string(w.tool("/bin/ps", "-p", strconv.FormatInt(running(), 10), "-o", "tty=").Stdout))
	draw := func(input string) {
		t.Helper()
		out, err := os.OpenFile(tty, os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, err = out.WriteString("\x1b[2J\x1b[H" + strings.Replace(codexFirstTurnFrame, "IN", input, 1))
		if closed := out.Close(); err != nil || closed != nil {
			t.Fatal(err, closed)
		}
		lines := strings.Split(input, "\r\n")
		wait("the drawn screen", func() bool {
			text := screen()
			return strings.Contains(text, lines[len(lines)-1]) && strings.Contains(text, "f2 to view")
		})
	}
	flush := func() apiReply {
		return owner.api("digest.checklist.flush", map[string]any{"identityId": member}, "")
	}
	for _, held := range []struct{ name, input string }{
		{"a draft", "› half a thought"},
		{"a trust question", "Do you trust the contents of this directory?\r\n› 1. Yes, continue"},
		{"another dialog", "Choose a model\r\n› 1. The first one"},
		{"a running turn", "• Working (2s • esc to interrupt) · Running hook\r\n› Ask Codex to do anything"},
	} {
		draw(held.input)
		if result := flush(); result.status != 0 || result.body["state"] != "not_idle" {
			t.Fatalf("flush with %s = %d %v", held.name, result.status, result.body)
		}
		if claimed := w.rows("SELECT id FROM focus_checklists"); len(claimed) != 0 || strings.Contains(screen(), "TMT") {
			t.Fatalf("%s: claimed %v, screen:\n%s", held.name, claimed, screen())
		}
	}

	draw("› Ask Codex to do anything")
	if result := flush(); result.status != 0 || result.body["state"] != "delivered" {
		t.Fatalf("flush with an empty input line = %d %v; screen:\n%s", result.status, result.body, screen())
	}
	wait("the notice", func() bool { return strings.Contains(screen(), "TMT") })
	item := w.rows("SELECT c.state FROM focus_items i JOIN focus_checklists c ON c.id=i.checklist_id WHERE i.request_id=" + sqlText(request))
	if len(item) != 1 || item[0]["state"] != "delivered" {
		t.Fatalf("delivered checklist = %v", item)
	}
	if again := flush(); again.status != 0 || again.body["state"] != "nothing_due" {
		t.Fatalf("second flush = %d %v", again.status, again.body)
	}
}
