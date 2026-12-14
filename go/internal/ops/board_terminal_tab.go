package ops

import (
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/tui"
	"github.com/tmt-ninja/tmt/go/internal/vt100"
)

// The member frame's stream state (board/terminal_tab/tab.rs): where each
// built-in-host member's stream was found, which member fills the board,
// and the one open stream with the screen it last drew. Nothing here
// paints or reads a socket; ops/run reads the stream and hands its events
// to apply.

const (
	// noStreamForMS is how long a member with no stream is believed.
	noStreamForMS = 60_000
	// failedForMS is how long a failed answer waits before Core is asked again.
	failedForMS = 10_000
	// framedForMS: while a member fills the board, how old its answer may get.
	framedForMS = 1_000
)

// streamAddress is where Core published a member's terminal stream.
type streamAddress struct{ socket, pane string }

// memberTerm is what Core said runs on the member's kept terminal.
type memberTerm struct {
	paused bool
	// ended is the agent's end as Core words it (`exit 0`, `signal 2`).
	ended *string
	shell bool
}

type locatedKind int

const (
	locatedStream locatedKind = iota
	locatedNoStream
	locatedFailed
)

// located is one `terminal.stream` answer.
type located struct {
	kind    locatedKind
	address streamAddress
	term    memberTerm
	failed  string
}

// programScreen is the last screen a program drew, as a stream delivers it.
type programScreen struct {
	tui.TerminalFrame
	// scrolled is how many lines the view is scrolled back.
	scrolled int
}

type streamCondition int

const (
	conditionConnecting streamCondition = iota
	conditionLive
	conditionExited
	conditionEvicted
	conditionRefused
	conditionLost
)

// condition is what the open stream is doing.
type condition struct {
	kind     streamCondition
	attempt  uint32
	exit     ptyprotocol.Exit
	eviction ptyprotocol.Eviction
	refusal  ptyprotocol.Refusal
	lost     string
}

// ended: the connection is over until the frame is opened again.
func (c condition) ended() bool {
	return c.kind == conditionEvicted || c.kind == conditionRefused || c.kind == conditionLost
}

type frameMenu int

const (
	menuMembers frameMenu = iota
	menuSession
	menuChecklist
)

type frameDialog int

const (
	dialogPaused frameDialog = iota
	dialogEnded
)

type frameHitKind int

const (
	hitBack frameHitKind = iota
	hitRename
	hitMenu
	hitResume
	hitRelaunch
	hitColab
	hitMember
	hitChecklist
	hitAddItem
	hitDismiss
)

// frameHit is what a click on the header, a menu row or a dialog choice does.
type frameHit struct {
	kind     frameHitKind
	menu     frameMenu
	relaunch ptyprotocol.RelaunchKind
	member   string
	dialog   frameDialog
}

// terminalView is what the frame shows of one terminal.
type terminalView struct {
	condition condition
	screen    *programScreen
}

type inputNotice int

const (
	noticeWaiting inputNotice = iota
	noticeNotSent
	noticeUnconfirmed
)

type seenLocated struct {
	located located
	atMS    uint64
	stale   bool
}

// terminalStream is the open stream as ops/run holds it.
type terminalStream interface {
	Input(bytes []byte)
	InputAt(attempt uint32, bytes []byte) bool
	Resize(size ptyprotocol.Size)
}

type openStream struct {
	identity string
	address  streamAddress
	epoch    uint64
	attempt  uint32
	view     terminalView
	window   *ptyprotocol.Size
	stream   terminalStream
}

// caretAt is where the frame puts the real cursor for the program.
type caretAt struct {
	x, y  uint16
	shown bool
}

type terminalTab struct {
	locating bool
	seen     map[string]*seenLocated
	framed   *string
	connect  func(epoch uint64, address streamAddress) terminalStream
	open     *openStream
	epoch    uint64
	notice   *struct {
		identity string
		notice   inputNotice
	}
	area      *tui.Rect
	caret     *caretAt
	selection *[2][2]uint16
	dismissed *frameDialog
	menu      *frameMenu
	cursor    int
	hits      []struct {
		area tui.Rect
		hit  frameHit
	}
}

func (t *terminalTab) memberTerm(identity string) (memberTerm, bool) {
	if seen := t.seen[identity]; seen != nil && seen.located.kind == locatedStream {
		return seen.located.term, true
	}
	return memberTerm{}, false
}

func (t *terminalTab) address(identity string) (streamAddress, bool) {
	if seen := t.seen[identity]; seen != nil && seen.located.kind == locatedStream {
		// Keep the final screen during a recheck, but never connect a
		// fresh stream to an address that Core has yet to confirm.
		if seen.stale && (t.open == nil || t.open.identity != identity || t.open.address != seen.located.address) {
			return streamAddress{}, false
		}
		return seen.located.address, true
	}
	return streamAddress{}, false
}

func (t *terminalTab) recheckIn(identity string, seen *seenLocated, nowMS uint64) (time.Duration, bool) {
	var after uint64
	switch seen.located.kind {
	case locatedStream:
		if t.framed == nil || *t.framed != identity {
			return 0, false
		}
		after = framedForMS
	case locatedNoStream:
		after = noStreamForMS
	default:
		after = failedForMS
	}
	if seen.atMS+after <= nowMS {
		return 0, true
	}
	return time.Duration(seen.atMS+after-nowMS) * time.Millisecond, true
}

// needsLocating: Core has not answered for identity, or its answer is old.
func (t *terminalTab) needsLocating(identity string, nowMS uint64) bool {
	seen := t.seen[identity]
	if seen == nil || seen.stale {
		return true
	}
	wait, ok := t.recheckIn(identity, seen, nowMS)
	return ok && wait == 0
}

func (t *terminalTab) located(identity string, answer located, nowMS uint64) {
	if t.framed != nil && *t.framed == identity && t.dismissed != nil {
		// A dismissed dialog comes back the next time its state begins.
		term := answer.term
		if answer.kind != locatedStream {
			term = memberTerm{}
		}
		still := *t.dismissed == dialogPaused && term.paused || *t.dismissed == dialogEnded && term.ended != nil
		if !still {
			t.dismissed = nil
		}
	}
	if t.seen == nil {
		t.seen = map[string]*seenLocated{}
	}
	t.seen[identity] = &seenLocated{located: answer, atMS: nowMS}
}

// recheck asks Core about identity again on the next pass.
func (t *terminalTab) recheck(identity string) {
	if seen := t.seen[identity]; seen != nil {
		seen.stale = true
	}
}

func (t *terminalTab) framedIdentity() (string, bool) {
	if t.framed == nil {
		return "", false
	}
	return *t.framed, true
}

// openFrame: identity fills the board; Core is asked again first.
func (t *terminalTab) openFrame(identity string) {
	if t.framed == nil || *t.framed != identity {
		t.notice = nil
	}
	t.framed = &identity
	t.dismissed, t.menu, t.cursor = nil, nil, 0
	t.recheck(identity)
}

// closeFrame returns to the board; the stream drops on the next pass.
func (t *terminalTab) closeFrame() {
	t.framed, t.notice, t.menu = nil, nil, nil
	t.hits, t.area, t.caret = nil, nil, nil
}

func (t *terminalTab) dismiss(dialog frameDialog) { t.dismissed, t.cursor = &dialog, 0 }

func (t *terminalTab) setMenu(menu *frameMenu) { t.menu, t.cursor = menu, 0 }

// beginFrame: a paint publishes only geometry it draws in this frame.
func (t *terminalTab) beginFrame() { t.hits, t.area, t.caret = nil, nil, nil }

func (t *terminalTab) addHit(area tui.Rect, hit frameHit) {
	t.hits = append(t.hits, struct {
		area tui.Rect
		hit  frameHit
	}{area, hit})
}

// menuAnchor is where the header drew menu's button.
func (t *terminalTab) menuAnchor(menu frameMenu) (uint16, bool) {
	for _, each := range t.hits {
		if each.hit.kind == hitMenu && each.hit.menu == menu {
			return each.area.X, true
		}
	}
	return 0, false
}

// sync keeps open the terminal of wanted, or nothing.
func (t *terminalTab) sync(identity *string, address *streamAddress) bool {
	if t.open != nil && identity != nil && t.open.identity == *identity && t.open.address == *address || t.open == nil && identity == nil {
		return false
	}
	if t.open != nil || t.notice != nil && (identity == nil || *identity != t.notice.identity) {
		t.notice = nil
	}
	t.open = nil
	if identity != nil && t.connect != nil {
		t.epoch++
		t.open = &openStream{identity: *identity, address: *address, epoch: t.epoch, attempt: 1,
			view: terminalView{condition: condition{kind: conditionConnecting, attempt: 1}}, stream: t.connect(t.epoch, *address)}
	}
	t.selection = nil
	return true
}

func (t *terminalTab) selectedRange() (start, end [2]uint16, ok bool) {
	if t.selection == nil || t.selection[0] == t.selection[1] {
		return start, end, false
	}
	anchor, head := t.selection[0], t.selection[1]
	if anchor[1] < head[1] || anchor[1] == head[1] && anchor[0] <= head[0] {
		return anchor, head, true
	}
	return head, anchor, true
}

func (t *terminalTab) cellSelected(column, row uint16) bool {
	start, end, ok := t.selectedRange()
	if !ok {
		return false
	}
	after := row > start[1] || row == start[1] && column >= start[0]
	before := row < end[1] || row == end[1] && column <= end[0]
	return after && before
}

func (t *terminalTab) setNotice(identity string, notice *inputNotice) bool {
	current := t.notice != nil && t.notice.identity == identity
	if current && notice != nil && t.notice.notice == *notice || !current && notice == nil {
		return false
	}
	if notice == nil {
		t.notice = nil
	} else {
		t.notice = &struct {
			identity string
			notice   inputNotice
		}{identity, *notice}
	}
	return true
}

func (t *terminalTab) inputNotice(identity string) (string, bool) {
	if t.notice == nil || t.notice.identity != identity {
		return "", false
	}
	return [...]string{"Input not sent. Try again when ready.", "Input not sent.", "Input unconfirmed."}[t.notice.notice], true
}

func (t *terminalTab) modes() vt100.Modes {
	if t.open != nil && t.open.view.screen != nil {
		return t.open.view.screen.Modes
	}
	return vt100.Modes{}
}

// streamEvent is what the stream reader reports.
type streamEvent struct {
	kind     string // connecting, screen, exited, evicted, refused, lost, input-not-sent, input-unconfirmed
	attempt  uint32
	screen   *programScreen
	exit     ptyprotocol.Exit
	eviction ptyprotocol.Eviction
	refusal  ptyprotocol.Refusal
	lost     string
}

// apply takes a stream event; a replaced stream's events are dropped, and
// an exit asks Core again.
func (t *terminalTab) apply(epoch uint64, event streamEvent) bool {
	open := t.open
	if open == nil || open.epoch != epoch {
		return false
	}
	identity := open.identity
	switch event.kind {
	case "connecting":
		open.attempt = event.attempt
		open.view.condition = condition{kind: conditionConnecting, attempt: event.attempt}
	case "screen":
		open.view.screen = event.screen
		open.view.condition = condition{kind: conditionLive}
		if t.notice != nil && t.notice.identity == identity && t.notice.notice == noticeWaiting {
			t.notice.notice = noticeNotSent
		}
	case "exited":
		open.view.condition = condition{kind: conditionExited, exit: event.exit}
	case "evicted":
		open.view.condition = condition{kind: conditionEvicted, eviction: event.eviction}
	case "refused":
		open.view.condition = condition{kind: conditionRefused, refusal: event.refusal}
	case "lost":
		open.view.condition = condition{kind: conditionLost, lost: event.lost}
	case "input-not-sent":
		notice := noticeNotSent
		return t.setNotice(identity, &notice)
	case "input-unconfirmed":
		notice := noticeUnconfirmed
		return t.setNotice(identity, &notice)
	}
	if open.view.condition.kind == conditionExited || open.view.condition.ended() {
		t.recheck(identity)
	}
	return true
}

// view is identity's terminal as the frame shows it, when its stream is open.
func (t *terminalTab) view(identity string) *terminalView {
	if t.open != nil && t.open.identity == identity {
		return &t.open.view
	}
	return nil
}

// fitWindow gives the framed program the room its screen has.
func (t *terminalTab) fitWindow() {
	if t.open == nil || t.area == nil {
		return
	}
	size, err := ptyprotocol.NewSize(t.area.Width, t.area.Height)
	if err != nil {
		return
	}
	if t.open.window == nil || *t.open.window != size {
		t.open.window = &size
		t.open.stream.Resize(size)
	}
}

// selectedText is the selection of the last screen, trailing blanks cut.
func (t *terminalTab) selectedText() (string, bool) {
	start, end, ok := t.selectedRange()
	if !ok || t.open == nil || t.open.view.screen == nil {
		return "", false
	}
	screen := t.open.view.screen
	var rows []string
	for row := start[1]; row <= min(end[1], screen.Rows-1) && screen.Rows > 0; row++ {
		first, last := uint16(0), screen.Cols-1
		if row == start[1] {
			first = start[0]
		}
		if row == end[1] {
			last = end[0]
		}
		var text strings.Builder
		for column := first; column <= min(last, screen.Cols-1); column++ {
			cell, ok := screen.Cell(column, row)
			switch {
			case !ok:
			case cell.Continuation:
			case cell.Text == "":
				text.WriteByte(' ')
			default:
				text.WriteString(cell.Text)
			}
		}
		rows = append(rows, strings.TrimRight(text.String(), " \t"))
	}
	text := strings.Join(rows, "\n")
	return text, strings.TrimSpace(text) != ""
}
