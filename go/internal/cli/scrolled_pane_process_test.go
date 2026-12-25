//go:build darwin || linux

package cli

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// While somebody scrolls in a tmux pane, tmux takes Enter for itself. A message
// waits then, and arrives once and alone after they have left (#9115).
func TestMessageToAScrolledPaneWaits(t *testing.T) {
	if flavor.Trial {
		t.Skip("managed launches unavailable in trial")
	}
	claudeCase(t, func(c *claudeWorld) {
		t := c.t
		const name, member = "ScrolledClaude", "ScrollMember"
		s := c.turn(name, false, true, true)
		defer c.clean()
		defer s.quit()
		c.jsonCommand("identity", "create", member)
		s.stop()

		inMode := func() bool {
			return strings.TrimSpace(c.server.Run("display-message", "-p", "-t", s.pane, "#{pane_in_mode}")) == "1"
		}
		c.server.Run("copy-mode", "-t", s.pane)
		var first string
		for _, kind := range [][]string{{"a normal question"}, {"a urgent question", "--urgent"}, {"a plain note", "--no-reply"}} {
			sent := c.jsonCommand(append([]string{"talk", name, "--detach", "--identity", member}, kind...)...)
			requireSubset(t, sent, map[string]any{"status": "queued", "notification": "held", "waitingFor": "pane_in_mode"})
			if first == "" {
				first = sent["requestId"].(string)
			}
			delivery := field(c.jsonCommand("x", "show", sent["requestId"].(string), "--identity", member), "exchange.messageState.state")
			if delivery != "batched" {
				t.Fatalf("a message that waits reads %v", delivery)
			}
		}
		// Send now cannot send it either, and leaves it where it waits.
		now := c.run("send-now", first, "--identity", member, "--json")
		if code := field(jsonObject(t, string(now.Stdout)), "error.code"); now.ExitCode != 1 || code != "PANE_IN_MODE" {
			t.Fatalf("send now: exit %d %s", now.ExitCode, now.Stdout)
		}
		c.jsonCommand("check", name)
		if !inMode() {
			t.Fatal("TMT ended the person's copy mode")
		}
		s.none("paste")

		c.server.Run("send-keys", "-t", s.pane, "-X", "cancel")
		c.jsonCommand("check", name)
		var lines []string
		waitWithin(t, 5*time.Second, "one wake line", func() bool {
			lines = s.texts("paste", "line")
			return len(lines) >= 2 && lines[len(lines)-1] == ""
		})
		if len(lines) != 2 || !strings.HasPrefix(lines[0], "▚ TMT · 3 items waiting · ") {
			t.Fatal(lines)
		}
		context := field(jsonObject(t, s.emit("UserPromptSubmit", lines[0])), "hookSpecificOutput.additionalContext").(string)
		for _, want := range []string{"a normal question", "a urgent question", "a plain note"} {
			if strings.Count(context, want) != 1 {
				t.Fatalf("%q is not there once: %s", want, context)
			}
		}
	})
}

// An agent without hooks cannot hold a message: the sender reads why nothing
// was typed, and the request stays in the inbox.
func TestTalkToAScrolledPaneWithoutHooksIsRefused(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		caller, server := w.catCaller()
		agent := w.mockAgent(caller, server, nil)
		caller.jsonCommand("add", agent.pane, "Scrolled")
		server.Run("copy-mode", "-t", agent.pane)
		refused := caller.run("talk", "Scrolled", "while scrolled", "--detach", "--json")
		if code := field(jsonObject(t, string(refused.Stdout)), "error.code"); refused.ExitCode != 1 || code != "PANE_IN_MODE" {
			t.Fatalf("talk: exit %d %s", refused.ExitCode, refused.Stdout)
		}
		if mode := strings.TrimSpace(server.Run("display-message", "-p", "-t", agent.pane, "#{pane_in_mode}")); mode != "1" {
			t.Fatal("TMT ended the person's copy mode")
		}
		server.Run("send-keys", "-t", agent.pane, "-X", "cancel")
		caller.jsonCommand("talk", "Scrolled", "after scrolling", "--detach")
		agent.waitEvent("submitted", "")
		if n := agent.inputLines("while scrolled"); n != 0 {
			t.Fatalf("the refused message was typed %d times", n)
		}
	})
}

// Stop still ends a member while somebody scrolls in its pane.
func TestStopOfAMemberInAScrolledPane(t *testing.T) {
	if flavor.Trial {
		t.Skip("managed launches unavailable in trial")
	}
	for _, keys := range []string{"emacs", "vi"} { // Only with emacs keys does Escape end copy mode.
		t.Run(keys, func(t *testing.T) {
			claudeCase(t, func(c *claudeWorld) {
				const name = "ScrolledStop"
				s := c.turn(name, false, true, false)
				defer c.clean()
				c.server.Run("set-option", "-g", "mode-keys", keys)
				c.server.Run("copy-mode", "-t", s.pane)
				stopped := c.jsonCommand("stop", name)
				s.step.wait()
				requireSubset(c.t, stopped, map[string]any{"outcome": "stopped"})
				peer := fmt.Sprint(s.events("started")[0]["pid"])
				waitWithin(c.t, 5*time.Second, "the agent's child ended with it", func() bool {
					return c.tool("/bin/ps", "-p", peer).ExitCode == 1
				})
				if typed := len(s.events("paste")); (typed == 1) != (keys == "emacs") {
					c.t.Fatalf("%d lines typed: the agent gets its whole quit command or nothing", typed)
				}
			})
		})
	}
}
