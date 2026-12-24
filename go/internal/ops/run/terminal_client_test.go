package run

import (
	"context"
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
		left <- serveClient(ctx, []string{"/bin/sh", "-c", "stty -echo; echo ready; read word; echo got-$word; sleep 60"}, link,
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
