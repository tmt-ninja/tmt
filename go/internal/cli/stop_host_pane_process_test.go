//go:build darwin || linux

package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// hostPaneWorld is a member in a pane that TMT opened, on a fixture host whose
// driver can close it. The pane is an interactive shell on a private tmux server;
// the fixture only records the close.
type hostPaneWorld struct {
	*testing.T
	dir, pane string
	root      home.Root
	server    *tmuxtest.Server
	store     *storage.Storage
}

func openHostPaneWorld(t *testing.T) *hostPaneWorld {
	t.Helper()
	dir, err := os.MkdirTemp("", "tmt-hp-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	launcher := filepath.Join(dir, "bin", flavor.Binary)
	if err := os.Mkdir(filepath.Dir(launcher), 0o700); err != nil {
		t.Fatal(err)
	}
	buildPrivateFixture(t, t.Context(), launcher, "../../cmd/tmt")
	root, err := home.Resolve(func(key string) (string, bool) {
		return filepath.Join(dir, "state"), key == flavor.EnvHome
	}, filepath.Join(dir, "home"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	w := &hostPaneWorld{T: t, dir: dir, root: root}
	// The approval of the driver lies there; this process reads it too.
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "user-state"))
	private := []string{"HOME=" + filepath.Join(dir, "home"), "XDG_CONFIG_HOME=" + filepath.Join(dir, "config"),
		"XDG_STATE_HOME=" + filepath.Join(dir, "user-state"), flavor.EnvHome + "=" + root.Dir,
		"PATH=" + clitest.ToolPath, "TMT_EXECUTABLE=" + launcher}
	w.write("capabilities", `{"ok":{"protocols":[1],"kind":"host","name":"herdr","version":"0.0.0-test","ops":["caller","server","snapshot","publish","clear","close"],"paneId":{"prefix":"herdr-"},"target":"h{n}","callerEnv":["FIXTURE_HERDR_PANE"],"conditionalPublish":true}}`)
	w.write("marker", "null")
	w.write("close", `{"ok":{}}`)
	driver := filepath.Join(dir, "tmt-driver-herdr")
	if err := os.WriteFile(driver, []byte(herdrFixtureDriver), 0o700); err != nil {
		t.Fatal(err)
	}
	env := clitest.RequireEnvironment(t, invoke.OverlayEnv(tmuxtest.GuardEnv(), append(slices.Clone(private),
		"TMT_PTY_PANE=", "TMT_PTY_SOCKET=", "HERDR_PANE_ID=", "HERDR_SOCKET_PATH=", "HERDR_ENV=")))
	installed, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{Path: launcher, Args: []string{"driver", "install", driver, "--yes"},
		Env: env, Dir: dir, Timeout: 10 * time.Second, MaxOut: 4096})
	if err != nil || installed.ExitCode != 0 {
		t.Fatalf("install the fixture driver: %+v, %v", installed, err)
	}
	w.server = tmuxtest.Start(t)
	args := append([]string{"new-window", "-d", "-t", "=t:", "-c", dir, "-P", "-F", "#{pane_id}", "env", "-i"}, private...)
	w.pane = strings.TrimSpace(w.server.Run(append(args, "PS1=$ ", "TERM=xterm", "/bin/sh", "-i")...))
	var shell int
	if _, err := fmt.Sscan(w.server.Run("display-message", "-p", "-t", w.pane, "#{pane_pid}"), &shell); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "herdr.sock")
	w.write("caller", fmt.Sprintf(`{"ok":{"pane":{"id":"herdr-1","socket":%q,"shellPid":%d}}}`, socket, shell))
	w.write("server", fmt.Sprintf(`{"ok":{"server":{"socket":%q,"pid":%d,"startTime":"opaque"}}}`, socket, os.Getpid()))
	w.write("snapshot", fmt.Sprintf(`{"ok":{"panes":[{"id":"herdr-1","panePid":%d,"command":"sh","target":"h1","cwd":null,"agentName":null,"suggestedName":null,"openedByTmt":true,"marker":__MARKER__}]}}`, shell))
	if w.store, err = storage.Open(t.Context(), root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.store.Close() })
	return w
}

func (w *hostPaneWorld) write(name, body string) {
	w.Helper()
	if err := os.WriteFile(filepath.Join(w.dir, name), []byte(body+"\n"), 0o600); err != nil {
		w.Fatal(err)
	}
}

func (w *hostPaneWorld) typed(line string) {
	w.server.Run("send-keys", "-t", w.pane, "-l", line)
	w.server.Run("send-keys", "-t", w.pane, "Enter")
}

func (w *hostPaneWorld) wait(what string, ready func() bool) {
	w.Helper()
	for end := time.Now().Add(20 * time.Second); !ready(); time.Sleep(25 * time.Millisecond) {
		if time.Now().After(end) {
			w.Fatalf("%s never happened:\n%s", what, w.server.Run("capture-pane", "-p", "-J", "-t", w.pane, "-S", "-60"))
		}
	}
}

// member starts Member, which reads one line and ends.
func (w *hostPaneWorld) member() {
	w.typed(`env -u TMUX -u TMUX_PANE FIXTURE_HERDR_PANE=herdr-1 "$TMT_EXECUTABLE" run --host herdr --save -- Member sh -c 'read line'`)
	w.wait("the member's start", func() bool { return w.state() == "herdr/herdr-1/Member/running" })
}

func (w *hostPaneWorld) state() string { return herdrBindingRow(w.T, w.Context(), w.root) }

// front waits until this program, or any "shell", is in the pane's foreground.
func (w *hostPaneWorld) front(program string) {
	w.wait(program+" in front", func() bool {
		front := strings.TrimSpace(w.server.Run("display-message", "-p", "-t", w.pane, "#{pane_current_command}"))
		return front == program || program == "shell" && core.ShellCommand(front)
	})
}

func (w *hostPaneWorld) closes() (count int) {
	calls, _ := os.ReadFile(filepath.Join(w.dir, "calls"))
	for call := range strings.Lines(string(calls)) {
		if call == "close\n" {
			count++
		}
	}
	return count
}

// stop is the stop with a close behind tmt stop --close and the board's delete.
func (w *hostPaneWorld) stop(choice stopChoice, change func(*core.Binding)) (output.Report, *stopAPIFence) {
	w.Helper()
	var identity *core.Identity
	var binding *core.Binding
	var resume *core.ResumeSnapshot
	if err := w.store.Read(w.Context(), func(tx ports.StoreTx) (err error) {
		if identity, err = core.ResolveIdentity(tx.Identities(), "Member"); err != nil {
			return err
		}
		if binding, err = tx.Bindings().FindByIdentity(identity.ID); err != nil {
			return err
		}
		resume, err = tx.Bindings().ReadResume(identity.ID)
		return err
	}); err != nil {
		w.Fatal(err)
	}
	if change != nil {
		change(binding)
	}
	binder := newBindingCLI(w.store, nil)
	binder.root = w.root
	return application{store: w.store}.verifiedStop(w.Context(), w.root, binder, true, *identity, binding, resume, nil, nil, choice)
}

// asks wants a refusal that names the program and closes nothing; it returns
// what a yes covers.
func (w *hostPaneWorld) asks(choice stopChoice, program string) []string {
	w.Helper()
	before := w.closes()
	report, fence := w.stop(choice, nil)
	failure, ok := report.(*output.Failure)
	if !ok || fence == nil || !slices.Equal(fence.programs, []string{program}) || len(fence.seen) == 0 ||
		failure.Code != "RUNTIME_CONFLICT" || !strings.Contains(failure.Message, program+" runs in Member's shell") {
		w.Fatalf("a close over %s = %+v", program, report)
	}
	if w.closes() != before {
		w.Fatalf("the pane closed over %s", program)
	}
	return fence.seen
}

func (w *hostPaneWorld) closed(choice stopChoice, outcome string) {
	w.Helper()
	before := w.closes()
	report, _ := w.stop(choice, nil)
	if stopped, ok := report.(stopReport); !ok || stopped.Outcome != outcome || stopped.Pane != "closed" || w.closes() != before+1 {
		w.Fatalf("the close = %+v after %d closes", report, w.closes()-before)
	}
}

func TestStopAsksBeforeItClosesAHostPaneOverAProgram(t *testing.T) {
	t.Run("after the agent ended", func(t *testing.T) {
		w := openHostPaneWorld(t)
		w.member()
		w.typed("")
		w.wait("the member's end", func() bool { return w.state() == "herdr/herdr-1/Member/ended" })
		w.front("shell")
		w.typed("sleep 300")
		w.front("sleep")
		first := w.asks(stopChoice{}, "sleep")
		// A yes is only for the program that was named.
		w.server.Run("send-keys", "-t", w.pane, "C-c")
		w.front("shell")
		w.typed("sleep 301")
		w.front("sleep")
		yes := stopChoice{seen: w.asks(stopChoice{seen: first}, "sleep")}
		// The pane went away before the yes: that is said, and no other is closed.
		pane, err := os.ReadFile(filepath.Join(w.dir, "snapshot"))
		if err != nil {
			t.Fatal(err)
		}
		w.write("snapshot", `{"ok":{"panes":[]}}`)
		before := w.closes()
		var said strings.Builder
		if report, _ := w.stop(yes, nil); report.Human(&said) != nil || !strings.Contains(said.String(), "its pane is gone") || w.closes() != before {
			t.Fatalf("a yes about a pane that is gone = %+v, %q", report, &said)
		}
		w.write("snapshot", strings.TrimSpace(string(pane)))
		w.closed(yes, "already_ended")

		// Without a program nobody is asked. What cannot be told apart stays open.
		w.server.Run("send-keys", "-t", w.pane, "C-c")
		w.front("shell")
		report, _ := w.stop(stopChoice{}, func(binding *core.Binding) { binding.PaneIncarnation = nil })
		if kept, ok := report.(stopReport); !ok || kept.Pane != "kept" || !strings.Contains(kept.PaneReason, "Member's pane was left open: "+flavor.Binary+" cannot tell what runs in it") {
			t.Fatalf("a pane whose programs cannot be read = %+v", report)
		}
		w.closed(stopChoice{}, "already_ended")

		// The command itself, typed in that pane, is no program to ask about.
		before = w.closes()
		w.typed(`env -u TMUX -u TMUX_PANE "$TMT_EXECUTABLE" stop --close Member`)
		w.wait("the close from inside", func() bool { return w.closes() == before+1 })
		w.front("shell")

		// The shell itself became a program.
		w.typed("exec sleep 302")
		w.front("sleep")
		w.asks(stopChoice{}, "sleep")
	})
	t.Run("while the agent runs", func(t *testing.T) {
		w := openHostPaneWorld(t)
		w.typed("sleep 303 &")
		w.member()
		seen := w.asks(stopChoice{}, "sleep")
		if state := w.state(); state != "herdr/herdr-1/Member/running" {
			t.Fatalf("the question already stopped the agent: %s", state)
		}
		w.closed(stopChoice{seen: seen}, "stopped")
	})
}
