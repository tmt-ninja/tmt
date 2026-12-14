package run

import (
	"os"
	"os/signal"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/term"

	"github.com/tmt-ninja/tmt/go/internal/ops"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The board's session (board/mod.rs run and session): the terminal in raw
// mode on the alternate screen with mouse and paste reporting, one input
// reader, the action lane, a read lane for reloads, and the loop that
// draws only changed cells.

const (
	enterScreen = "\x1b[?1049h\x1b[?25l\x1b[?1000h\x1b[?1002h\x1b[?1006h\x1b[?2004h\x1b[2J"
	leaveScreen = "\x1b[?2004l\x1b[?1006l\x1b[?1002l\x1b[?1000l\x1b[?25h\x1b[?1049l"
)

// readInput decodes the terminal's bytes into events until the read
// fails. An unfinished sequence or character waits for the next read; a
// byte that starts nothing is dropped.
func readInput(in *os.File, events chan<- tui.Event) {
	defer close(events)
	var buffer []byte
	chunk := make([]byte, 4096)
	for {
		n, err := in.Read(chunk)
		if err != nil {
			return
		}
		buffer = append(buffer, chunk[:n]...)
		for len(buffer) > 0 {
			event, used, ok := tui.DecodeInputEvent(buffer)
			if !ok && (used == 0 || !utf8.FullRune(buffer)) {
				break
			}
			if ok {
				events <- event
			}
			buffer = buffer[used:]
		}
	}
}

// UI is the interactive board on the process terminal. The view is
// written once more after the lanes joined and the terminal is restored.
func UI(core *ops.Core, board *ops.BoardSession, streams ops.Streams) int {
	in, out := streams.Stdin, streams.Stdout
	state, err := term.MakeRaw(int(in.Fd()))
	if err != nil {
		_, _ = streams.Stderr.WriteString("tmt ops ui: " + err.Error() + "\n")
		return 1
	}
	_, _ = out.WriteString(enterScreen)
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, sys.TerminalSignals()...)
	actions, reads, runs := StartLane(core), StartLane(core), StartLane(core)
	status := session(board, in, out, signals, actions, reads, runs)
	signal.Stop(signals)
	actions.Close()
	reads.Close()
	runs.Close()
	_, _ = out.WriteString(leaveScreen)
	_ = term.Restore(int(in.Fd()), state)
	board.Close()
	return status
}

func session(board *ops.BoardSession, in, out *os.File, signals <-chan os.Signal, actions, reads, runs *Lane) int {
	// The reader stays in Read until the process exits; it only sends.
	input := make(chan tui.Event, 64)
	go readInput(in, input)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	actions.Submit(board.StartJobs()...)
	reload := func() {
		if job, ok := board.Reload(); ok {
			reads.Submit(job)
		}
	}
	reload()
	refreshed, lastInput := time.Now(), time.Now()
	var previous *tui.Buffer
	for {
		actions.Submit(board.TakeJobs()...)
		runs.Submit(board.RunJobs()...)
		if board.WantsReload() {
			refreshed = time.Now()
			reload()
		}
		if job, ok := board.ViewJob(time.Now()); ok {
			actions.Submit(job)
		}
		if board.Quit() {
			return 0
		}
		// A due reload ends the session; the caller restores the terminal
		// and runs the board again in this process.
		if board.ReloadDue(time.Now(), lastInput) {
			return 0
		}
		width, height, err := term.GetSize(int(out.Fd()))
		if err == nil && width > 0 && height > 0 {
			frame := board.Draw(uint16(min(width, 0xffff)), uint16(min(height, 0xffff)))
			var text strings.Builder
			if previous == nil || previous.Area != frame.Area {
				text.WriteString("\x1b[2J")
				previous = nil
			}
			if updates := tui.Diff(previous, frame); len(updates) > 0 {
				tui.WriteUpdates(&text, updates)
			}
			if text.Len() > 0 {
				if _, err := out.WriteString(text.String()); err != nil {
					return 1
				}
			}
			previous = frame
			// The painted frame decides the selected conversation's read.
			reads.Submit(board.ReadJobs()...)
		}
		select {
		case event, ok := <-input:
			if !ok {
				return 0
			}
			lastInput = time.Now()
			board.Input(event)
		case event := <-actions.Events():
			board.Apply(event)
		case event := <-reads.Events():
			board.Apply(event)
		case event := <-runs.Events():
			board.Apply(event)
		case signal := <-signals:
			if !sys.IsTerminalResize(signal) {
				return 0
			}
			previous = nil
		case <-ticker.C:
			if every := board.Refresh(); every != nil && time.Since(refreshed) >= *every {
				refreshed = time.Now()
				reload()
			}
		}
	}
}

// Main is tmt-ops with its concurrent owners.
func Main(argv []string, streams ops.Streams) int {
	if len(argv) > 1 && argv[1] == "__tmt-hooks" {
		return hook(argv[2:], streams.Stdin, streams.Stdout, streams.Stderr)
	}
	return ops.Main(argv, streams, Clock, UI)
}
