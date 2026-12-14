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
	mouseReports = "\x1b[?1000h\x1b[?1002h\x1b[?1006h"
	enterScreen  = "\x1b[?1049h\x1b[?25l" + mouseReports + "\x1b[?2004h\x1b[2J"
	leaveScreen  = "\x1b[?2004l\x1b[?1006l\x1b[?1002l\x1b[?1000l\x1b[?25h\x1b[?1049l"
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
			// One dismissal can precede either another dismissal or a
			// CSI/SS3 sequence. Leave the latter intact for the decoder.
			if len(buffer) >= 2 && buffer[0] == '\x1b' && buffer[1] == '\x1b' {
				esc := tui.KeyInputEvent(tui.KeyCode{Kind: tui.KeyEsc}, tui.KeyModNone)
				events <- esc
				buffer = buffer[1:]
				if len(buffer) > 1 && buffer[1] != '[' && buffer[1] != 'O' && buffer[1] != '\x1b' {
					events <- esc
					buffer = buffer[1:]
				}
				continue
			}
			event, used, ok := tui.DecodeInputEvent(buffer)
			if !ok && (used == 0 || !utf8.FullRune(buffer)) {
				break
			}
			if ok {
				// Raw tmux sends Ctrl-J as LF, Enter as CR and Alt-Enter
				// as ESC CR. Keep them distinct before dispatch. A paste
				// is a single event whose line endings stay untouched.
				switch {
				case buffer[0] == '\n':
					event = tui.KeyInputEvent(tui.CharKey('j'), tui.KeyModControl)
				case event.Kind == tui.EventKey && event.Key.Modifiers == tui.KeyModAlt && event.Key.Code == tui.CharKey('\r'):
					event.Key.Code = tui.KeyCode{Kind: tui.KeyEnter}
				}
				events <- event
			}
			buffer = buffer[used:]
		}
	}
}

// UI is the interactive board on the process terminal. The view is
// written once more after the lanes joined and the terminal is restored.
func UI(core *ops.Core, options ops.BoardOptions, streams ops.Streams) (int, *ops.SquadError) {
	trace := ops.OpenBoardTrace()

	scopeStart := time.Now()
	launch, err := ops.AdmitBoard(core, options)
	trace.Stage("startup.launch_scope", scopeStart, err == nil)
	if err != nil {
		trace.Close(streams.Stderr)
		return 1, err
	}
	board, status, err := terminalSession(core, launch, streams, trace)
	if board == nil {
		trace.Close(streams.Stderr)
		return status, err
	}
	started := time.Now()
	board.Close()
	trace.Stage("exit.view_state", started, true)
	started = time.Now()
	err = board.FinishUnread(core)
	trace.Stage("exit.acknowledgments", started, err == nil)
	trace.Close(streams.Stderr)
	if err != nil {
		return 1, err
	}
	if err := board.Restart(); err != nil {
		return 1, err
	}
	return status, nil
}

func startProgram(argv []string) error {
	child, err := ops.StartDetached(argv)
	if err != nil {
		return err
	}
	go child.Wait()
	return nil
}

func terminalSession(core *ops.Core, launch *ops.BoardLaunch, streams ops.Streams, trace *ops.BoardTrace) (*ops.BoardSession, int, *ops.SquadError) {
	in, out := streams.Stdin, streams.Stdout
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, sys.TerminalSignals()...)
	defer signal.Stop(signals)
	state, err := term.MakeRaw(int(in.Fd()))
	if err != nil {
		return nil, 1, &ops.SquadError{Code: "SQUAD_UI", Message: err.Error()}
	}
	defer func() {
		_, _ = out.WriteString(leaveScreen)
		_ = term.Restore(int(in.Fd()), state)
	}()
	started := time.Now()
	w, h, err := term.GetSize(int(out.Fd()))
	if err == nil {
		var opening strings.Builder
		opening.WriteString(enterScreen)
		frame := launch.Opening(uint16(w), uint16(h))
		tui.WriteUpdates(&opening, tui.Diff(nil, frame))
		_, err = out.WriteString(opening.String())
	}
	trace.Stage("startup.placeholder", started, err == nil)
	if err != nil {
		return nil, 1, &ops.SquadError{Code: "SQUAD_UI", Message: err.Error()}
	}
	started = time.Now()
	board, problem := launch.Configure(core, startProgram)
	trace.Stage("startup.Config::load", started, problem == nil)
	if problem != nil {
		return nil, 1, problem
	}
	actions, reads, runs := StartLane(core), StartLane(core), StartLane(core)
	status := session(board, in, out, signals, actions, reads, runs, trace)
	started = time.Now()
	actions.Close()
	reads.Close()
	runs.Close()
	trace.Stage("exit.lane", started, true)
	return board, status, nil
}

func session(board *ops.BoardSession, in, out *os.File, signals <-chan os.Signal, actions, reads, runs *Lane, trace *ops.BoardTrace) int {
	// The reader stays in Read until the process exits; it only sends.
	input := make(chan tui.Event, 64)
	go readInput(in, input)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	actions.Submit(board.StartJobs()...)
	reload := func() {
		if job, ok := trace.Reload(board); ok {
			reads.Submit(job)
		}
	}
	reload()
	refreshed, lastInput := time.Now(), time.Now()
	var previous *tui.Buffer
	var terminal terminalWorker
	defer terminal.stop()
	overlay := board.OverlayOpen()
	renewMouse := false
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
		// Multiplexers can drop the request without notifying the board.
		if renewMouse || overlay && !board.OverlayOpen() {
			if _, err := out.WriteString(mouseReports); err != nil {
				return 1
			}
			renewMouse = false
		}
		overlay = board.OverlayOpen()
		width, height, err := term.GetSize(int(out.Fd()))
		if err == nil && width > 0 && height > 0 {
			frame := board.Draw(uint16(min(width, 0xffff)), uint16(min(height, 0xffff)))
			terminal.sync(board.SyncTerminal())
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
			trace.Drawn(board)
			// The painted frame decides the selected conversation's read.
			reads.Submit(board.ReadJobs()...)
		}
		select {
		case event, ok := <-input:
			if !ok {
				return 0
			}
			lastInput = time.Now()
			renewMouse = event.Kind == tui.EventFocusGained
			trace.Input(board, event)
		case event := <-actions.Events():
			board.Apply(event)
		case event := <-terminal.events:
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
			renewMouse = true
		case <-ticker.C:
			if every := board.Refresh(); every != nil && time.Since(refreshed) >= *every {
				refreshed = time.Now()
				renewMouse = true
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
