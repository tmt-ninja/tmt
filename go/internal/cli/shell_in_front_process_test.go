//go:build darwin || linux

package cli

import (
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// shellPane opens a window with one interactive shell that reads no start files
// of the person who runs the test.
func (w *cliProcessWorld) shellPane(server *tmuxtest.Server, argv ...string) string {
	w.t.Helper()
	home := w.t.TempDir()
	args := []string{"new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:", "-e", "HOME=" + home, "-e", "ZDOTDIR=" + home, "-e", "XDG_CONFIG_HOME=" + home, "-e", "HISTFILE=/dev/null"}
	pane := strings.TrimSpace(server.Run(append(args, argv...)...))
	w.typeAtPrompt(server, pane, "echo shell-$((40+2))", "shell-42")
	return pane
}

// typeAtPrompt types as a person and waits for what the shell then shows.
func (w *cliProcessWorld) typeAtPrompt(server *tmuxtest.Server, pane, command, shown string) {
	w.t.Helper()
	server.Run("send-keys", "-t", pane, "-l", "--", command)
	server.Run("send-keys", "-t", pane, "Enter")
	waitPaneText(w.t, server, pane, shown)
}

func paneFront(server *tmuxtest.Server, pane string) string {
	return strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{pane_current_command}"))
}

// A shell would run a message as commands, so nothing is typed there: neither
// before an agent ran nor after it ended or was suspended (#9248).
func TestNoMessageIsTypedIntoAShell(t *testing.T) {
	for _, shell := range []struct {
		name, program string
		argv          []string
	}{
		{"sh", "sh", []string{"/bin/sh", "-i"}},
		{"bash", "bash", []string{"bash", "--norc", "--noprofile"}},
		{"zsh", "zsh", []string{"zsh", "-f"}},
		{"fish", "fish", []string{"fish", "--no-config"}},
		{"login zsh", "zsh", []string{"bash", "-c", "exec -a -zsh zsh -f"}},
	} {
		t.Run(shell.name, func(t *testing.T) {
			t.Parallel()
			if _, err := exec.LookPath(shell.program); err != nil {
				t.Skip(shell.name + " is not installed")
			}
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				caller, server := w.catCaller()
				pane := w.shellPane(server, shell.argv...)
				if bound := string(caller.run("add", pane, "Hand").Stdout); !strings.Contains(bound, "Only a shell runs there.") {
					t.Fatalf("add does not say what a shell means: %s", bound)
				}
				caller.jsonCommand("identity", "create", "Sender")
				caller.jsonCommand("identity", "create", "Person")
				// Only a person can set this mark, in a terminal; the private store gets it directly.
				db, err := sql.Open("sqlite", w.database)
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				if _, err := db.ExecContext(w.ctx, `INSERT INTO identity_metadata(identity_id, key, value)
					SELECT id, 'user', 'true' FROM identities WHERE name = 'Person'`); err != nil {
					t.Fatal(err)
				}
				refused := func(when, code string) {
					t.Helper()
					for _, extra := range [][]string{nil, {"--urgent"}, {"--no-reply"}, {"--passthrough"}} {
						sender := "Sender"
						if slices.Contains(extra, "--passthrough") {
							sender = "Person"
						}
						args := append([]string{"talk", "Hand", "echo typed-$((40+3))", "--detach", "--identity", sender, "--json"}, extra...)
						var status int
						var stdout string
						if sender == "Person" {
							person := caller.withPane(caller.env["TMUX_PANE"])
							delete(person.env, "TMT_AGENT")
							status, stdout, _ = w.realCLIPane(person, server, "t", nil, args...).runText()
						} else {
							got := caller.run(args...)
							status, stdout = got.ExitCode, string(got.Stdout)
						}
						body := jsonObject(t, stdout)
						if status != 1 || field(body, "error.code") != code {
							t.Fatalf("%s: exit %d %s", when, status, stdout)
						}
						id, _ := field(body, "requestId").(string)
						if id == "" {
							t.Fatalf("%s: no request is named: %s", when, stdout)
						}
						if sender == "Person" {
							continue // It never goes to the inbox.
						}
						if inbox := string(caller.run("inbox", "--identity", "Hand", "--json").Stdout); !strings.Contains(inbox, id) {
							t.Fatalf("%s: the message is not in the inbox: %s", when, inbox)
						}
					}
					caller.run("check", "Hand")
					if screen := server.Run("capture-pane", "-p", "-S", "-", "-t", pane); strings.Contains(screen, "typed-") || strings.Contains(screen, "tmt-reply") {
						t.Fatalf("%s: the shell got the message:\n%s", when, screen)
					}
				}
				refused("before an agent", "RECIPIENT_NOT_AGENT")

				// A program that is no shell gets the message, also from a subshell.
				for _, start := range []string{"cat", "(cd /; cat; true)"} {
					if shell.name == "fish" && start != "cat" {
						continue
					}
					server.Run("send-keys", "-t", pane, "-l", "--", start)
					server.Run("send-keys", "-t", pane, "Enter")
					waitWithin(t, 5*time.Second, "cat runs", func() bool {
						return strings.Contains(server.Run("display-message", "-p", "-t", pane, "#{pane_tty}")+w.onTerminal(server, pane), "cat")
					})
					sent := caller.jsonCommand("talk", "Hand", "for the program", "--detach")
					requireSubset(t, sent, map[string]any{"status": "sent"})
					waitPaneText(t, server, pane, "for the program")
					server.Run("send-keys", "-t", pane, "C-z")
					waitWithin(t, 5*time.Second, "the shell is back", func() bool { return paneFront(server, pane) != "cat" })
					w.typeAtPrompt(server, pane, "clear; kill -9 %1; echo gone-$((40+4))", "gone-44")
					server.Run("clear-history", "-t", pane)
					refused("after the program", "RECIPIENT_NOT_AGENT")
				}
			})
		})
	}
}

func (w *cliProcessWorld) onTerminal(server *tmuxtest.Server, pane string) string {
	tty := strings.TrimPrefix(strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{pane_tty}")), "/dev/")
	return string(w.tool("/bin/ps", "-t", tty, "-o", "comm=").Stdout)
}

// The notice that an answer came passes the same check as a message.
func TestNoNoticeIsTypedIntoAShell(t *testing.T) {
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		caller, server := w.catCaller()
		pane := w.shellPane(server, "/bin/sh", "-i")
		caller.run("add", pane, "Asker")
		caller.jsonCommand("identity", "create", "Helper")
		// answered asks and answers, and returns the state that the notice ended in.
		answered := func(answer string) (state string) {
			t.Helper()
			id := caller.jsonCommand("talk", "Helper", "question", "--detach", "--identity", "Asker")["requestId"].(string)
			receipt := field(caller.jsonCommand("x", "show", id, "--incoming", "--identity", "Helper"), "exchange.reply.receipt").(string)
			caller.jsonCommand("reply", id, "--receipt", receipt, "--message", answer)
			waitWithin(t, 15*time.Second, "the notice to end", func() bool {
				rows := w.rows("SELECT reply_state FROM request_notifications WHERE request_id=" + sqlText(id))
				state, _ = rows[0]["reply_state"].(string)
				return state == "sent" || state == "unavailable"
			})
			return state
		}
		if state := answered("answer-for-a-shell"); state != "unavailable" {
			t.Fatalf("the notice for a shell ended as %q", state)
		}
		w.typeAtPrompt(server, pane, "echo after-$((40+2))", "after-42")
		if screen := server.Run("capture-pane", "-p", "-S", "-", "-t", pane); strings.Contains(screen, "answer-for-a-shell") || strings.Contains(screen, "TMT") {
			t.Fatalf("the shell got the notice:\n%s", screen)
		}
		server.Run("send-keys", "-t", pane, "exec cat", "Enter")
		waitWithin(t, 5*time.Second, "cat runs", func() bool { return paneFront(server, pane) == "cat" })
		if state := answered("answer-for-a-program"); state != "sent" {
			t.Fatalf("the notice for a program ended as %q", state)
		}
		waitPaneText(t, server, pane, "answer-for-a-program")
	})
}

// A Claude member that TMT started, suspended with Ctrl-Z: its shell has the
// keyboard. Its message waits, and arrives after the agent is back.
func TestNoMessageIsTypedBehindASuspendedAgent(t *testing.T) {
	if flavor.Trial {
		t.Skip("managed launches unavailable in trial")
	}
	claudeCase(t, func(c *claudeWorld) {
		t := c.t
		const name, member = "SuspendedClaude", "ShellSender"
		s := c.nativeSeat()
		s.pane = c.shellPane(c.server, "bash", "--norc", "--noprofile")
		dir := t.TempDir()
		if err := os.Link(filepath.Join(s.loop.dir, "run-cli"), filepath.Join(dir, "run-cli")); err != nil {
			t.Fatal(err)
		}
		s.loop = &runLoop{t: t, dir: dir, executable: c.executable}
		start := filepath.Join(dir, "start")
		writeFixture(t, start, `set --
while [ ! -e go.1 ]; do /bin/sleep 0.01; done
while IFS= read -r arg; do set -- "$@" "$arg"; done < go.1
`)
		c.server.Run("send-keys", "-t", s.pane, "-l", "--", "cd "+shellWord(dir)+`; . ./start; ./run-cli "$@"`)
		c.server.Run("send-keys", "-t", s.pane, "Enter")
		agent := c.turnIn(s, name, false, true, true)
		defer c.clean()
		c.jsonCommand("identity", "create", member)
		agent.emit("Stop", "")

		group := strings.TrimSpace(string(c.tool("/bin/ps", "-o", "pgid=", "-p", strconv.Itoa(int(s.events("started")[0]["parent"].(float64)))).Stdout))
		signal := func(name string) { c.tool("/bin/kill", "-"+name, "--", "-"+group) }
		signal("STOP")
		waitPaneText(t, c.server, s.pane, "Stopped")
		got := c.run("talk", name, "echo typed", "--detach", "--identity", member, "--json")
		if got.ExitCode != 1 {
			t.Fatalf("talk: exit %d %s", got.ExitCode, got.Stdout)
		}
		c.jsonCommand("check", name)
		if screen := c.server.Run("capture-pane", "-p", "-S", "-", "-t", s.pane); strings.Contains(screen, "echo typed") || strings.Contains(screen, "TMT ·") {
			t.Fatalf("the shell got the message:\n%s", screen)
		}

		c.typeAtPrompt(c.server, s.pane, "fg", "run-cli")
		c.jsonCommand("talk", name, "after it came back", "--detach", "--identity", member)
		waitWithin(t, 5*time.Second, "the agent gets the next message", func() bool { return len(s.events("paste")) != 0 })
		writeFixture(t, s.log+".quit", "")
		waitWithin(t, 10*time.Second, "the agent ended", func() bool { return paneFront(c.server, s.pane) == "bash" })
	})
}
