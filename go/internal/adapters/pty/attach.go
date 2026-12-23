//go:build darwin || linux

package pty

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"sync/atomic"
	"time"

	"golang.org/x/term"

	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

var ErrTerminalRestore = errors.New("terminal restoration failed")

type AttachKind uint8

const (
	AttachDetached AttachKind = iota
	AttachExited
	AttachEvicted
	AttachSignal
	// AttachPaused is a program that job control stopped during attachment.
	AttachPaused
)

type AttachEnd struct {
	Kind     AttachKind
	Exit     ptyprotocol.Exit
	Eviction ptyprotocol.Eviction
	Signal   int
}

func (e AttachEnd) ExitStatus() int {
	switch e.Kind {
	case AttachExited:
		if e.Exit.Kind == ptyprotocol.ExitSignal {
			return min(255, max(0, 128+int(e.Exit.Value)))
		}
		return min(255, max(0, int(e.Exit.Value)))
	case AttachEvicted:
		if e.Eviction == ptyprotocol.EvictionTooSlow {
			return 1
		}
	case AttachSignal:
		return min(255, max(0, 128+e.Signal))
	}
	return 0
}

// Attach takes over this authenticated connection once. The member remains
// running on detach, client eviction or invocation cancellation.
func (c *TerminalConnection) Attach(ctx context.Context, input, output *os.File, detachOthers bool) (AttachEnd, error) {
	return c.AttachWithResizeNotice(ctx, input, output, detachOthers, nil)
}

// AttachResizeNotice reports a clamp of the outer terminal's physical size.
// Raw tells the presenter whether output needs explicit carriage returns.
type AttachResizeNotice struct {
	Size ptyprotocol.Size
	Raw  bool
}

// AttachWithResizeNotice reports local clamps before entering raw mode and
// when the physical dimensions change during attachment.
func (c *TerminalConnection) AttachWithResizeNotice(ctx context.Context, input, output *os.File, detachOthers bool,
	notice func(AttachResizeNotice) error,
) (end AttachEnd, returned error) {
	if c.socket == nil || input == nil || output == nil || !sys.StdioIsTerminal(input) || !sys.StdioIsTerminal(output) {
		return AttachEnd{}, errors.New("attachment requires a verified connection and an interactive terminal")
	}
	defer c.Close()
	signals, err := startAttachSignals(ctx)
	if err != nil {
		return AttachEnd{}, err
	}
	defer signals.close()
	dimensions := attachDimensions{notice: notice}
	size, err := dimensions.read(output, false)
	if err != nil {
		return AttachEnd{}, err
	}
	var state *term.State
	if err := withTerminal(input, func(fd int) error {
		var err error
		state, err = term.MakeRaw(fd)
		return err
	}); err != nil {
		return AttachEnd{}, err
	}
	defer func() {
		if err := withTerminal(input, func(fd int) error { return term.Restore(fd, state) }); err != nil {
			returned = errors.Join(returned, ErrTerminalRestore, err)
		}
	}()
	return withAttachScreen(output, size.Rows, func() (AttachEnd, error) {
		return c.relay(ctx, input, output, signals, detachOthers, func() (ptyprotocol.Size, error) {
			return dimensions.read(output, true)
		})
	})
}

// withAttachScreen shows the member on the outer terminal's normal screen, so
// that terminal's own scrolling, search and selection work on its output.
func withAttachScreen(output io.Writer, rows uint16, relay func() (AttachEnd, error)) (end AttachEnd, returned error) {
	// A partial enter may have changed the terminal. Schedule restoration
	// before writing it, and try leaving even if an input-mode reset fails.
	defer func() {
		// The member's last screen stays, and the shell goes on below it.
		const displayModes = "\x1b[?1049l\x1b[0m\x1b[r\x1b[?6l\x1b[?7h\x1b[?25h\x1b[9999;1H\r\n"
		inputErr := fullWrite(output, []byte(resetInputModes))
		displayErr := fullWrite(output, []byte(displayModes))
		returned = errors.Join(returned, inputErr, displayErr)
	}()
	if err := fullWrite(output, enterScreen(rows)); err != nil {
		return AttachEnd{}, err
	}
	return relay()
}

func (c *TerminalConnection) relay(ctx context.Context, input, output *os.File, signals *attachSignals, detachOthers bool,
	localSize func() (ptyprotocol.Size, error),
) (AttachEnd, error) {
	local, err := localSize()
	if err != nil {
		return AttachEnd{}, err
	}
	if err := c.attachSend(ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientResize, Size: local}); err != nil {
		return AttachEnd{}, err
	}
	if detachOthers {
		if err := c.attachSend(ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientTakeSole}); err != nil {
			return AttachEnd{}, err
		}
	}
	if err := c.attachSend(ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientSnapshot}); err != nil {
		return AttachEnd{}, err
	}
	screen := attachScreen{local: local, outstanding: true}
	// The last input may have suspended the program (Ctrl-Z) or reached one
	// that already was. The supervisor knows, so ask it once typing pauses.
	typed := time.AfterFunc(time.Hour, func() {
		signals.typed.Store(true)
		signals.wake()
	})
	defer typed.Stop()
	for {
		if signals.typed.Swap(false) {
			if err := c.attachSend(ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientControl,
				Control: &ptyprotocol.Control{Tag: ptyprotocol.ControlInspect}}); err != nil {
				return AttachEnd{}, err
			}
		}
		if stopped := int(signals.stopped.Load()); stopped != 0 {
			return AttachEnd{Kind: AttachSignal, Signal: stopped}, nil
		}
		if err := ctx.Err(); err != nil {
			return AttachEnd{}, err
		}
		if signals.resized.Swap(false) {
			screen.local, err = localSize()
			if err == nil {
				err = c.attachSend(ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientResize, Size: screen.local})
			}
			if err != nil {
				return AttachEnd{}, err
			}
		}
		saturated := true
		for range 64 {
			frame, ready, err := c.decoder.NextServer()
			if err != nil {
				return AttachEnd{}, err
			}
			if !ready {
				saturated = false
				break
			}
			switch frame.Tag {
			case ptyprotocol.ServerExited:
				return AttachEnd{Kind: AttachExited, Exit: frame.Exit}, nil
			case ptyprotocol.ServerEvicted:
				return AttachEnd{Kind: AttachEvicted, Eviction: frame.Eviction}, nil
			case ptyprotocol.ServerControl:
				if frame.Control != nil && frame.Control.Tag == ptyprotocol.ReplyState && frame.Control.Paused {
					return AttachEnd{Kind: AttachPaused}, nil
				}
			default:
				if err := screen.frame(frame, output, c.attachSend); err != nil {
					return AttachEnd{}, err
				}
			}
		}
		ready, err := sys.PollTerminal(input, c.socket, signals.reader, saturated)
		if err != nil {
			return AttachEnd{}, err
		}
		if ready.Wake {
			var wake [1]byte
			if _, err := signals.reader.Read(wake[:]); err != nil {
				return AttachEnd{}, err
			}
			signals.queued.Store(false)
			continue
		}
		if ready.Input {
			detached, err := c.attachInput(input)
			if err != nil || detached {
				return AttachEnd{Kind: AttachDetached}, err
			}
			typed.Reset(typingPause)
		}
		if ready.Socket && !saturated {
			if err := c.socket.SetReadDeadline(time.Now().Add(terminalBudget)); err != nil {
				return AttachEnd{}, err
			}
			if err := c.read(); err != nil {
				return AttachEnd{}, err
			}
		}
	}
}

func (c *TerminalConnection) attachInput(input *os.File) (bool, error) {
	var buffer [4096]byte
	data, detach, err := readAttachInput(buffer[:],
		func(into []byte) (int, bool, error) { return sys.StdioRead(input, into) },
		func() (bool, error) { return sys.TerminalInputWithin(input, unfinishedKeyWait) })
	if err != nil {
		return false, err
	}
	if len(data) > 0 {
		if err := c.attachSend(ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: data}); err != nil {
			return false, err
		}
	}
	if detach {
		return true, c.attachSend(ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientDetach})
	}
	return false, nil
}

const typingPause = 700 * time.Millisecond

// readAttachInput reads what was typed before a detach key, and whether one
// (or the end of the input) follows. An extended key can arrive split over
// two reads; the rest of one key is already on its way, so more waits only a
// moment and a lone Escape still goes out.
func readAttachInput(buffer []byte, read func([]byte) (int, bool, error), more func() (bool, error)) ([]byte, bool, error) {
	n, retry, err := read(buffer)
	if retry || err != nil {
		return nil, false, err
	}
	data, ended := buffer[:n], n == 0
	for !ended && len(data) < len(buffer) && detachKey(data) < 0 && unfinishedKey.Match(data) {
		if ready, err := more(); err != nil || !ready {
			return data, false, err
		}
		if n, retry, err = read(buffer[len(data):]); err != nil {
			return nil, false, err
		}
		if !retry {
			data, ended = buffer[:len(data)+n], n == 0
		}
	}
	if at := detachKey(data); at >= 0 {
		return data[:at], true, nil
	}
	return data, ended, nil
}

// enhancedDetach is Ctrl-\ after the program asked for extended keys: CSI u
// or xterm's modifyOtherKeys form, with its modifiers.
var enhancedDetach = regexp.MustCompile(`\x1b\[(?:92(?::\d*)*;(\d+)(?::[12])?(?:;[\d:]*)?u|27;(\d+);92~)`)

// unfinishedKey is a control sequence at the end of the input that may still
// become an extended key.
var unfinishedKey = regexp.MustCompile(`\x1b(?:\[[\d:;]{0,32})?$`)

const unfinishedKeyWait = 30 * time.Millisecond

// detachKey is where a detach key begins in data, or -1.
func detachKey(data []byte) int {
	at := bytes.IndexByte(data, 0x1c)
	for _, match := range enhancedDetach.FindAllSubmatchIndex(data, -1) {
		if at >= 0 && match[0] > at {
			break
		}
		group := match[2:4]
		if group[0] < 0 {
			group = match[4:6]
		}
		modifiers, err := strconv.Atoi(string(data[group[0]:group[1]]))
		// Caps Lock and Num Lock are reported but are not held keys.
		const control, locks = 4, 64 | 128
		if err == nil && (modifiers-1)&^locks == control {
			return match[0]
		}
	}
	return at
}

func (c *TerminalConnection) attachSend(message ptyprotocol.ClientMessage) error {
	if err := c.socket.SetWriteDeadline(time.Now().Add(terminalBudget)); err != nil {
		return err
	}
	return c.send(message)
}

type attachDimensions struct {
	lastCols, lastRows int
	notice             func(AttachResizeNotice) error
}

func (d *attachDimensions) read(file *os.File, raw bool) (ptyprotocol.Size, error) {
	var cols, rows int
	err := withTerminal(file, func(fd int) error {
		var err error
		cols, rows, err = term.GetSize(fd)
		return err
	})
	if err != nil {
		return ptyprotocol.Size{}, err
	}
	return d.observe(cols, rows, raw)
}

func (d *attachDimensions) observe(cols, rows int, raw bool) (ptyprotocol.Size, error) {
	limit := int(ptyprotocol.MaxDimension)
	size := ptyprotocol.Size{Cols: uint16(max(1, min(cols, limit))), Rows: uint16(max(1, min(rows, limit)))}
	changed := cols != d.lastCols || rows != d.lastRows
	d.lastCols, d.lastRows = cols, rows
	if d.notice != nil && (!raw || changed) && (int(size.Cols) != cols || int(size.Rows) != rows) {
		return size, d.notice(AttachResizeNotice{Size: size, Raw: raw})
	}
	return size, nil
}

func withTerminal(file *os.File, action func(int) error) error {
	descriptor, err := file.SyscallConn()
	if err != nil {
		return err
	}
	var terminalErr error
	if err := descriptor.Control(func(fd uintptr) { terminalErr = action(int(fd)) }); err != nil {
		return err
	}
	return terminalErr
}

func fullWrite(output io.Writer, data []byte) error {
	n, err := output.Write(data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}

type attachSignals struct {
	reader, writer    *os.File
	events            chan os.Signal
	done, stoppedLoop chan struct{}
	stopContext       func() bool
	queued, resized   atomic.Bool
	typed             atomic.Bool
	stopped           atomic.Int32
}

func startAttachSignals(ctx context.Context) (*attachSignals, error) {
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	s := &attachSignals{reader: reader, writer: writer, events: make(chan os.Signal, 16),
		done: make(chan struct{}), stoppedLoop: make(chan struct{})}
	signal.Notify(s.events, sys.TerminalSignals()...)
	s.stopContext = context.AfterFunc(ctx, s.wake)
	go func() {
		defer close(s.stoppedLoop)
		for {
			select {
			case <-s.done:
				return
			case sig := <-s.events:
				if sys.IsTerminalResize(sig) {
					s.resized.Store(true)
				} else {
					s.stopped.CompareAndSwap(0, int32(sys.TerminalSignalNumber(sig)))
				}
				s.wake()
			}
		}
	}()
	return s, nil
}

func (s *attachSignals) wake() {
	if s.queued.CompareAndSwap(false, true) {
		_, _ = s.writer.Write([]byte{1})
	}
}

func (s *attachSignals) close() {
	signal.Stop(s.events)
	s.stopContext()
	close(s.done)
	<-s.stoppedLoop
	_ = s.reader.Close()
	_ = s.writer.Close()
}
