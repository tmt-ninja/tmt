package run

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ops"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

func clientLink(t *testing.T, script string) (string, *ops.TerminalLink, context.CancelFunc) {
	t.Helper()
	link := ops.NewTerminalLink(8)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	shown := make(chan string, 1)
	go func() {
		shown <- serveClient(ctx, []string{"/bin/sh", "-c", script}, link, func(ops.BoardEvent) bool { return ctx.Err() == nil })
	}()
	return waitText(t, shown), link, cancel
}

func waitText(t *testing.T, from <-chan string) string {
	t.Helper()
	select {
	case text := <-from:
		return text
	case <-time.After(10 * time.Second):
		t.Fatal("the client did not leave")
		return ""
	}
}

func TestClientSaysWhyCoreRefused(t *testing.T) {
	if got, _, _ := clientLink(t, `printf '\033[31merror:\033[0m worker runs elsewhere\nhint: Go to it with: tmt focus -- worker\n'; exit 1`); got != "worker runs elsewhere. Go to it with: tmt focus -- worker" {
		t.Fatalf("refusal %q", got)
	}
	if got, _, _ := clientLink(t, "exit 0"); got != "" {
		t.Fatalf("a client that left says %q", got)
	}
}

func TestClientHasItsOwnTerminalOutsideTmux(t *testing.T) {
	t.Setenv("TMUX", "/nonexistent/host,1,0")
	t.Setenv("TMUX_PANE", "%1")
	if got, _, _ := clientLink(t, `test -t 0 && test -z "$TMUX$TMUX_PANE" || { echo 'error: inherited'; exit 1; }`); got != "" {
		t.Fatal(got)
	}
}

func TestClientTakesInputAndLeavesWithTheFrame(t *testing.T) {
	link := ops.NewTerminalLink(8)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	seen, left := make(chan struct{}, 64), make(chan string, 1)
	go func() {
		left <- serveClient(ctx, []string{"/bin/sh", "-c", "stty -echo; printf '\\033[?1hready\\n'; read word; echo got-$word; sleep 60"}, link,
			func(ops.BoardEvent) bool { seen <- struct{}{}; return ctx.Err() == nil })
	}()
	has := func(text string) {
		t.Helper()
		for end := time.After(10 * time.Second); ; {
			for number := range 24 {
				cells, _ := link.Line(number)
				var line strings.Builder
				for _, cell := range cells {
					line.WriteString(cell.Text)
				}
				if strings.Contains(line.String(), text) {
					return
				}
			}
			select {
			case <-seen:
			case <-end:
				t.Fatalf("%q never shown", text)
			}
		}
	}
	has("ready")
	link.Resize(ptyprotocol.Size{Cols: 100, Rows: 30})
	link.Input([]byte("word\n"))
	has("got-word")
	cancel()
	if text := waitText(t, left); text != "" {
		t.Fatalf("closing the frame says %q", text)
	}
}

// The board draws the frame, and so sends its size, before the client starts.
func TestClientTakesASizeThatWaitsForIt(t *testing.T) {
	// Often enough for the writes to be taken at any moment of the start.
	for range 100 {
		link := ops.NewTerminalLink(8)
		link.Resize(ptyprotocol.Size{Cols: 100, Rows: 30})
		shown := make(chan string, 1)
		go func() {
			shown <- serveClient(t.Context(), []string{"/bin/sh", "-c",
				`until test "$(stty size)" = "30 100"; do sleep 0.01; done`}, link, func(ops.BoardEvent) bool { return true })
		}()
		if text := waitText(t, shown); text != "" {
			t.Fatalf("the client says %q", text)
		}
		if _, there := link.Line(29); !there {
			t.Fatal("the screen has not the size of the frame")
		}
	}
}

func TestClientAsksBeforeItDraws(t *testing.T) {
	link := ops.NewTerminalLink(8)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	seen, left := make(chan struct{}, 64), make(chan string, 1)
	script := "stty -echo; printf 'worker is not the active pane\\n" + ptyprotocol.ActivateQuestion + "'; read word; printf '\\033[?1h'; echo said-$word; read end"
	go func() {
		left <- serveClient(ctx, []string{"/bin/sh", "-c", script}, link, func(ops.BoardEvent) bool { seen <- struct{}{}; return true })
	}()
	next := func() {
		t.Helper()
		select {
		case <-seen:
		case <-time.After(10 * time.Second):
			t.Fatal("nothing was shown")
		}
	}
	line := func() string {
		cells, _ := link.Line(0)
		var text strings.Builder
		for _, cell := range cells {
			text.WriteString(cell.Text)
		}
		return strings.TrimSpace(text.String())
	}
	next()
	if text := line(); text != "" {
		t.Fatalf("the question is drawn as the member's screen: %q", text)
	}
	link.Input([]byte(ptyprotocol.ActivateYes))
	for range 8 {
		if next(); line() == "said-y" {
			link.Input([]byte("\n"))
			waitText(t, left)
			return
		}
	}
	t.Fatalf("after the answer the screen says %q", line())
}

// A client that takes its time to leave does not hold the board.
func TestClosingTheFrameDoesNotWaitForTheClient(t *testing.T) {
	link := ops.NewTerminalLink(8)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	seen, left := make(chan struct{}, 64), make(chan string, 1)
	gone := filepath.Join(t.TempDir(), "gone")
	script := "trap '' HUP; printf '\\033[?1h'; read end; sleep 2; : > '" + gone + "'"
	go func() {
		left <- serveClient(ctx, []string{"/bin/sh", "-c", script}, link, func(ops.BoardEvent) bool { seen <- struct{}{}; return true })
	}()
	select {
	case <-seen:
	case <-time.After(10 * time.Second):
		t.Fatal("the client never drew")
	}
	cancel()
	waitText(t, left)
	if _, err := os.Stat(gone); err == nil {
		t.Fatal("the frame waited for the client")
	}
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(gone); err == nil {
			return
		} else if time.Now().After(end) {
			t.Fatal("the client never left")
		}
	}
}
