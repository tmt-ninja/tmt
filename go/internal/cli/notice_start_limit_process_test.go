//go:build darwin || linux

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// hungNoticeLimit is past the command's start wait and inside the row's budget.
const hungNoticeLimit = noticeStartWait + 2*time.Second

func init() {
	noticeChildPrepare = func(dir string) {
		if _, err := os.Stat(filepath.Join(dir, "hang")); err != nil {
			return
		}
		noticeStartLimit = hungNoticeLimit
		noticeWorkerEnter = func() error {
			if err := enterNoticeSession(); err != nil {
				return err
			}
			select {} // Never ready: only the worker's own limit ends it.
		}
		_ = os.WriteFile(filepath.Join(dir, "release"), nil, 0o600)
	}
}

// A worker that never becomes ready ends itself, and the command says that
// nothing is confirmed.
func TestHungNoticeWorkerEndsItself(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		writeFixture(t, w.config, `{"notifications":{"replyBatchWindowMs":0,"typingQuietMs":0}}`)
		caller, self, base := w.agentWorld(nil)
		caller.jsonCommand("name", "sender")
		w.bindOfflineRecipient(base, self.server)
		gate := gateNoticeWorkers(t, caller)
		writeFixture(t, filepath.Join(gate.dir, "hang"), "")
		sent, diagnostics := gate.command("talk", "offline", "never ready", "--timeout", "1")
		id := sent["requestId"].(string)
		if !strings.Contains(diagnostics, "Timeout notification not confirmed yet (notice worker is still starting); the request is retained") {
			t.Fatalf("diagnostics %q", diagnostics)
		}
		gate.requireGone(gate.workers())
		if log := string(mustRead(t, w.observerLog(id))); !strings.Contains(log, "it gave up") {
			t.Fatalf("observer log %q", log)
		}
		requireSubset(t, w.routingRows()[0], map[string]any{"timeout_state": "not_attempted"})
	})
}
