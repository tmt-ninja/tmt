//go:build darwin || linux

package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

const (
	noticeWorkerGateEnv   = "TMT_TEST_NOTICE_WORKER_GATE"
	noticeWorkerBrokenEnv = "TMT_TEST_NOTICE_WORKER_BROKEN"
)

// runGatedNoticeCLI makes this test binary the CLI. Only its notice workers
// differ: each records its pid in the gate directory and starts when the test
// releases it, so its slow start is certain. The wait is bounded and ends with
// the directory. A broken worker exits, or answers wrongly and stays.
func runGatedNoticeCLI(gate string, args []string) int {
	if len(args) > 0 && (args[0] == "__reply-notice-worker" || args[0] == "__request-observer") {
		pid := strconv.Itoa(os.Getpid())
		if err := os.WriteFile(filepath.Join(gate, "started-"+pid), nil, 0600); err != nil {
			return 1
		}
		switch os.Getenv(noticeWorkerBrokenEnv) {
		case "exit":
			return 1
		case "answer":
			_, _ = os.Stdout.WriteString("X")
		}
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(5 * time.Millisecond) {
			if _, err := os.Stat(filepath.Join(gate, "release-"+pid)); err == nil {
				break
			}
			if _, err := os.Stat(gate); err != nil || time.Now().After(deadline) {
				return 1
			}
		}
	}
	return ProcessMain(args, os.Stdout, os.Stderr)
}

// noticeGate is a world whose notice workers wait for release.
type noticeGate struct {
	*cliProcessWorld
	dir string
}

func gateNoticeWorkers(t *testing.T, w *cliProcessWorld) noticeGate {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	gated := *w
	gated.env = maps.Clone(w.env)
	gated.executable = self
	dir := t.TempDir()
	gated.env[noticeWorkerGateEnv] = dir
	return noticeGate{&gated, dir}
}

// started returns the pids of all gated workers so far.
func (g noticeGate) started() []int64 {
	g.t.Helper()
	files, err := filepath.Glob(filepath.Join(g.dir, "started-*"))
	if err != nil {
		g.t.Fatal(err)
	}
	var pids []int64
	for _, file := range files {
		_, pid, _ := strings.Cut(filepath.Base(file), "-")
		value, err := strconv.ParseInt(pid, 10, 64)
		if err != nil {
			g.t.Fatal(err)
		}
		pids = append(pids, value)
	}
	return pids
}

func (g noticeGate) release(pids ...int64) {
	g.t.Helper()
	for _, pid := range pids {
		writeFixture(g.t, filepath.Join(g.dir, fmt.Sprintf("release-%d", pid)), "")
	}
}

func (g noticeGate) waitGone(pids ...int64) {
	g.t.Helper()
	for _, pid := range pids {
		g.waitObserverGone(int(pid))
	}
}

// startLate runs one command whose notice worker does not become ready, and
// returns the command's document and the new worker, which must still run.
func (g noticeGate) startLate(warning string, args ...string) (map[string]any, int64) {
	g.t.Helper()
	before := g.started()
	result := g.run(append(args, "--json")...)
	var doc map[string]any
	if result.ExitCode != 0 || json.Unmarshal(result.Stdout, &doc) != nil {
		g.t.Fatalf("%q: exit %d stdout %q stderr %q", args, result.ExitCode, result.Stdout, result.Stderr)
	}
	added := slices.DeleteFunc(g.started(), func(pid int64) bool { return slices.Contains(before, pid) })
	if len(added) != 1 {
		g.t.Fatalf("%d workers started, want 1", len(added))
	}
	if !g.processAlive(added[0]) {
		g.t.Fatalf("the late worker was killed and nothing replaces it: %v, stderr %q",
			g.rows("SELECT reply_state, timeout_state FROM request_notifications"), result.Stderr)
	}
	if !strings.Contains(string(result.Stderr), warning) {
		g.t.Fatalf("stderr %q lacks %q", result.Stderr, warning)
	}
	return doc, added[0]
}

const (
	lateReplyWarning    = "Reply notice queued but worker unconfirmed: notice worker is still starting"
	lateObserverWarning = "Timeout notification unconfirmed (notice worker is still starting); the request is retained"
)

func replyArgs(item batchItem) []string {
	return []string{"reply", item.id, "--receipt", item.receipt, "--message", "answer " + item.id}
}

// offlineTalk is a waiting sender in a traced pane and an offline recipient.
func (w *cliProcessWorld) offlineTalk() (traced *cliProcessWorld, trace *tmuxTrace, sender *mockAgent) {
	w.t.Helper()
	writeFixture(w.t, w.config, `{"notifications":{"replyBatchWindowMs":0,"typingQuietMs":0}}`)
	caller, sender, base := w.agentWorld(nil)
	caller.jsonCommand("name", "sender")
	w.bindOfflineRecipient(base, sender.server)
	traced, trace = traceTmux(w.t, caller)
	return traced, trace, sender
}

func (w *cliProcessWorld) timeoutHint(id, duration string) string {
	return "▚ … offline · slow start · no reply yet · " + duration + " · " + w.binary + " result " + id[4:12]
}

// pasteBarrier puts a tmux ahead of the traced one that stops after a paste
// has taken effect, so a test can end the worker in the middle of its send.
func pasteBarrier(t *testing.T, g noticeGate) (pasted string) {
	t.Helper()
	next, ok := invoke.FindExecutable("tmux", g.env["PATH"])
	if !ok {
		t.Fatal("no tmux on PATH")
	}
	dir := t.TempDir()
	pasted = filepath.Join(dir, "pasted")
	script := "#!/bin/sh\n" + shellWord(next) + ` "$@"
status=$?
for word; do
	case "$word" in "'paste-buffer' "*) ;; *) continue ;; esac
	: > ` + shellWord(pasted) + `
	exec /bin/sleep 5
done
exit $status
`
	linkFixtureScript(t, filepath.Join(dir, "tmux"), script)
	g.env["PATH"] = dir + string(os.PathListSeparator) + g.env["PATH"]
	return pasted
}

func waitFile(t *testing.T, path string) {
	t.Helper()
	waitForPrivateFake(t, t.Context(), func() (bool, error) {
		_, err := os.Stat(path)
		return err == nil, nil
	})
}

// A worker that misses the start deadline still sends its hint once, with no
// other reply or command, and then ends.
func TestLateReplyNoticeWorkerProcess(t *testing.T) {
	t.Parallel()
	t.Run("delivers without another reply", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			b := w.newBatchWorld()
			settingsFile(t, w, 100, 0)
			item := b.request("receiver")
			gate := gateNoticeWorkers(t, b.traced)
			doc, worker := gate.startLate(lateReplyWarning, replyArgs(item)...)
			requireSubset(t, doc, map[string]any{"notification": "queued"})
			if b.pastes() != 0 {
				t.Fatal("a notice was sent before the worker started")
			}
			gate.release(worker)
			waitWithin(t, 5*time.Second, "the late worker's notice", b.allSent)
			gate.waitGone(worker)
			waitInput(t, b.from, "▚ ✓ receiver · batch question · "+item.id)
			if b.pastes() != 1 || len(b.batches()) != 0 {
				t.Fatalf("pastes %d batches %v", b.pastes(), b.batches())
			}
			if entries, err := os.ReadDir(filepath.Join(w.root, "reply-notice-workers")); err != nil || len(entries) != 0 {
				t.Fatalf("worker files %v %v", entries, err)
			}
		})
	})

	// The second reply finds the batch unclaimed and starts its own worker.
	t.Run("two workers for one batch", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			b := w.newBatchWorld()
			settingsFile(t, w, 100, 0)
			items := []batchItem{b.request("receiver"), b.request("receiver")}
			gate := gateNoticeWorkers(t, b.traced)
			_, first := gate.startLate(lateReplyWarning, replyArgs(items[0])...)
			_, second := gate.startLate(lateReplyWarning, replyArgs(items[1])...)
			if rows := b.batches(); len(rows) != 1 || rows[0]["members"] != int64(2) || rows[0]["worker_pid"] != nil {
				t.Fatalf("batches %v", rows)
			}
			gate.release(first, second)
			waitWithin(t, 5*time.Second, "the shared batch", b.allSent)
			gate.waitGone(first, second)
			if b.pastes() != 1 || len(b.batches()) != 0 {
				t.Fatalf("pastes %d batches %v", b.pastes(), b.batches())
			}
		})
	})

	t.Run("worker killed after its paste", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			b := w.newBatchWorld()
			settingsFile(t, w, 100, 0)
			items := []batchItem{b.request("receiver"), b.request("receiver")}
			gate := gateNoticeWorkers(t, b.traced)
			pasted := pasteBarrier(t, gate)
			_, first := gate.startLate(lateReplyWarning, replyArgs(items[0])...)
			_, second := gate.startLate(lateReplyWarning, replyArgs(items[1])...)
			gate.release(first)
			waitFile(t, pasted)
			w.signal(first, "KILL")
			gate.waitGone(first)
			gate.release(second)
			gate.waitGone(second)
			if b.pastes() != 1 {
				t.Fatalf("pastes %d", b.pastes())
			}
			for _, state := range b.states() {
				if state == "sent" {
					t.Fatalf("an interrupted send was reported as sent: %v", b.states())
				}
			}
		})
	})
}

func TestLateRequestObserverProcess(t *testing.T) {
	t.Parallel()
	t.Run("hints at the deadline", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			traced, trace, sender := w.offlineTalk()
			gate := gateNoticeWorkers(t, traced)
			doc, worker := gate.startLate(lateObserverWarning, "talk", "offline", "slow start", "--timeout", "6")
			requireSubset(t, doc, map[string]any{"status": "queued", "offline": true})
			id := doc["requestId"].(string)
			gate.release(worker)
			waitWithin(t, 10*time.Second, "the timeout hint", func() bool { return w.routingRows()[0]["timeout_state"] == "sent" })
			if deadline := w.routingRows()[0]["deadline_ms"].(int64); time.Now().UnixMilli() < deadline {
				t.Fatalf("hint sent before the deadline %d", deadline)
			}
			gate.waitGone(worker)
			waitInput(t, sender, w.timeoutHint(id, "6s"))
			if trace.count("paste-buffer") != 1 {
				t.Fatalf("pastes %d", trace.count("paste-buffer"))
			}
			requireMissing(t, w.observerLog(id))
		})
	})

	// observe runs one more observer for the request to its end. The shell
	// keeps it from leading a process group, which could not detach.
	observe := func(w *cliProcessWorld, id string) {
		w.t.Helper()
		if result := w.tool("/bin/sh", "-c", `"$1" __request-observer "$2" & wait $!`, "observe", w.executable, id); result.ExitCode != 0 {
			w.t.Fatalf("observer: %+v %q", result, result.Stderr)
		}
	}

	t.Run("two observers for one request", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			traced, trace, sender := w.offlineTalk()
			gate := gateNoticeWorkers(t, traced)
			doc, worker := gate.startLate(lateObserverWarning, "talk", "offline", "slow start", "--timeout", "1")
			gate.release(worker)
			observe(traced, doc["requestId"].(string))
			gate.waitGone(worker)
			requireSubset(t, w.routingRows()[0], map[string]any{"timeout_state": "sent"})
			waitInput(t, sender, w.timeoutHint(doc["requestId"].(string), "1s"))
			if trace.count("paste-buffer") != 1 {
				t.Fatalf("pastes %d", trace.count("paste-buffer"))
			}
		})
	})

	t.Run("observer killed after its paste", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			traced, trace, _ := w.offlineTalk()
			gate := gateNoticeWorkers(t, traced)
			pasted := pasteBarrier(t, gate)
			doc, worker := gate.startLate(lateObserverWarning, "talk", "offline", "slow start", "--timeout", "1")
			gate.release(worker)
			waitFile(t, pasted)
			w.signal(worker, "KILL")
			gate.waitGone(worker)
			observe(traced, doc["requestId"].(string))
			if trace.count("paste-buffer") != 1 {
				t.Fatalf("pastes %d", trace.count("paste-buffer"))
			}
			if state := w.routingRows()[0]["timeout_state"]; state == "sent" {
				t.Fatalf("an interrupted send was reported as %v", state)
			}
		})
	})
}

// A worker that exits or answers wrongly is broken, not late: it is ended and
// the person is told at once.
func TestBrokenNoticeWorkerProcess(t *testing.T) {
	t.Parallel()
	for mode, cause := range map[string]string{
		"exit":   "notice worker did not acknowledge startup: EOF",
		"answer": "invalid notice worker acknowledgment",
	} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				b := w.newBatchWorld()
				settingsFile(t, w, 100, 0)
				w.bindOfflineRecipient(b.base, b.receiver.server)
				item := b.request("receiver")
				gate := gateNoticeWorkers(t, b.traced)
				gate.env[noticeWorkerBrokenEnv] = mode
				for warning, args := range map[string][]string{
					"Reply notice queued but worker unavailable: " + cause:  replyArgs(item),
					"Timeout notification unavailable (" + cause + "); the": {"talk", "offline", "broken start", "--identity", "sender", "--timeout", "1"},
				} {
					result := gate.run(append(args, "--json")...)
					if result.ExitCode != 0 || !strings.Contains(string(result.Stderr), warning) {
						t.Fatalf("%q: exit %d stderr %q, want %q", args, result.ExitCode, result.Stderr, warning)
					}
				}
				workers := gate.started()
				if len(workers) != 2 {
					t.Fatalf("workers %v", workers)
				}
				for _, pid := range workers {
					if w.processAlive(pid) {
						t.Fatalf("broken worker %d still runs", pid)
					}
				}
			})
		})
	}
}

// A late worker that cannot open its state is not a leftover: it fails in its
// own bounded time and keeps its diagnosis.
func TestLateNoticeWorkerWithBrokenStateEnds(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		traced, trace, _ := w.offlineTalk()
		gate := gateNoticeWorkers(t, traced)
		doc, worker := gate.startLate(lateObserverWarning, "talk", "offline", "slow start", "--timeout", "1")
		if err := os.Rename(w.database, w.database+".moved"); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(w.database, 0700); err != nil {
			t.Fatal(err)
		}
		gate.release(worker)
		gate.waitGone(worker)
		if log := string(mustRead(t, w.observerLog(doc["requestId"].(string)))); !strings.Contains(log, "request timeout observer unavailable") {
			t.Fatalf("log %q", log)
		}
		if trace.count("paste-buffer") != 0 {
			t.Fatal("a broken worker sent a hint")
		}
	})
}

// A start that hangs ends itself at the limit; an acknowledged worker does not.
func TestNoticeWorkerStartLimit(t *testing.T) {
	for _, ready := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			var stdout bytes.Buffer
			var expired atomic.Bool
			starting := boundNoticeStart(&stdout, func() { expired.Store(true) })
			time.Sleep(noticeWorkerStartLimit - time.Nanosecond)
			synctest.Wait()
			if expired.Load() {
				t.Fatal("the start ended before its limit")
			}
			if ready {
				acknowledgeNoticeWorker(starting)
			}
			time.Sleep(time.Hour)
			synctest.Wait()
			if expired.Load() == ready || ready != (stdout.String() == string([]byte{noticeWorkerReady})) {
				t.Fatalf("ready=%t expired=%t stdout=%q", ready, expired.Load(), stdout.String())
			}
		})
	}
}
