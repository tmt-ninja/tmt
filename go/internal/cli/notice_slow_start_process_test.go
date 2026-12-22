//go:build darwin || linux

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// workerGate holds the notice workers of a world before their startup.
type workerGate struct {
	w   *cliProcessWorld
	dir string
}

// gateWorkers runs the world's CLI through the gated fixture. It must run
// before the world's agents start, so that they inherit both.
func (w *cliProcessWorld) gateWorkers() workerGate {
	w.t.Helper()
	binary := filepath.Join(w.t.TempDir(), flavor.Binary)
	var flags []string
	if flavor.NativeCompatible {
		flags = append(flags, "-tags=nativecompat")
	}
	if err := clitest.LinkBuild(w.ctx, binary, "../../test/fixtures/gated-notice-cli", flags...); err != nil {
		w.t.Fatal(err)
	}
	gate := workerGate{w, w.t.TempDir()}
	w.executable, w.env["TMT_FIXTURE_WORKER_GATE"] = binary, gate.dir
	// Runs before the world is removed, also when the test fails.
	w.t.Cleanup(gate.release)
	return gate
}

func (g workerGate) set(name string) {
	writeFixture(g.w.t, filepath.Join(g.dir, name), "")
}

func (g workerGate) release() { _ = os.Remove(filepath.Join(g.dir, "hold")) }

func (g workerGate) workers() []int {
	g.w.t.Helper()
	found, err := filepath.Glob(filepath.Join(g.dir, "worker-*"))
	if err != nil {
		g.w.t.Fatal(err)
	}
	var pids []int
	for _, path := range found {
		pid, err := strconv.Atoi(strings.TrimPrefix(filepath.Base(path), "worker-"))
		if err != nil {
			g.w.t.Fatal(err)
		}
		pids = append(pids, pid)
	}
	return pids
}

// held requires count workers that outlived the command that started them.
func (g workerGate) held(count int) []int {
	g.w.t.Helper()
	pids := g.workers()
	if len(pids) != count {
		g.w.t.Fatalf("gated workers %v, want %d", pids, count)
	}
	for _, pid := range pids {
		if !g.w.processAlive(int64(pid)) {
			g.w.t.Fatalf("slow worker %d did not survive its starting command", pid)
		}
	}
	return pids
}

func (g workerGate) finish(pids []int) {
	g.w.t.Helper()
	g.release()
	for _, pid := range pids {
		g.w.waitObserverGone(pid)
	}
}

// linesWith counts the lines the agent received that name value.
func (m *mockAgent) linesWith(value string) int {
	n := 0
	for _, line := range strings.Split(m.file("input"), "\n") {
		if strings.Contains(line, value) {
			n++
		}
	}
	return n
}

// startWarned runs a command whose notice worker is not ready in time.
func (w *cliProcessWorld) startWarned(warning string, args ...string) map[string]any {
	w.t.Helper()
	started := time.Now()
	result := w.run(append(args, "--json")...)
	// The 3 s start wait plus the command itself, never the worker's limit.
	if elapsed := time.Since(started); elapsed >= 8*time.Second {
		w.t.Fatalf("%q waited %s", args, elapsed)
	}
	if result.ExitCode != 0 || !strings.Contains(string(result.Stderr), warning) {
		w.t.Fatalf("%q: exit %d stdout %q stderr %q", args, result.ExitCode, result.Stdout, result.Stderr)
	}
	var doc map[string]any
	if err := json.Unmarshal(result.Stdout, &doc); err != nil {
		w.t.Fatalf("%q: stdout %q: %v", args, result.Stdout, err)
	}
	return doc
}

type slowReplyWorld struct {
	w                         *cliProcessWorld
	gate                      workerGate
	sender                    *mockAgent
	senderCaller, replyCaller *cliProcessWorld
}

func newSlowReplyWorld(w *cliProcessWorld) slowReplyWorld {
	w.t.Helper()
	gate := w.gateWorkers()
	writeFixture(w.t, w.config, `{"notifications":{"replyBatchWindowMs":100,"typingQuietMs":0}}`)
	caller, sender, base := w.agentWorld(nil)
	caller.jsonCommand("name", "sender")
	// Gated, so that the test sends the recipient's replies itself.
	recipient := w.mockAgent(base, sender.server, map[string]string{"MOCK_GATE": "1"})
	replyCaller := recipient.caller(base)
	replyCaller.jsonCommand("name", "receiver")
	gate.set("hold")
	return slowReplyWorld{w, gate, sender, caller, replyCaller}
}

func (s slowReplyWorld) ask(text string) (id, receipt string) {
	s.w.t.Helper()
	id = s.senderCaller.jsonCommand("talk", "receiver", text, "--detach")["requestId"].(string)
	shown := s.senderCaller.jsonCommand("x", "show", id, "--incoming", "--identity", "receiver")
	return id, field(shown, "exchange.reply.receipt").(string)
}

func (s slowReplyWorld) reply(id, receipt string) {
	s.w.t.Helper()
	doc := s.replyCaller.startWarned("Reply notice queued: notice worker not ready within 3s",
		"reply", id, "--receipt", receipt, "--message", "slow answer")
	if doc["notification"] != "queued" {
		s.w.t.Fatalf("reply %v", doc)
	}
}

// delivered requires each reply hint exactly once, with no worker or log left.
func (s slowReplyWorld) delivered(ids ...string) {
	s.w.t.Helper()
	for _, id := range ids {
		s.w.waitRouting(id, func(row map[string]any) bool { return row["reply_state"] == "sent" })
		waitWithin(s.w.t, 10*time.Second, "reply hint for "+id, func() bool { return s.sender.linesWith(id) > 0 })
	}
	waitWithin(s.w.t, 10*time.Second, "settled batches", func() bool {
		return len(s.w.rows("SELECT id FROM reply_notice_batches")) == 0
	})
	for _, id := range ids {
		if got := s.sender.linesWith(id); got != 1 {
			s.w.t.Fatalf("reply hint for %s delivered %d times: %q", id, got, s.sender.file("input"))
		}
	}
}

func TestSlowReplyNoticeWorkerProcess(t *testing.T) {
	t.Parallel()
	t.Run("delivers without another reply", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			s := newSlowReplyWorld(w)
			id, receipt := s.ask("one")
			s.reply(id, receipt)
			pids := s.gate.held(1)
			s.gate.finish(pids)
			s.delivered(id)
			entries, err := os.ReadDir(filepath.Join(w.root, "reply-notice-workers"))
			if err != nil || len(entries) != 0 {
				t.Fatalf("worker logs %v %v", entries, err)
			}
		})
	})

	t.Run("two workers for one batch deliver once", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			s := newSlowReplyWorld(w)
			first, firstReceipt := s.ask("one")
			second, secondReceipt := s.ask("two")
			s.reply(first, firstReceipt)
			s.reply(second, secondReceipt)
			pids := s.gate.held(2)
			if batches := w.rows("SELECT id FROM reply_notice_batches"); len(batches) != 1 {
				t.Fatalf("batches %v", batches)
			}
			s.gate.finish(pids)
			s.delivered(first, second)
		})
	})

	t.Run("a worker that dies is replaced by the next reply", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			s := newSlowReplyWorld(w)
			first, firstReceipt := s.ask("one")
			second, secondReceipt := s.ask("two")
			s.reply(first, firstReceipt)
			dead := s.gate.held(1)[0]
			w.signal(int64(dead), "KILL")
			w.waitObserverGone(dead)
			s.reply(second, secondReceipt)
			var live []int
			for _, pid := range s.gate.workers() {
				if pid != dead {
					live = append(live, pid)
				}
			}
			s.gate.finish(live)
			s.delivered(first, second)
		})
	})

	t.Run("a broken worker is reported and not left", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			s := newSlowReplyWorld(w)
			id, receipt := s.ask("one")
			s.gate.set("broken")
			s.replyCaller.startWarned("Reply notice queued but worker unavailable: notice worker did not acknowledge startup",
				"reply", id, "--receipt", receipt, "--message", "answer")
			if pids := s.gate.workers(); len(pids) != 0 {
				t.Fatalf("broken workers %v", pids)
			}
		})
	})
}

type slowObserverWorld struct {
	w      *cliProcessWorld
	gate   workerGate
	caller *cliProcessWorld
	sender *mockAgent
}

func newSlowObserverWorld(w *cliProcessWorld) slowObserverWorld {
	w.t.Helper()
	gate := w.gateWorkers()
	writeFixture(w.t, w.config, `{"notifications":{"replyBatchWindowMs":0,"typingQuietMs":0}}`)
	caller, sender, base := w.agentWorld(nil)
	caller.jsonCommand("name", "sender")
	w.bindOfflineRecipient(base, sender.server)
	gate.set("hold")
	return slowObserverWorld{w, gate, caller, sender}
}

func (s slowObserverWorld) ask(timeout string) (id string) {
	s.w.t.Helper()
	doc := s.caller.startWarned("Timeout notification not confirmed (notice worker not ready within 3s",
		"talk", "offline", "kept offline", "--timeout", timeout)
	return doc["requestId"].(string)
}

// observe runs one more observer as a background child of a shell: like a
// spawned one it does not lead its process group, so it can enter a session.
func (s slowObserverWorld) observe(id string) (ports.Bounded, error) {
	var env []string
	for key, value := range s.caller.env {
		env = append(env, key+"="+value)
	}
	return clitest.RunSpec(s.w.ctx, ports.ProcessSpec{Path: "/bin/sh",
		Args: []string{"-c", `"$0" __request-observer "$1" & wait $!`, s.w.executable, id},
		Env:  env, Dir: s.w.sandbox, Timeout: 30 * time.Second, MaxOut: 1 << 16})
}

func (s slowObserverWorld) hinted(id string) {
	s.w.t.Helper()
	s.w.waitRouting(id, func(row map[string]any) bool { return row["timeout_state"] == "sent" })
	waitWithin(s.w.t, 10*time.Second, "timeout hint", func() bool { return s.sender.linesWith("no reply yet") > 0 })
	if got := s.sender.linesWith("no reply yet"); got != 1 {
		s.w.t.Fatalf("timeout hint delivered %d times: %q", got, s.sender.file("input"))
	}
}

func TestSlowRequestObserverProcess(t *testing.T) {
	t.Parallel()
	t.Run("hints at its deadline", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			s := newSlowObserverWorld(w)
			id := s.ask("6")
			pids := s.gate.held(1)
			s.gate.release()
			s.hinted(id)
			deadline := s.w.routingRows()[0]["deadline_ms"].(int64)
			if now := time.Now().UnixMilli(); now < deadline {
				t.Fatalf("hint at %d, before the deadline %d", now, deadline)
			}
			s.gate.finish(pids)
			requireMissing(t, w.observerLog(id))
		})
	})

	t.Run("two observers hint once", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			s := newSlowObserverWorld(w)
			id := s.ask("1")
			second := make(chan error, 1)
			go func() {
				result, err := s.observe(id)
				if err == nil && result.ExitCode != 0 {
					t.Errorf("second observer: %d %q", result.ExitCode, result.Stderr)
				}
				second <- err
			}()
			waitWithin(t, 10*time.Second, "second observer", func() bool { return len(s.gate.workers()) == 2 })
			pids := s.gate.held(2)
			s.gate.release()
			if err := <-second; err != nil {
				t.Fatal(err)
			}
			s.gate.finish(pids)
			s.hinted(id)
		})
	})

	t.Run("an observer that dies after its claim is not repeated", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			s := newSlowObserverWorld(w)
			id := s.ask("1")
			pid := s.gate.held(1)[0]
			s.gate.release()
			s.w.waitRouting(id, func(row map[string]any) bool { return row["timeout_state"] != "not_attempted" })
			// The paste waits before Enter, so the claim is still unsettled.
			w.signal(int64(pid), "KILL")
			w.waitObserverGone(pid)
			state := w.routingRows()[0]["timeout_state"]
			before := s.sender.linesWith("no reply yet")
			again, err := s.observe(id)
			if err != nil || again.ExitCode != 0 {
				t.Fatalf("second observer: %v %d %q", err, again.ExitCode, again.Stderr)
			}
			if got := w.routingRows()[0]["timeout_state"]; state != "claimed" || got != state {
				t.Fatalf("timeout state %v then %v, want claimed", state, got)
			}
			if got := s.sender.linesWith("no reply yet"); got != before || got > 1 {
				t.Fatalf("hint lines %d then %d", before, got)
			}
		})
	})

	t.Run("a broken observer is reported and not left", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			s := newSlowObserverWorld(w)
			s.gate.set("broken")
			doc := s.caller.startWarned("Timeout notification unavailable (notice worker did not acknowledge startup",
				"talk", "offline", "kept offline", "--timeout", "1")
			if pids := s.gate.workers(); len(pids) != 0 || doc["requestId"] == nil {
				t.Fatalf("broken observers %v %v", pids, doc)
			}
		})
	})
}
