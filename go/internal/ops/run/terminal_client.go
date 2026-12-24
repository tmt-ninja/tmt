package run

import (
	"context"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ops"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const (
	// clientCols and clientRows are the terminal until the frame has drawn its room.
	clientCols, clientRows = 80, 24
	// clientEnds is how long a client whose terminal closed may take to leave
	// and to end what it opened in tmux.
	clientEnds = 5 * time.Second
	// clientSays is more than Core writes before tmux draws.
	clientSays = 16 << 10
)

// serveClient runs argv on a private terminal and shows it. The
// command only shows a pane, so its end never ends what runs there. The answer
// is why the command refused, or nothing.
func serveClient(ctx context.Context, argv []string, link *ops.TerminalLink, deliver func(ops.BoardEvent) bool) string {
	const refused = "The member's terminal could not be opened here."
	master, slave, err := sys.OpenPTY(clientCols, clientRows)
	if err != nil {
		return refused
	}
	defer master.Close()
	command := exec.Command(argv[0], argv[1:]...)
	command.Env = append(slices.DeleteFunc(os.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return name == "TMUX" || name == "TMUX_PANE" || name == "TERM"
	}), "TERM=xterm-256color")
	sys.CommandOnPTY(command, slave)
	err = command.Start()
	_ = slave.Close()
	if err != nil {
		return refused
	}
	// Before anything takes the writes: the frame's size may wait there already.
	link.Snapshot(ptyprotocol.Size{Cols: clientCols, Rows: clientRows}, nil)
	left := make(chan error, 1)
	go func() { left <- command.Wait() }()
	// Closing the terminal hangs up the client.
	hangUp := context.AfterFunc(ctx, func() { _ = master.Close() })
	defer hangUp()

	writer, finish := context.WithCancel(ctx)
	defer finish()
	go func() {
		for {
			select {
			case <-writer.Done():
				return
			case msg := <-link.Writes():
				switch msg.Tag {
				case ptyprotocol.ClientResize:
					if sys.ResizePTY(master, msg.Size.Cols, msg.Size.Rows) == nil {
						link.Resized(msg.Size)
					}
				case ptyprotocol.ClientInput:
					if _, err := master.Write(msg.Data); err != nil {
						return
					}
				}
			}
		}
	}()

	var said strings.Builder
	chunk, tmux, asked := make([]byte, ptyprotocol.MaxOutput), false, false
	for {
		n, err := master.Read(chunk)
		if event, ok := func() (ops.BoardEvent, bool) {
			if tmux {
				link.Output(chunk[:n])
				return link.Show(), true
			}
			// Core's own words are said by the frame, never drawn as the member's.
			said.Write(chunk[:n])
			text := said.String()
			if at := clientDraws.FindStringIndex(text); at != nil || len(text) > clientSays {
				if tmux = true; at != nil {
					text = text[at[0]:]
				}
				link.Output([]byte(text))
				return link.Show(), true
			}
			if !asked && strings.HasSuffix(text, ptyprotocol.ActivateQuestion) {
				asked = true
				return link.Asks(), true
			}
			return ops.BoardEvent{}, false
		}(); n > 0 && ok && !deliver(event) {
			break
		}
		if err != nil {
			break
		}
	}
	_ = master.Close()
	leave := func() error {
		select {
		case err := <-left:
			return err
		case <-time.After(clientEnds):
			_ = command.Process.Kill()
			return <-left
		}
	}
	if ctx.Err() != nil {
		// The board goes on at once; the client takes its leave alone.
		go func() { _ = leave() }()
		return ""
	}
	if err = leave(); err == nil {
		return ""
	}
	if text := refusalOf(said.String()); text != "" {
		return text
	}
	return refused
}

// clientDraws is the first terminal control of tmux. Core only styles its words.
var clientDraws = regexp.MustCompile(`\x1b(?:[^\[]|\[[0-9;]*[^0-9;m])`)

var clientStyle = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// refusalOf is Core's reason and the command it names, from its `error:` and
// `hint:` lines. tmux writes neither.
func refusalOf(shown string) string {
	var said []string
	for line := range strings.Lines(clientStyle.ReplaceAllString(shown, "")) {
		line = strings.TrimSpace(line)
		if text, ok := strings.CutPrefix(line, "error: "); ok && len(said) == 0 {
			said = append(said, strings.TrimSuffix(text, ".")+".")
		} else if text, ok := strings.CutPrefix(line, "hint: "); ok && len(said) == 1 {
			said = append(said, text)
		}
	}
	return strings.Join(said, " ")
}
