//go:build darwin || linux

package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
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

func TestMessageWaitsWhileMemberHasAnOpenQuestion(t *testing.T) {
	if flavor.Trial {
		t.Skip("managed launches unavailable in trial")
	}
	claudeCase(t, func(c *claudeWorld) {
		t := c.t
		const name, sender = "TurnMember", "TurnSender"
		s := c.turn(name, false, true, true)
		defer c.clean()
		defer s.quit()
		c.jsonCommand("identity", "create", sender)
		s.hook(map[string]any{"session_id": s.session, "hook_event_name": "Notification", "notification_type": "permission_prompt", "transcript_path": s.transcript})
		refused := c.run("talk", name, "sender text", "--passthrough", "--identity", sender, "--json")
		if refused.ExitCode != 1 || field(jsonObject(t, string(refused.Stdout)), "error.code") != "PASSTHROUGH_NOT_ALLOWED" {
			t.Fatal(string(refused.Stdout))
		}
		var first string
		messages := [][]string{{"normal item", "--detach"}, {"urgent item", "--urgent", "--detach"}, {"waiting item", "--timeout", "2"}, {"plain item", "--no-reply"}, {"brief item", "--kind", "fyi"}}
		for _, args := range messages {
			sent := c.jsonCommand(append([]string{"talk", name, "--identity", sender}, args...)...)
			requireSubset(t, sent, map[string]any{"status": "queued", "notification": "held", "waitingFor": "member_question"})
			if first == "" {
				first = sent["requestId"].(string)
			}
		}
		now := c.run("send-now", first, "--identity", sender, "--json")
		if now.ExitCode != 1 || field(jsonObject(t, string(now.Stdout)), "error.code") != "DELIVERY_AWAITING_APPROVAL" {
			t.Fatal(string(now.Stdout))
		}
		c.jsonCommand("check", name)
		s.none("paste")
		s.emit("PostToolUse", "")
		s.stop()
		c.jsonCommand("check", name)
		var lines []string
		waitWithin(t, 5*time.Second, "one wake", func() bool {
			lines = s.texts("paste", "line")
			return len(lines) >= 2 && lines[len(lines)-1] == ""
		})
		if len(lines) != 2 {
			t.Fatal(lines)
		}
		context := field(jsonObject(t, s.emit("UserPromptSubmit", lines[0])), "hookSpecificOutput.additionalContext").(string)
		for _, args := range messages {
			if strings.Count(context, args[0]) != 1 {
				t.Fatal(context)
			}
		}
		c.jsonCommand("check", name)
		if got := s.texts("paste", "line"); len(got) != 2 {
			t.Fatal(got)
		}
	})
}

func TestPersonCanAnswerAMemberQuestion(t *testing.T) {
	if flavor.Trial {
		t.Skip("managed launches unavailable in trial")
	}
	claudeCase(t, func(c *claudeWorld) {
		const name = "AnswerMember"
		s := c.turn(name, false, true, true)
		defer c.clean()
		defer s.quit()
		c.jsonCommand("identity", "create", "Person")
		// RecordUser creates the private world's config from scratch.
		if err := os.Rename(c.config, c.config+".before"); err != nil {
			c.t.Fatal(err)
		}
		storagetest.RecordUser(c.t, c.root, "Person")
		s.hook(map[string]any{"session_id": s.session, "hook_event_name": "Notification", "notification_type": "permission_prompt", "transcript_path": s.transcript})
		args := []string{"talk", name, "my answer", "--passthrough", "--identity", "Person", "--json"}
		denied := c.run(args...)
		if denied.ExitCode != 1 || field(jsonObject(c.t, string(denied.Stdout)), "error.code") != "PASSTHROUGH_NOT_ALLOWED" {
			c.t.Fatal(string(denied.Stdout))
		}
		s.none("paste")
		delete(c.env, "TMT_AGENT")
		code, got, stderr := c.realCLIPane(c.cliProcessWorld, c.server, "t", nil, args...).run()
		if code != 0 {
			c.t.Fatal(got, stderr)
		}
		requireSubset(c.t, got, map[string]any{"mode": "passthrough", "status": "sent"})
		waitWithin(c.t, 5*time.Second, "the person's own words", func() bool { return len(s.texts("paste", "line")) >= 2 })
		if lines := s.texts("paste", "line"); len(lines) != 2 || lines[0] != "my answer" || lines[1] != "" {
			c.t.Fatal(lines)
		}
	})
}

func TestARefusedQuestionEndsTheWait(t *testing.T) {
	if flavor.Trial {
		t.Skip("managed launches unavailable in trial")
	}
	claudeCase(t, func(c *claudeWorld) {
		t := c.t
		const name = "AnswerMember"
		s := c.turn(name, false, true, true)
		defer c.clean()
		defer s.quit()
		show := s.showInputScreen
		notify := func(kind string) {
			s.hook(map[string]any{"session_id": s.session, "hook_event_name": "Notification", "notification_type": kind, "transcript_path": s.transcript})
		}
		show("❯")
		notify("idle_prompt")
		show("Do you want to proceed?\n❯ 1. Yes")
		notify("permission_prompt")
		notify("idle_prompt")
		for _, args := range [][]string{{"first item", "--detach"}, {"second item", "--urgent", "--detach"}} {
			got := c.jsonCommand(append([]string{"talk", name}, args...)...)
			requireSubset(t, got, map[string]any{"status": "queued", "waitingFor": "member_question"})
		}
		c.jsonCommand("check", name)
		s.none("paste")
		show("❯ draft")
		notify("idle_prompt")
		c.jsonCommand("check", name)
		s.none("paste")
		show("❯")
		notify("idle_prompt")
		c.jsonCommand("check", name)
		var lines []string
		waitWithin(t, 5*time.Second, "one wake", func() bool { lines = s.texts("paste", "line"); return len(lines) >= 2 })
		if len(lines) != 2 || lines[1] != "" {
			t.Fatal(lines)
		}
		context := field(jsonObject(t, s.emit("UserPromptSubmit", lines[0])), "hookSpecificOutput.additionalContext").(string)
		for _, word := range []string{"first item", "second item"} {
			if strings.Count(context, word) != 1 {
				t.Fatal(context)
			}
		}
		c.jsonCommand("check", name)
		if got := s.texts("paste", "line"); len(got) != 2 {
			t.Fatal(got)
		}
	})
}

func (s *claudeSeat) showInputScreen(screen string) {
	t := s.t
	t.Helper()
	writeFixture(t, s.log+".tmp", screen)
	if err := os.Rename(s.log+".tmp", s.log+".screen"); err != nil {
		t.Fatal(err)
	}
	waitWithin(t, 5*time.Second, "current screen", func() bool { return strings.TrimSpace(s.server.Run("capture-pane", "-p", "-t", s.pane)) == screen })
}

func TestMessageToAMemberStartedByHand(t *testing.T) {
	if flavor.Trial {
		t.Skip("managed launches unavailable in trial")
	}
	claudeCase(t, func(c *claudeWorld) {
		t := c.t
		const name = "NamedMember"
		s := c.nativeSeat()
		if code := s.loop.start("name", "--save", name).wait(); code != "0" {
			t.Fatalf("name: %s: %s", code, s.capture())
		}
		s.loop.executable = filepath.Join(c.root, "native", "claude")
		s.nativeLaunch(map[string]string{"TMT_TEST_CLAUDE_NO_REPLY": "1"})
		defer c.clean()
		defer s.quit()
		s.showInputScreen("Working (esc to interrupt)")
		got := c.jsonCommand("talk", name, "first note", "--detach")
		requireSubset(t, got, map[string]any{"status": "sent"})
		waitWithin(t, 5*time.Second, "message", func() bool { return len(s.texts("paste", "line")) >= 2 })
		before := s.texts("paste", "line")
		if strings.Count(strings.Join(before, " "), "first note") != 1 || before[len(before)-1] != "" {
			t.Fatal(before)
		}
		s.showInputScreen("Do you want to proceed?\n❯ 1. Yes")
		got = c.jsonCommand("talk", name, "second note", "--detach")
		requireSubset(t, got, map[string]any{"status": "queued", "waitingFor": "member_question"})
		buildPrivateFixture(t, c.ctx, filepath.Join(filepath.Dir(c.executable), "tmt-digest"), "../../cmd/tmt-digest")
		clock := exec.CommandContext(c.ctx, c.executable, "tick", "run")
		clock.Dir = c.sandbox
		for key, value := range c.env {
			clock.Env = append(clock.Env, key+"="+value)
		}
		clock.Cancel = func() error { return clock.Process.Signal(os.Interrupt) }
		clock.WaitDelay = 5 * time.Second
		if err := clitest.Start(clock); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := clock.Cancel(); err != nil {
				t.Error(err)
			}
			if err := clock.Wait(); err != nil {
				t.Error(err)
			}
		}()
		waitWithin(t, 12*time.Second, "clock waits for the answer", func() bool {
			return len(c.rows("SELECT id FROM focus_checklists WHERE state='definitely_unsent'")) > 0
		})
		if after := s.texts("paste", "line"); len(after) != len(before) {
			t.Fatal(after)
		}
		s.showInputScreen("Trust this folder?" + strings.Repeat("\n  /example", 10) + "\n❯ Yes, I trust this folder\n  No, exit")
		got = c.jsonCommand("talk", name, "third note", "--detach", "--urgent")
		requireSubset(t, got, map[string]any{"status": "queued", "waitingFor": "member_question"})
		s.showInputScreen("Trust this folder?\n─────\n❯\n─────\n  ? for shortcuts")
		waitWithin(t, 23*time.Second, "both notes", func() bool {
			text := strings.Join(s.texts("paste", "line"), " ")
			return strings.Contains(text, "second note") && strings.Contains(text, "third note") &&
				len(c.rows("SELECT id FROM focus_checklists WHERE state='delivered'")) == 1
		})
		c.jsonCommand("check", name)
		lines := strings.Join(s.texts("paste", "line"), " ")
		if strings.Count(lines, "second note") != 1 || strings.Count(lines, "third note") != 1 {
			t.Fatal(lines)
		}
	})
}
