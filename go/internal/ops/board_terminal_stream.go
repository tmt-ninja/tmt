package ops

import (
	"fmt"
	"path/filepath"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/tui"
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
	row, err := core.APIWithin("terminal.stream", Obj("identityId", identity), terminalListWithin)
	if err != nil {
		if err.Code == "TERMINAL_STREAM_UNAVAILABLE" || err.Code == "NAME_NOT_FOUND" {
			return located{kind: locatedNoStream}
		}
		return located{kind: locatedFailed, failed: err.Message}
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
	return located{kind: locatedStream, address: streamAddress{socket, pane}, term: term}
}

func (a *boardApp) memberStreamJob() (LaneJob, bool) {
	t := &a.terminal
	id, ok := t.framedIdentity()
	if !ok || !canonicalIdentity(id) || t.locating || !t.needsLocating(id, a.nowMS) {
		return LaneJob{}, false
	}
	t.locating = true
	return LaneJob{work: func(core *Core) func(*boardApp) {
		result := locateMember(core, id)
		return func(a *boardApp) {
			a.terminal.locating = false
			if current, ok := a.terminal.framedIdentity(); !ok || current != id {
				return
			}
			if result.kind == locatedFailed {
				a.closeMemberFrame()
				a.say(result.failed)
				return
			}
			a.applyTerminalLocated(id, result)
		}
	}}, true
}

// TerminalLink belongs to one stream epoch. The board queues writes in
// input order. The run package owns the socket and returns immutable frames.
type TerminalLink struct {
	Socket    string
	epoch     uint64
	writes    chan ptyprotocol.ClientMessage
	retrySize bool
}

func (b *BoardSession) SyncTerminal() *TerminalLink {
	t := &b.app.terminal
	if t.connect == nil {
		t.connect = func(epoch uint64, address streamAddress) terminalStream {
			return &TerminalLink{Socket: address.socket, epoch: epoch, writes: make(chan ptyprotocol.ClientMessage, 256)}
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

func (l *TerminalLink) Update(frame *tui.TerminalFrame, message ptyprotocol.ServerMessage) BoardEvent {
	var event streamEvent
	switch {
	case frame != nil:
		event = streamEvent{kind: "screen", screen: &programScreen{TerminalFrame: *frame}}
	case message.Tag == ptyprotocol.ServerExited:
		event = streamEvent{kind: "exited", exit: message.Exit}
	case message.Tag == ptyprotocol.ServerRefused:
		event = streamEvent{kind: "refused", refusal: message.Refusal}
	case message.Tag == ptyprotocol.ServerEvicted:
		event = streamEvent{kind: "evicted", eviction: message.Eviction}
	default:
		event = streamEvent{kind: "lost", lost: "Terminal disconnected"}
	}
	return BoardEvent{apply: func(a *boardApp) { a.terminal.apply(l.epoch, event) }}
}

func (a *boardApp) sendTerminalBytes(data []byte) {
	if len(data) == 0 {
		return
	}
	t := &a.terminal
	id, framed := t.framedIdentity()
	if !framed && a.terminals.typing != nil {
		id = *a.terminals.typing
	}
	open := t.open
	if open == nil || open.identity != id || open.view.condition.kind != conditionLive || !open.stream.InputAt(open.attempt, data) {
		t.setNotice(id, ptr(noticeNotSent))
	}
}
