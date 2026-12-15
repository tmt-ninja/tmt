package run

import (
	"errors"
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
	beginFrame   = "\x1b[?2026h"
	endFrame     = "\x1b[?2026l"
	mouseReports = "\x1b[?1000h\x1b[?1002h\x1b[?1006h"
	enterScreen  = "\x1b[?1049h\x1b[?25l" + mouseReports + "\x1b[?2004h\x1b[2J"
	leaveScreen  = "\x1b[?2004l\x1b[?1006l\x1b[?1002l\x1b[?1000l\x1b[?25h\x1b[?1049l"
)

// readInput decodes the terminal's bytes into events until the read
// fails. An unfinished sequence or character waits for the next read; a
// byte that starts nothing is dropped.
func readInput(in *os.File, events chan<- tui.Event, report chan<- struct{}) {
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
			if !ok && buffer[0] == 0x1b && used >= 3 {
				raw := string(buffer[:used])
				if report != nil && strings.HasPrefix(raw, "\x1b[?") {
					switch raw[len(raw)-1] {
					case 'u':
						report <- struct{}{}
						report = nil
					case 'c':
						report = nil
					}
				}
				event, ok = keyboardInput(raw)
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
	unreadErr := board.FinishUnread(core)
	trace.Stage("exit.acknowledgments", started, unreadErr == nil)
	trace.Close(streams.Stderr)
	if err != nil {
		return 1, err
	}
	if unreadErr != nil {
		return 1, unreadErr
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

type boardTTY struct {
	in, out  *os.File
	state    *term.State
	keyboard keyboardMode
}

func (tty *boardTTY) leave() error {
	if tty.state == nil {
		return nil
	}
	state := tty.state
	tty.state = nil
	_, err := tty.out.WriteString(tty.keyboard.disable() + leaveScreen)
	return errors.Join(err, term.Restore(int(tty.in.Fd()), state))
}

func (tty *boardTTY) suspend() error {
	if err := tty.leave(); err != nil {
		return err
	}
	if err := sys.SuspendSelf(); err != nil {
		return err
	}
	state, err := term.MakeRaw(int(tty.in.Fd()))
	if err != nil {
		return err
	}
	tty.state = state
	// The input reader is still live. Restore the negotiated mode without
	// sending another keyboard query into the draft.
	_, err = tty.out.WriteString(enterScreen + tty.keyboard.enable())
	return err
}

func terminalSession(core *ops.Core, launch *ops.BoardLaunch, streams ops.Streams, trace *ops.BoardTrace) (*ops.BoardSession, int, *ops.SquadError) {
	in, out := streams.Stdin, streams.Stdout
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, append(sys.TerminalSignals(), sys.TerminalSuspendSignal())...)
	defer signal.Stop(signals)
	state, err := term.MakeRaw(int(in.Fd()))
	if err != nil {
		return nil, 1, &ops.SquadError{Code: "SQUAD_UI", Message: err.Error()}
	}
	tty := &boardTTY{in: in, out: out, state: state}
	defer tty.leave()
	started := time.Now()
	w, h, err := term.GetSize(int(out.Fd()))
	if err == nil {
		var opening strings.Builder
		opening.WriteString(enterScreen)
		if os.Getenv("TMUX") == "" {
			opening.WriteString("\x1b[?u\x1b[c")
		}
		opening.WriteString(beginFrame)
		frame := launch.Opening(uint16(w), uint16(h))
		tui.WriteUpdates(&opening, tui.Diff(nil, frame))
		opening.WriteString(endFrame)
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
	board.RegisterPane(core)
	reader := core.BoardReader()
	actions, reads, runs := StartLane(core), StartLane(reader), StartLane(core)
	status := session(board, tty, signals, actions, reads, runs, trace)
	started = time.Now()
	actions.Close()
	reads.Close()
	runs.Close()
	problem = reader.CloseReader()
	trace.Stage("exit.lane", started, problem == nil)
	return board, status, problem
}

func session(board *ops.BoardSession, tty *boardTTY, signals <-chan os.Signal, actions, reads, runs *Lane, trace *ops.BoardTrace) int {
	in, out, keyboard := tty.in, tty.out, &tty.keyboard
	shift, links := ops.BoardTerminalFeatures()
	output := boardOutput{hyperlinks: links}
	var report chan struct{}
	if os.Getenv("TMUX") == "" {
		report = make(chan struct{}, 1)
	} else if shift {
		keyboard.tmuxShift = true
		if _, err := out.WriteString(keyboard.enable()); err != nil {
			return 1
		}
		board.SetKeyboardEnhanced(true)
	}
	// The reader stays in Read until the process exits; it only sends.
	input := make(chan tui.Event, 64)
	go readInput(in, input, report)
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
	var terminal terminalWorker
	defer terminal.stop()
	overlay := board.OverlayOpen()
	renewMouse := false
	var animate <-chan time.Time
	paint := func(frame *tui.Buffer) error {
		animate = nil
		if delay := board.AnimationDelay(); delay > 0 {
			animate = time.After(delay)
		}
		if text := output.paint(board, frame); text != "" {
			_, err := out.WriteString(beginFrame + text + endFrame)
			return err
		}
		return nil
	}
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
			if paint(frame) != nil {
				return 1
			}
			trace.Drawn(board)
			// The painted frame decides the selected conversation's read.
			reads.Submit(board.ReadJobs()...)
		}
	waitEvent:
		select {
		case <-animate:
			if frame := board.Animate(uint64(time.Now().UnixMilli())); frame != nil {
				if paint(frame) != nil {
					return 1
				}
			} else {
				animate = nil
			}
			goto waitEvent
		case <-report:
			keyboard.enhanced = true
			if _, err := out.WriteString(keyboard.enable()); err != nil {
				return 1
			}
			board.SetKeyboardEnhanced(true)
			report = nil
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
			if signal == sys.TerminalSuspendSignal() {
				if err := tty.suspend(); err != nil {
					return 1
				}
			} else if !sys.IsTerminalResize(signal) {
				return 128 + sys.TerminalSignalNumber(signal)
			}
			output.previous = nil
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
