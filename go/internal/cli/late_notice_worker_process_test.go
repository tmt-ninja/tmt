//go:build darwin || linux

package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// lateWorkerCLI is a caller whose notice worker does not get ready until the
// gate is released. The caller is the real CLI. Its first tmux call, which
// precedes the worker, puts the gated CLI in place of its own executable.
type lateWorkerCLI struct {
	*cliProcessWorld
	gate string
}

func (w *cliProcessWorld) lateWorker(from *cliProcessWorld) lateWorkerCLI {
	w.t.Helper()
	gate, held := heldCLI(w.t, w.ctx)
	caller := *from
	caller.executable = filepath.Join(gate, "caller")
	if err := os.Link(filepath.Join(gate, "real"), caller.executable); err != nil {
		w.t.Fatal(err)
	}
	real, ok := invoke.FindExecutable("tmux", from.env["PATH"])
	if !ok {
		w.t.Fatal("no tmux on PATH")
	}
	bin := filepath.Join(gate, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		w.t.Fatal(err)
	}
	script := "#!/bin/sh\nif [ -e " + shellWord(held) + " ]; then /bin/mv -f " + shellWord(held) + " " + shellWord(caller.executable) + " || exit 1; fi\n" +
		"exec " + shellWord(real) + " \"$@\"\n"
	if err := clitest.LinkScript(filepath.Join(bin, "tmux"), script); err != nil {
		w.t.Fatal(err)
	}
	caller.env = maps.Clone(from.env)
	caller.env["PATH"] = bin + ":" + from.env["PATH"]
	return lateWorkerCLI{&caller, gate}
}

// runLate runs a command whose worker stays gated. The command still succeeds,
// says so on stderr and leaves the worker alive in its own process group.
func (c lateWorkerCLI) runLate(warning string, args ...string) (map[string]any, int64) {
	c.t.Helper()
	started := time.Now()
	res := c.run(append(args, "--json")...)
	// The caller gives up at its unchanged 3 s; run itself is bounded.
	if elapsed := time.Since(started); elapsed < 3*time.Second {
		c.t.Fatalf("caller took %s", elapsed)
	}
	var doc map[string]any
	if err := json.Unmarshal(res.Stdout, &doc); err != nil || res.ExitCode != 0 || !strings.HasPrefix(string(res.Stderr), "warning: "+warning) {
		c.t.Fatalf("exit %d stdout %q stderr %q (%v)", res.ExitCode, res.Stdout, res.Stderr, err)
	}
	var pid, group int64
	if _, err := fmt.Sscan(string(mustRead(c.t, filepath.Join(c.gate, "started"))), &pid, &group); err != nil || pid != group || !c.processAlive(pid) {
		c.t.Fatalf("late worker pid %d group %d alive %t (%v)", pid, group, pid > 1 && c.processAlive(pid), err)
	}
	return doc, pid
}

func (c lateWorkerCLI) release() { writeFixture(c.t, filepath.Join(c.gate, "release"), "") }

// holdPaste makes from's next paste-buffer reach the pane and then not return,
// so its worker can be killed after the input and before it settles.
func (w *cliProcessWorld) holdPaste(from *cliProcessWorld) (*cliProcessWorld, string) {
	w.t.Helper()
	real, ok := invoke.FindExecutable("tmux", from.env["PATH"])
	if !ok {
		w.t.Fatal("no tmux on PATH")
	}
	dir := w.t.TempDir()
	script := "#!/bin/sh\nd=" + shellWord(dir) + "\nfor word; do\n\tif [ \"$word\" = paste-buffer ]; then\n\t\t" + shellWord(real) + ` "$@" || exit
		: > "$d/pasted"
		i=0
		while [ ! -e "$d/release" ] && [ -d "$d" ] && [ $i -lt 3000 ]; do i=$((i+1)); /bin/sleep 0.02; done
		exit 1
	fi
done
exec ` + shellWord(real) + " \"$@\"\n"
	if err := clitest.LinkScript(filepath.Join(dir, "tmux"), script); err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { _ = os.WriteFile(filepath.Join(dir, "release"), nil, 0600) })
	caller := *from
	caller.env = maps.Clone(from.env)
	caller.env["PATH"] = dir + ":" + from.env["PATH"]
	return &caller, filepath.Join(dir, "pasted")
}

func (w *cliProcessWorld) killAfterPaste(pid int, pasted string) {
	w.t.Helper()
	waitWithin(w.t, 10*time.Second, "paste reached the pane", func() bool { _, err := os.Stat(pasted); return err == nil })
	w.signal(int64(pid), "KILL")
	w.waitObserverGone(pid)
}

func (w *cliProcessWorld) requireNoWorkerLogs(directory string) {
	w.t.Helper()
	waitWithin(w.t, 5*time.Second, directory+" empty", func() bool {
		entries, err := os.ReadDir(filepath.Join(w.root, directory))
		return err == nil && len(entries) == 0
	})
}

func TestLateReplyNoticeWorkerProcess(t *testing.T) {
	t.Parallel()
	const warning = "Reply notice queued but may be late or missing: the worker is still starting; inspect "
	// answer, unlike reply, looks up its own pane in tmux before it schedules.
	reply := func(item batchItem) []string {
		return []string{"answer", "--request", item.id, "answer " + item.id}
	}
	t.Run("delivers without another reply", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			b := w.newBatchWorld()
			settingsFile(t, w, 100, 0)
			late := w.lateWorker(b.traced)
			doc, pid := late.runLate(warning, reply(b.request("receiver"))...)
			requireSubset(t, doc, map[string]any{"notification": "queued"})
			if b.pastes() != 0 || len(b.batches()) != 1 {
				t.Fatalf("before release: pastes %d batches %v", b.pastes(), b.batches())
			}
			late.release()
			waitWithin(t, 10*time.Second, "late notice delivered", b.allSent)
			b.workerGone(pid)
			if b.pastes() != 1 || len(b.batches()) != 0 {
				t.Fatalf("pastes %d batches %v", b.pastes(), b.batches())
			}
			w.requireNoWorkerLogs("reply-notice-workers")
		})
	})

	t.Run("two late workers for one batch send once", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			b := w.newBatchWorld()
			settingsFile(t, w, 100, 0)
			first, second := w.lateWorker(b.traced), w.lateWorker(b.traced)
			items := []batchItem{b.request("receiver"), b.request("receiver")}
			_, one := first.runLate(warning, reply(items[0])...)
			_, two := second.runLate(warning, reply(items[1])...)
			if batches := b.batches(); len(batches) != 1 || batches[0]["members"] != int64(2) {
				t.Fatalf("batches %v", batches)
			}
			first.release()
			second.release()
			waitWithin(t, 10*time.Second, "late notices delivered", b.allSent)
			b.workerGone(one)
			b.workerGone(two)
			if b.pastes() != 1 || len(b.batches()) != 0 {
				t.Fatalf("pastes %d batches %v", b.pastes(), b.batches())
			}
			w.requireNoWorkerLogs("reply-notice-workers")
		})
	})

	t.Run("a worker killed after its input is not replayed", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			b := w.newBatchWorld()
			settingsFile(t, w, 100, 0)
			items := []batchItem{b.request("receiver"), b.request("receiver")}
			held, pasted := w.holdPaste(b.traced)
			late := w.lateWorker(held)
			_, pid := late.runLate(warning, reply(items[0])...)
			late.release()
			w.killAfterPaste(int(pid), pasted)
			b.reply(items[1])
			waitWithin(t, 10*time.Second, "both notices settled", func() bool {
				states := b.states()
				return states[0] == "uncertain" && states[1] == "sent"
			})
			if b.pastes() != 2 || len(b.batches()) != 0 {
				t.Fatalf("pastes %d batches %v", b.pastes(), b.batches())
			}
			for _, item := range items {
				line := "▚ ✓ receiver · batch question · " + item.id
				waitInput(t, b.from, line)
				if n := b.from.inputLines(line); n != 1 {
					t.Fatalf("%q shown %d times", line, n)
				}
			}
		})
	})
}

func TestLateRequestObserverProcess(t *testing.T) {
	t.Parallel()
	const warning = "Timeout notification may be late or missing (the worker is still starting); the request is retained"
	offline := func(t *testing.T, w *cliProcessWorld) (*cliProcessWorld, *tmuxTrace) {
		writeFixture(t, w.config, `{"notifications":{"replyBatchWindowMs":0,"typingQuietMs":0}}`)
		caller, self, base := w.agentWorld(map[string]string{"MOCK_MODE": "silent"})
		caller.jsonCommand("name", "sender")
		w.bindOfflineRecipient(base, self.server)
		return traceTmux(t, caller)
	}
	state := func(w *cliProcessWorld, want string) func() bool {
		return func() bool { return w.routingRows()[0]["timeout_state"] == want }
	}

	// Two more observers of the same request run beside the late one.
	for _, extra := range []int{0, 2} {
		t.Run(fmt.Sprintf("hints once at the deadline beside %d others", extra), func(t *testing.T) {
			t.Parallel()
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				caller, trace := offline(t, w)
				late := w.lateWorker(caller)
				doc, pid := late.runLate(warning, "talk", "offline", "late observer", "--timeout", "8")
				id := doc["requestId"].(string)
				late.release()
				var others []*runningCLI
				for range extra {
					others = append(others, caller.startCLI("__request-observer", id))
				}
				waitWithin(t, 15*time.Second, "timeout hint", state(w, "sent"))
				if now, due := time.Now().UnixMilli(), w.routingRows()[0]["deadline_ms"].(int64); now < due {
					t.Fatalf("hint at %d before its deadline %d", now, due)
				}
				w.waitObserverGone(int(pid))
				for _, other := range others {
					<-other.done
					if code := other.cmd.ProcessState.ExitCode(); code != 0 {
						t.Fatalf("other observer exit %d %q", code, other.stderr.String())
					}
				}
				if n := trace.count("paste-buffer"); n != 1 {
					t.Fatalf("pastes %d", n)
				}
				requireMissing(t, w.observerLog(id))
			})
		})
	}

	t.Run("an observer killed after its input is not replayed", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, trace := offline(t, w)
			held, pasted := w.holdPaste(caller)
			late := w.lateWorker(held)
			doc, pid := late.runLate(warning, "talk", "offline", "killed observer", "--timeout", "1")
			late.release()
			w.killAfterPaste(int(pid), pasted)
			next := caller.startCLI("__request-observer", doc["requestId"].(string))
			<-next.done
			if code := next.cmd.ProcessState.ExitCode(); code != 0 || !state(w, "claimed")() || trace.count("paste-buffer") != 1 {
				t.Fatalf("next observer exit %d, rows %v, pastes %d", code, w.routingRows(), trace.count("paste-buffer"))
			}
		})
	})
}

const hungNoticeWorkerEnv = "TMT_TEST_HUNG_NOTICE_WORKER"

// A worker that hangs before it is ready ends itself and keeps its reason.
func TestHungNoticeWorkerEndsItself(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"__reply-notice-worker", "__request-observer"} {
		private := t.TempDir()
		res, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{Path: executable, Args: []string{"-test.run=^TestHungNoticeWorkerChild$"},
			Env: append(tmuxtest.GuardEnv(), "PATH="+clitest.ToolPath, "TMPDIR="+os.TempDir(), "HOME="+private, home.EnvHome+"="+filepath.Join(private, "state"),
				"TMT_GO_CLI_TEST_ADAPTER=1", hungNoticeWorkerEnv+"="+command),
			Timeout: 30 * time.Second, MaxOut: 64 << 10})
		if err != nil || res.ExitCode != 1 || string(res.Stderr) != "notice worker was not ready within 100ms\n" {
			t.Fatalf("%s: %v exit %d stdout %q stderr %q", command, err, res.ExitCode, res.Stdout, res.Stderr)
		}
	}
}

func TestHungNoticeWorkerChild(t *testing.T) {
	command := os.Getenv(hungNoticeWorkerEnv)
	if command == "" {
		return
	}
	const id = "4322708e-2007-4010-bac4-3c0aeeba5851"
	inv := invocation{path: []string{command}, operands: []string{id, id}}
	if command == "__request-observer" {
		inv.operands = []string{"req_" + id}
	}
	hang := func() error { <-t.Context().Done(); return t.Context().Err() }
	application{}.runNoticeWorkerWith(t.Context(), home.Root{}, inv, io.Discard, os.Stderr, 100*time.Millisecond, hang,
		func(home.Root, string, *os.File) error { return nil })
}
