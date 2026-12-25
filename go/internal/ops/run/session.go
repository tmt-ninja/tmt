package run

import (
	"errors"
	"fmt"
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
	mouseReports = "\x1b[?1000h\x1b[?1002h\x1b[?1003h\x1b[?1006h"
	enterScreen  = "\x1b[?1049h\x1b[?25l" + mouseReports + "\x1b[?1004h\x1b[?2004h\x1b[2J"
	leaveScreen  = "\x1b[?1004l\x1b[?2004l\x1b[?1006l\x1b[?1003l\x1b[?1002l\x1b[?1000l\x1b[?25h\x1b[?1049l"
)

// readInput decodes the terminal's bytes, after those of buffer, into events
// until the read fails or wait ends it. An unfinished sequence or character waits for the next read; a
// byte that starts nothing is dropped.
func readInput(in *os.File, buffer []byte, reads chan<- []tui.Event, report chan<- struct{}, wait func() bool) (rest []byte, unreported chan<- struct{}, ended bool) {
	chunk := make([]byte, 4096)
	for {
		if !wait() {
			return buffer, report, false
		}
		n, err := in.Read(chunk)
		if err != nil {
			return nil, report, true
		}
		buffer = append(buffer, chunk[:n]...)
		var events []tui.Event
		for len(buffer) > 0 {
			// One dismissal can precede either another dismissal or a
			// CSI/SS3 sequence. Leave the latter intact for the decoder.
			if len(buffer) >= 2 && buffer[0] == '\x1b' && buffer[1] == '\x1b' {
				esc := tui.KeyInputEvent(tui.KeyCode{Kind: tui.KeyEsc}, tui.KeyModNone)
				events = append(events, esc)
				buffer = buffer[1:]
				if len(buffer) > 1 && buffer[1] != '[' && buffer[1] != 'O' && buffer[1] != '\x1b' {
					events = append(events, esc)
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
				events = append(events, event)
			}
			buffer = buffer[used:]
		}
		// One read is one batch: the loop may paint it as one frame.
		if len(events) != 0 {
			reads <- events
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
	tty := &boardTTY{}
	defer tty.leave()
	board, status, err := terminalSession(core, launch, tty, streams, trace)
	// A reload keeps the raw mode: in the shell's mode a key typed before the
	// next board is there could end it or arrive as another key. An older board
	// would keep the raw mode for the shell.
	if board == nil || !board.Restarting() || board.RestartsOlder() {
		tty.leave()
	} else {
		// The next board asks for its own keyboard mode.
		streams.Stdout.WriteString(tty.keyboard.disable())
	}
	if board == nil {
		trace.Close(streams.Stderr)
		return status, err
	}
	started := time.Now()
	board.Close()
	trace.Stage("exit.view_state", started, true)
	started = time.Now()
	lost := board.FinishUnread(core)
	trace.Stage("exit.acknowledgments", started, lost == "")
	trace.Close(streams.Stderr)
	// The reload or the jump comes first: it returns only when none is due or
	// it could not start. A read mark that was not written, or a worker whose
	// end is not confirmed, must not stop it.
	restart := board.Restart()
	if restart != nil && board.Restarting() {
		// Keys for a member's terminal are no commands for the shell.
		_ = sys.DropTerminalInput(tty.in)
	}
	if lost != "" {
		tty.leave()
		fmt.Fprintln(streams.Stderr, lost)
	}
	if restart != nil {
		return 1, restart
	}
	if err != nil {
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
	in, out *os.File
	// settings are the terminal's modes from before the board, and before
	// every process that this one was.
	settings string
	raw      bool
	keyboard keyboardMode
}

func (tty *boardTTY) leave() error {
	if !tty.raw {
		return nil
	}
	tty.raw = false
	_, err := tty.out.WriteString(tty.keyboard.disable() + leaveScreen)
	return errors.Join(err, sys.SetTerminalSettings(tty.in, tty.settings))
}

func (tty *boardTTY) suspend() error {
	if err := tty.leave(); err != nil {
		return err
	}
	if err := sys.SuspendSelf(); err != nil {
		return err
	}
	settings, err := sys.TerminalSettings(tty.in)
	if err != nil {
		return err
	}
	tty.settings = settings
	if _, err := term.MakeRaw(int(tty.in.Fd())); err != nil {
		return err
	}
	tty.raw = true
	// The input reader is still live. Restore the negotiated mode without
	// sending another keyboard query into the draft.
	_, err = tty.out.WriteString(enterScreen + tty.keyboard.enable())
	return err
}

func terminalSession(core *ops.Core, launch *ops.BoardLaunch, tty *boardTTY, streams ops.Streams, trace *ops.BoardTrace) (*ops.BoardSession, int, *ops.SquadError) {
	in, out := streams.Stdin, streams.Stdout
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, append(sys.TerminalSignals(), sys.TerminalSuspendSignal())...)
	defer signal.Stop(signals)
	settings := launch.TerminalSettings()
	if settings == "" {
		var err error
		if settings, err = sys.TerminalSettings(in); err != nil {
			return nil, 1, &ops.SquadError{Code: "SQUAD_UI", Message: err.Error()}
		}
	}
	tty.in, tty.out, tty.settings = in, out, settings
	if _, err := term.MakeRaw(int(in.Fd())); err != nil {
		return nil, 1, &ops.SquadError{Code: "SQUAD_UI", Message: err.Error()}
	}
	tty.raw = true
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
	// A Core without the board API would fail every read: stop here with
	// its version and the upgrade instead.
	started = time.Now()
	problem := ops.RequireBoardAPI(core)
	trace.Stage("startup.board_api", started, problem == nil)
	if problem != nil {
		return nil, 1, problem
	}
	started = time.Now()
	board, problem := launch.Configure(core, startProgram)
	trace.Stage("startup.Config::load", started, problem == nil)
	if problem != nil {
		return nil, 1, problem
	}
	board.SetTerminalSettings(settings)
	board.RegisterPane(core)
	gate := &clockGate{}
	clock := startBoardClock(core, board.ClockConfig(), gate)
	reader := core.BoardReader()
	actions, reads, runs := StartLane(core), StartReadLane(reader), StartLane(core)
	status := session(core, board, tty, signals, actions, reads, runs, trace, gate)
	started = time.Now()
	actions.Close()
	reads.Close()
	runs.Close()
	problem = reader.CloseReader()
	trace.Stage("exit.lane", started, problem == nil)
	// The clock's warnings are its report; a failed stop fails the exit
	// (board/mod.rs exit.clock).
	started = time.Now()
	_, clockErr := clock.halt()
	trace.Stage("exit.clock", started, clockErr == nil)
	if problem == nil {
		problem = clockErr
	}
	return board, status, problem
}

func session(core *ops.Core, board *ops.BoardSession, tty *boardTTY, signals <-chan os.Signal, actions, reads, runs *Lane, trace *ops.BoardTrace, gate *clockGate) int {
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
	input := &inputReader{in: in, events: make(chan []tui.Event, 64), report: report}
	if input.start() != nil {
		return 1
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	actions.Submit(board.StartJobs()...)
	reload := func() {
		if job, ok := trace.Reload(board); ok {
			reads.Submit(job)
		}
	}
	reload()
	terminal := terminalWorker{executable: core.Executable()}
	defer terminal.stop()
	var loop *boardLoop
	write := func(frame *tui.Buffer) error {
		if board.PerformanceVisible() {
			board.PaintPerformance(frame, loop.meter.sample(time.Now()))
		}
		if text := output.paint(board, frame); text != "" {
			return loop.meter.write(out, beginFrame+text+endFrame, time.Now)
		}
		return nil
	}
	loop = &boardLoop{
		board:   board,
		input:   input.events,
		ticks:   ticker.C,
		signals: signals,
		report:  report,
		events:  [4]<-chan ops.BoardEvent{actions.Events(), terminal.events, reads.Events(), runs.Events()},
		size: func() (int, int, error) {
			return term.GetSize(int(out.Fd()))
		},
		frame: func(width, height uint16) error {
			var started time.Time
			if loop.meter.enabled {
				started = time.Now()
			}
			frame := board.Draw(width, height)
			if loop.meter.enabled {
				loop.meter.ready(started, time.Now())
			}
			terminal.sync(board.SyncTerminal())
			// sync starts a new worker, with a new channel, for each framed
			// terminal: the loop listens to the current one.
			loop.events[1] = terminal.events
			if err := write(frame); err != nil {
				return err
			}
			trace.Drawn(board)
			gate.drawn(board.Fresh(), board.RunsClock())
			// The timing trace shows when the Core clock child started
			// against the board's keys and frames.
			if started, ok := gate.takeSpawned(); ok {
				trace.Stage("clock.feed", started, true)
			}
			return nil
		},
		hoverFrame: func(width, height uint16) error {
			return write(board.DrawHover(width, height))
		},
		spin: func(now uint64) (bool, error) {
			u, ok := board.SpinnerUpdate(output.previous, now)
			if !ok {
				return false, nil
			}
			if text := output.spinner(u); text != "" {
				return true, loop.meter.write(out, beginFrame+text+endFrame, time.Now)
			}
			return true, nil
		},
		pulse: write,
		apply: func(event tui.Event) {
			if !isPointerMove(event) {
				gate.typed(time.Now())
			}
			trace.Input(board, event)
			loop.meter.enabled = board.PerformanceEnabled()
		},
		submitReads:   reads.Submit,
		submitActions: actions.Submit,
		submitRuns:    runs.Submit,
		reload:        reload,
		requestMouse: func() error {
			_, err := out.WriteString(mouseReports)
			return err
		},
		keyboard: func() error {
			keyboard.enhanced = true
			_, err := out.WriteString(keyboard.enable())
			return err
		},
		suspend:    tty.suspend,
		readOn:     input.start,
		invalidate: func() { output.previous = nil },
	}
	// A reload leaves what is typed from now on to the next process.
	board.HoldInput(func() bool {
		kept, quiet := input.hold()
		loop.pending = append(loop.pending, kept...)
		return quiet && len(loop.pending) == 0
	})
	status := loop.run()
	trace.Loop(loop.draws, loop.pulses, loop.causes, loop.laneAt)
	return status
}

// Main is tmt-ops with its concurrent owners.
func Main(argv []string, streams ops.Streams) int {
	if len(argv) > 1 && argv[1] == "__tmt-hooks" {
		return hook(argv[2:], streams.Stdin, streams.Stdout, streams.Stderr)
	}
	return ops.Main(argv, streams, Clock, UI)
}
