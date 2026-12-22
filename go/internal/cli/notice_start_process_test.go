//go:build darwin || linux

package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// noticeCLIEnv makes this test binary run as tmt and names its gate folder.
// A notice worker it starts records itself there and does nothing until the
// folder holds "release", so a test decides how late a real worker starts.
const noticeCLIEnv = "TMT_GO_TEST_NOTICE_CLI"

// noticeChildPrepare lets a row change the child's worker before it runs.
var noticeChildPrepare = func(dir string) {}

func runNoticeCLIChild(dir string) int {
	args := os.Args[1:]
	if len(args) > 0 && (args[0] == "__reply-notice-worker" || args[0] == "__request-observer") {
		if err := os.WriteFile(filepath.Join(dir, "worker-"+strconv.Itoa(os.Getpid())), nil, 0o600); err != nil {
			return 70
		}
		noticeChildPrepare(dir)
		if _, err := os.Stat(filepath.Join(dir, "break")); err == nil {
			return 70
		}
		// Bounded, so an abandoned gate cannot leave a process behind.
		expired := time.After(40 * time.Second)
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			if _, err := os.Stat(filepath.Join(dir, "release")); err == nil {
				break
			}
			if _, err := os.Stat(dir); err != nil {
				return 70 // The test is over and removed its gate.
			}
			select {
			case <-expired:
				return 70
			case <-ticker.C:
			}
		}
	}
	return ProcessMain(args, os.Stdout, os.Stderr)
}

type noticeGate struct {
	w   *cliProcessWorld
	dir string
	cli *cliProcessWorld // runs commands whose workers wait at the gate
}

func gateNoticeWorkers(t *testing.T, caller *cliProcessWorld) noticeGate {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	in := *caller
	in.executable, in.env = self, maps.Clone(caller.env)
	gate := noticeGate{w: caller, dir: t.TempDir(), cli: &in}
	in.env[noticeCLIEnv] = gate.dir
	t.Cleanup(func() {
		_ = os.WriteFile(filepath.Join(gate.dir, "release"), nil, 0o600)
	})
	return gate
}

func (g noticeGate) workers() []int {
	g.w.t.Helper()
	matches, err := filepath.Glob(filepath.Join(g.dir, "worker-*"))
	if err != nil {
		g.w.t.Fatal(err)
	}
	var pids []int
	for _, match := range matches {
		pid, err := strconv.Atoi(strings.TrimPrefix(filepath.Base(match), "worker-"))
		if err != nil {
			g.w.t.Fatal(err)
		}
		pids = append(pids, pid)
	}
	return pids
}

func (g noticeGate) release() {
	g.w.t.Helper()
	writeFixture(g.w.t, filepath.Join(g.dir, "release"), "")
}

// requireWaiting checks that the command left want workers running, each
// already outside the caller's process group.
func (g noticeGate) requireWaiting(want int) []int {
	g.w.t.Helper()
	pids := g.workers()
	if len(pids) != want {
		g.w.t.Fatalf("notice workers = %v, want %d", pids, want)
	}
	for _, pid := range pids {
		if !g.w.processAlive(int64(pid)) {
			g.w.t.Fatalf("slow notice worker %d was ended at the start deadline", pid)
		}
		group := strings.TrimSpace(string(g.w.tool("/bin/ps", "-p", strconv.Itoa(pid), "-o", "pgid=").Stdout))
		if group != strconv.Itoa(pid) {
			g.w.t.Fatalf("slow notice worker %d has group %q", pid, group)
		}
	}
	return pids
}

func (g noticeGate) requireGone(pids []int) {
	g.w.t.Helper()
	for _, pid := range pids {
		g.w.waitObserverGone(pid)
	}
}

// command runs one gated command and returns its document and diagnostics.
func (g noticeGate) command(args ...string) (map[string]any, string) {
	g.w.t.Helper()
	result := g.cli.run(append(args, "--json")...)
	var doc map[string]any
	if result.ExitCode != 0 || json.Unmarshal(result.Stdout, &doc) != nil {
		g.w.t.Fatalf("%q: exit %d stdout %q stderr %q", args, result.ExitCode, result.Stdout, result.Stderr)
	}
	return doc, string(result.Stderr)
}

func (g noticeGate) reply(item batchItem) string {
	g.w.t.Helper()
	doc, diagnostics := g.command("reply", item.id, "--receipt", item.receipt, "--message", "answer "+item.id)
	requireSubset(g.w.t, doc, map[string]any{"notification": "queued"})
	return diagnostics
}

// killAfterPaste ends the process that runs tmux right after its next paste,
// before it can submit or settle what it typed.
func killAfterPaste(t *testing.T, caller *cliProcessWorld) (*cliProcessWorld, string) {
	t.Helper()
	dir := t.TempDir()
	armed := filepath.Join(dir, "armed")
	writeFixture(t, armed, "")
	traced, _ := traceTmux(t, caller)
	real := filepath.Join(strings.SplitN(traced.env["PATH"], ":", 2)[0], "tmux")
	linkFixtureScript(t, filepath.Join(dir, "tmux"), "#!/bin/sh\n"+shellWord(real)+` "$@"
status=$?
case " $* " in
	*" paste-buffer "*) if /bin/rm `+shellWord(armed)+` 2>/dev/null; then kill -9 "$PPID"; fi ;;
esac
exit $status
`)
	in := *traced
	in.env = maps.Clone(traced.env)
	in.env["PATH"] = dir + ":" + traced.env["PATH"]
	return &in, armed
}

func (w *cliProcessWorld) waitFired(armed string) {
	w.t.Helper()
	waitWithin(w.t, 10*time.Second, "the worker to be ended after its paste", func() bool {
		_, err := os.Lstat(armed)
		return errors.Is(err, fs.ErrNotExist)
	})
}

// secondObserver runs another observer for id beside the scheduled one. It
// must not lead a process group, or it cannot start its own session.
func secondObserver(w *cliProcessWorld, id string) error {
	cmd := exec.CommandContext(w.ctx, w.executable, "__request-observer", id)
	cmd.Dir = w.sandbox
	for key, value := range w.env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	out, err := clitest.CombinedOutput(cmd)
	if err != nil {
		return fmt.Errorf("second observer: %w: %q", err, out)
	}
	return nil
}

// A worker that is only slow to start keeps its work (#8679).
func TestSlowReplyNoticeWorker(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		replies int
	}{
		{"one reply", 1},
		// Each queued reply starts a worker while no worker has claimed.
		{"two workers for one batch", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				settingsFile(t, w, 300, 0)
				b := w.newBatchWorld()
				items := []batchItem{b.request("receiver")}
				if tc.replies == 2 {
					w.mockAgent(b.base, b.receiver.server, map[string]string{"MOCK_MODE": "silent"}).caller(b.base).jsonCommand("name", "second")
					items = append(items, b.request("second"))
				}
				gate := gateNoticeWorkers(t, b.traced)
				var diagnostics []string
				for _, item := range items {
					diagnostics = append(diagnostics, gate.reply(item))
				}
				pids := gate.requireWaiting(len(items))
				for _, got := range diagnostics {
					if !strings.Contains(got, "its worker is still starting") {
						t.Fatalf("diagnostics %q", got)
					}
				}
				if b.pastes() != 0 {
					t.Fatal("pasted while no worker was ready")
				}
				gate.release()
				waitWithin(t, 10*time.Second, "every reply sent", b.allSent)
				gate.requireGone(pids)
				for _, item := range items {
					waitInputContains(t, b.from, "answer "+item.id, 1)
				}
				if b.pastes() != 1 || len(b.batches()) != 0 {
					t.Fatalf("pastes %d batches %v", b.pastes(), b.batches())
				}
			})
		})
	}
}

func waitInputContains(t *testing.T, agent *mockAgent, text string, want int) {
	t.Helper()
	waitWithin(t, 10*time.Second, text+" on the pane", func() bool { return strings.Count(agent.file("input"), text) >= want })
	if got := strings.Count(agent.file("input"), text); got != want {
		t.Fatalf("%q typed %d times: %q", text, got, agent.file("input"))
	}
}

func TestSlowRequestObserver(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, timeout string }{
		{"ready before the deadline", "6"},
		// The command's own start wait outlasts this deadline.
		{"ready after the deadline", "1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			slowRequestObserver(t, tc.timeout)
		})
	}
}

func slowRequestObserver(t *testing.T, timeout string) {
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		writeFixture(t, w.config, `{"notifications":{"replyBatchWindowMs":0,"typingQuietMs":0}}`)
		caller, self, base := w.agentWorld(nil)
		caller.jsonCommand("name", "sender")
		w.bindOfflineRecipient(base, self.server)
		traced, trace := traceTmux(t, caller)
		gate := gateNoticeWorkers(t, traced)
		sent, diagnostics := gate.command("talk", "offline", "slow worker", "--timeout", timeout)
		id := sent["requestId"].(string)
		first := gate.requireWaiting(1)
		if !strings.Contains(diagnostics, "notice worker is still starting") {
			t.Fatalf("diagnostics %q", diagnostics)
		}
		deadline := w.routingRows()[0]["deadline_ms"].(int64)

		// A second observer for the same request exists at the same time.
		second := make(chan error, 1)
		go func() { second <- secondObserver(gate.cli, id) }()
		waitWithin(t, 10*time.Second, "the second observer", func() bool { return len(gate.workers()) == 2 })
		both := gate.workers()
		gate.release()
		w.waitRouting(id, func(row map[string]any) bool { return row["timeout_state"] == "sent" })
		if now := time.Now().UnixMilli(); now < deadline {
			t.Fatalf("timeout hint %d ms early", deadline-now)
		}
		if err := <-second; err != nil {
			t.Fatal(err)
		}
		gate.requireGone(append(first, both...))
		waitInputContains(t, self, "no reply yet", 1)
		if trace.count("paste-buffer") != 1 {
			t.Fatalf("pastes %d", trace.count("paste-buffer"))
		}
		requireMissing(t, w.observerLog(id))
	})
}

// What a worker typed before it died is never typed again.
func TestNoticeWorkerDiesAfterPaste(t *testing.T) {
	t.Parallel()
	t.Run("reply notice", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			settingsFile(t, w, 100, 0)
			b := w.newBatchWorld()
			w.mockAgent(b.base, b.receiver.server, map[string]string{"MOCK_MODE": "silent"}).caller(b.base).jsonCommand("name", "second")
			first, next := b.request("receiver"), b.request("second")
			dying, armed := killAfterPaste(t, b.caller)
			dying.jsonCommand("reply", first.id, "--receipt", first.receipt, "--message", "answer "+first.id)
			w.waitFired(armed)
			dead := int(b.batches()[0]["worker_pid"].(int64))
			w.waitObserverGone(dead)
			// The next reply proves the worker gone and takes over the binding.
			b.reply(next)
			waitWithin(t, 10*time.Second, "the untouched reply sent", func() bool { return len(b.batches()) == 0 })
			requireJSONEqual(t, "states", b.states(), []any{"uncertain", "sent"})
			waitInputContains(t, b.from, "answer "+next.id, 1)
			waitInputContains(t, b.from, "answer "+first.id, 1)
		})
	})
	t.Run("timeout hint", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			writeFixture(t, w.config, `{"notifications":{"replyBatchWindowMs":0,"typingQuietMs":0}}`)
			caller, self, base := w.agentWorld(nil)
			caller.jsonCommand("name", "sender")
			w.bindOfflineRecipient(base, self.server)
			dying, armed := killAfterPaste(t, caller)
			id := dying.jsonCommand("talk", "offline", "dies midway", "--timeout", "1")["requestId"].(string)
			pid := w.observerPID(id)
			w.waitFired(armed)
			w.waitObserverGone(pid)
			requireSubset(t, w.routingRows()[0], map[string]any{"timeout_state": "claimed"})
			// Another observer finds the hint already claimed and types nothing.
			traced, trace := traceTmux(t, caller)
			if err := secondObserver(traced, id); err != nil {
				t.Fatal(err)
			}
			if trace.count("paste-buffer") != 0 {
				t.Fatal("timeout hint typed twice")
			}
			waitInputContains(t, self, "no reply yet", 1)
		})
	})
}

// A worker that fails to start is ended and reported as before.
func TestBrokenNoticeWorkerIsReported(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		writeFixture(t, w.config, `{"notifications":{"replyBatchWindowMs":300,"typingQuietMs":0}}`)
		b := w.newBatchWorld()
		gate := gateNoticeWorkers(t, b.traced)
		writeFixture(t, filepath.Join(gate.dir, "break"), "")
		got := gate.reply(b.request("receiver"))
		if !strings.Contains(got, "Reply notice queued but worker unavailable: notice worker did not acknowledge startup: EOF") {
			t.Fatalf("diagnostics %q", got)
		}
		gate.requireGone(gate.workers())
	})
}
