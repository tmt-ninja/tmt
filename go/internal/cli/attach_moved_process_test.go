//go:build darwin || linux

package cli

import (
	"context"
	"io"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// heldStore gives back what its first read found only when the test says so.
type heldStore struct {
	ports.Store
	once       sync.Once
	read, goOn chan struct{}
}

func (s *heldStore) Read(ctx context.Context, fn func(ports.StoreTx) error) error {
	err := s.Store.Read(ctx, fn)
	s.once.Do(func() {
		close(s.read)
		select {
		case <-s.goOn:
		case <-ctx.Done():
		}
	})
	return err
}

// The viewer of an ended member looks where the member is, and only then does
// the member move away and its terminal close (#9361).
func movesWhileTheViewerLooks(t *testing.T, w *restartWorld) {
	first := w.startBuiltIn("worker")
	inner, err := storage.Open(w.ctx, w.root)
	if err != nil {
		t.Fatal(err)
	}
	defer inner.Close()
	store := &heldStore{Store: inner, read: make(chan struct{}), goOn: make(chan struct{})}
	entry, failure := application{store: inner}.attachTarget(w.ctx, w.root, "worker", nil)
	if failure != nil {
		t.Fatal(failure.Message)
	}
	// The viewer runs in the test itself, in a pane that nobody else reads.
	pane := strings.TrimSpace(w.server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "sleep 600"))
	defer w.server.Run("kill-pane", "-t", pane)
	terminal, err := os.OpenFile(strings.TrimSpace(w.server.Run("display-message", "-p", "-t", pane, "#{pane_tty}")), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer terminal.Close()
	left := make(chan struct{})
	go func() {
		defer close(left)
		app := application{store: store, stdin: terminal, caller: callerSelector{lookup: os.LookupEnv}}
		app.attachEntry(w.ctx, w.root, entry, false, terminal, terminal, io.Discard)
	}()
	w.answers(first, "one")
	w.shows(pane, "one")

	w.say(first, "/quit")
	w.until("the viewer looked", func() bool {
		select {
		case <-store.read:
			return true
		default:
			return false
		}
	})
	second := w.terminal()
	w.say(second, w.tmt+" resume --move worker")
	w.idle("worker", "claude", second)
	w.until("the old terminal closed", func() bool { supervisor, _, _ := w.builtInProcesses(); return supervisor == "" })
	close(store.goOn)
	<-left
	w.shows(pane, "worker is now in tmux pane "+second+". Go to it with: ")
	if text := w.screen(pane); strings.Contains(text, "resume with") {
		t.Fatalf("the viewer offers a second start:\n%s", text)
	}
}
