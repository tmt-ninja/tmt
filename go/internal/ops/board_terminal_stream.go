package ops

import (
	"fmt"
	"path/filepath"
	"slices"
	"sync"

	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/tui"
	"github.com/tmt-ninja/tmt/go/internal/vt100"
)

// Only Core can resolve a member's current binding. Never derive the
// supervisor path from a pane ID or an identity.
func locateMember(core *Core, identity string) located {
	caps, err := core.APIWithin("capabilities", Obj(), terminalListWithin)
	if err != nil {
		return located{kind: locatedFailed, failed: err.Message}
	}
	operations, _ := Arr(Path(caps, "operations"))
	if !slices.Contains(operations, any("terminal.stream")) {
		return located{kind: locatedFailed, failed: "This version of tmt cannot open a member terminal."}
	}
	row, err := core.APIWithin("terminal.stream", Obj("identityId", identity), terminalStreamWithin)
	if err != nil {
		if err.Code == "TERMINAL_STREAM_UNAVAILABLE" || err.Code == "NAME_NOT_FOUND" {
			return located{kind: locatedNoStream, unknown: err.Code == "NAME_NOT_FOUND"}
		}
		return located{kind: locatedFailed, failed: err.Message, silent: err.Code == "TERMINAL_SILENT"}
	}
	socket, _ := Str(Path(row, "socket"))
	pane, _ := Str(Path(row, "pane"))
	paused, ok := Bool(Path(row, "paused"))
	if !ok || Path(row, "identityId") != identity || Path(row, "host") != builtInHost || !filepath.IsAbs(socket) || pane == "" {
		return located{kind: locatedFailed, failed: "The terminal address did not match the selected member."}
	}
	term := memberTerm{paused: paused, shell: Path(row, "foreground") == "shell"}
	if code, ok := I64(Path(row, "ended", "code")); ok {
		term.ended = ptr(fmt.Sprintf("exit %d", code))
	} else if signal, ok := I64(Path(row, "ended", "signal")); ok {
		term.ended = ptr(fmt.Sprintf("signal %d", signal))
	}
	return located{kind: locatedStream, address: streamAddress{socket: socket, pane: pane}, term: term}
}

func (a *boardApp) memberStreamJob() (LaneJob, bool) {
	t := &a.terminal
	id, ok := t.framedIdentity()
	if !ok || !canonicalIdentity(id) || t.locating || !t.needsLocating(id, a.nowMS) {
		return LaneJob{}, false
	}
	t.locating = true
	exits := t.exits
	inTmux, ok := a.tmuxMember(id)
	return LaneJob{work: func(core *Core) func(*boardApp) {
		result := inTmux
		if !ok {
			result = locateMember(core, id)
		}
		return func(a *boardApp) {
			a.terminal.locating = false
			if current, ok := a.terminal.framedIdentity(); !ok || current != id {
				return
			}
			if a.terminal.exits != exits {
				return
			}
			if seen := a.terminal.seen[id]; seen == nil || seen.stale {
				a.terminal.repaint = true
			}
			if result.silent {
				a.terminal.silent = id
			}
			if result.kind == locatedFailed {
				if a.terminalView() != nil {
					// The open terminal stays; Core is asked again.
					if seen := a.terminal.seen[id]; seen != nil {
						seen.atMS, seen.stale = a.nowMS, false
					}
					return
				}
				kept := a.terminal.held != nil
				a.terminal.closeFrame()
				if kept {
					result.failed = "Your typing was not sent: " + result.failed
				}
				a.loseTyping(result.failed)
				return
			}
			a.applyTerminalLocated(id, result)
			// Another failure would not say that the terminal answers.
			a.terminal.silent = ""
			a.settleHeld()
		}
	}}, true
}

// TerminalLink belongs to one stream epoch. The board queues writes in
// input order and moves the view; the run package owns the socket and feeds
// the screen. The board only ever gets immutable frames of it.
type TerminalLink struct {
	Socket string
	// Focus is a tmux member that a client of the board's own shows; Socket is
	// then empty.
	Focus     string
	epoch     uint64
	writes    chan ptyprotocol.ClientMessage
	retrySize bool
	history   int

	mu     sync.Mutex
	screen *tui.TerminalScreen
	serial uint64
}

func (b *BoardSession) SyncTerminal() *TerminalLink {
	t := &b.app.terminal
	if t.connect == nil {
		t.connect = func(epoch uint64, address streamAddress) terminalStream {
			history := defaultTerminalScrollback
			if b.config != nil {
				// Settings shows a bad value; the terminal still opens.
				if lines, _, err := b.config.TerminalScrollback(); err == nil {
					history = lines
				}
			}
			link := NewTerminalLink(history)
			link.Socket, link.Focus, link.epoch = address.socket, address.focus, epoch
			return link
		}
	}
	if t.open != nil {
		if link, ok := t.open.stream.(*TerminalLink); ok && link.retrySize {
			t.open.window = nil
		}
	}
	b.app.terminalSync()
	if t.open == nil {
		return nil
	}
	link, _ := t.open.stream.(*TerminalLink)
	return link
}

func (l *TerminalLink) Writes() <-chan ptyprotocol.ClientMessage { return l.writes }
func (l *TerminalLink) Input(data []byte)                        { l.InputAt(1, data) }
func (l *TerminalLink) InputAt(attempt uint32, data []byte) bool {
	if attempt != 1 || len(data) == 0 || len(data) > messageLimit+16 {
		return false
	}
	// Only the board enqueues. Reserve room for the whole paste before
	// sending any part of it, and leave a slot for the next resize.
	if (len(data)+ptyprotocol.MaxInput-1)/ptyprotocol.MaxInput >= cap(l.writes)-len(l.writes) {
		return false
	}
	for len(data) > 0 {
		n := min(len(data), ptyprotocol.MaxInput)
		l.writes <- ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: data[:n]}
		data = data[n:]
	}
	return true
}
func (l *TerminalLink) Resize(size ptyprotocol.Size) {
	select {
	case l.writes <- ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientResize, Size: size}:
		l.retrySize = false
	default:
		l.retrySize = true
	}
}

// Snapshot starts the screen; lines that scroll off later are kept.
func (l *TerminalLink) Snapshot(size ptyprotocol.Size, data []byte) {
	screen := tui.TerminalScreenFromSnapshot(size.Cols, size.Rows, data)
	screen.KeepHistory(l.history)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.screen = screen
}

func (l *TerminalLink) Output(data []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.screen.Feed(data)
}

func (l *TerminalLink) Resized(size ptyprotocol.Size) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.screen.Resize(size.Cols, size.Rows)
}

// frame numbers each copy, so a late one never replaces a newer one.
func (l *TerminalLink) frame() *programScreen {
	l.serial++
	return &programScreen{TerminalFrame: l.screen.Frame(), serial: l.serial}
}

func (l *TerminalLink) Scroll(lines int) *programScreen {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.screen == nil {
		return nil
	}
	l.screen.Scroll(lines)
	return l.frame()
}

func (l *TerminalLink) Line(number int) ([]vt100.Cell, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.screen == nil {
		return nil, false
	}
	return l.screen.Line(number)
}

// Show is the screen as it is now.
func (l *TerminalLink) Show() BoardEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.event(streamEvent{kind: "screen", screen: l.frame()})
}

// Ended is why the stream is over.
func (l *TerminalLink) Ended(message ptyprotocol.ServerMessage) BoardEvent {
	switch message.Tag {
	case ptyprotocol.ServerExited:
		return l.event(streamEvent{kind: "exited", exit: message.Exit})
	case ptyprotocol.ServerRefused:
		return l.event(streamEvent{kind: "refused", refusal: message.Refusal})
	case ptyprotocol.ServerEvicted:
		return l.event(streamEvent{kind: "evicted", eviction: message.Eviction})
	}
	return l.event(streamEvent{kind: "lost", lost: "Terminal disconnected"})
}

func (l *TerminalLink) event(event streamEvent) BoardEvent {
	return BoardEvent{apply: func(a *boardApp) {
		if a.terminal.apply(l.epoch, event) {
			a.settleHeld()
		}
	}}
}

func (a *boardApp) sendTerminalBytes(data []byte) {
	if len(data) == 0 {
		return
	}
	t := &a.terminal
	if t.gather != nil {
		*t.gather = append(*t.gather, data...)
		return
	}
	id, framed := t.framedIdentity()
	if !framed && a.terminals.typing != nil {
		id = *a.terminals.typing
	}
	if framed {
		switch a.framedState().kind {
		case framedPaused:
			// The dialog comes back to answer the key.
			t.dismissed = false
			t.setNotice(id, ptr(noticeNotSent))
			return
		case framedEnded, framedStarting, framedAsks:
			t.setNotice(id, ptr(noticeNotSent))
			return
		}
	}
	open := t.open
	if open == nil || open.identity != id || open.view.condition.kind != conditionLive || !open.stream.InputAt(open.attempt, data) {
		t.setNotice(id, ptr(noticeNotSent))
		return
	}
	t.setNotice(id, nil)
	if t.restart != nil && t.restart.failed != "" {
		t.restart = nil
	}
}

// NewTerminalLink is a link with room for its writes and history kept lines.
func NewTerminalLink(history int) *TerminalLink {
	return &TerminalLink{history: history, writes: make(chan ptyprotocol.ClientMessage, 256)}
}
