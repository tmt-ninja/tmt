package ops

import (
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
type streamAddress struct {
	socket, pane string
	// focus is the tmux member that a client of the board's own shows instead.
	focus string
}

// memberTerm is what Core said runs on the member's kept terminal.
type memberTerm struct {
	paused bool
	// ended is the agent's end as Core words it (`exit 0`, `signal 2`).
	ended *string
	shell bool
	// gone: the supervisor ended too and holds nothing.
	gone bool
	// tmux: a tmux client of the board's own shows the pane. suspended: its
	// agent is paused there, which only its shell can end. held: a signal paused
	// it, no shell has the terminal, and only a restart helps.
	tmux, suspended, held bool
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
	// silent: its supervisor gave Core no answer.
	silent bool
	// unknown: Core has no such member any more.
	unknown bool
}

// programScreen is the last screen a program drew, as a stream delivers it.
type programScreen struct {
	tui.TerminalFrame
	// serial orders the screens of one stream.
	serial uint64
}

type streamCondition int

const (
	conditionConnecting streamCondition = iota
	conditionLive
	conditionExited
	conditionEvicted
	conditionRefused
	conditionLost
	// conditionDenied: Core would not show a tmux member here, and says why.
	conditionDenied
	// conditionAsks: `tmt attach` waits for the person's yes.
	conditionAsks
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
	return c.kind == conditionEvicted || c.kind == conditionRefused || c.kind == conditionLost || c.kind == conditionDenied
}

type frameMenu int

const (
	menuMembers frameMenu = iota
	menuSession
	menuChecklist
)

type frameHitKind int

const (
	hitBack frameHitKind = iota
	hitMenu
	hitResume
	hitRelaunch
	hitActivate
	hitColab
	hitMember
	hitChecklist
	hitAddItem
	hitDismiss
	hitReset
	hitConfirm
	hitKinds // the number of kinds
)

// frameHit is what a click on the header, a menu row or a dialog choice does.
type frameHit struct {
	kind     frameHitKind
	menu     frameMenu
	relaunch ptyprotocol.RelaunchKind
	member   string
	// ask is what a dialog's choice goes on with.
	ask *frameAsk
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
	noticeOverLimit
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
	// Scroll moves the view by lines, back when positive, and is the
	// screen to show at once, nil before the first one.
	Scroll(lines int) *programScreen
	// Line is a kept line or one on the live screen, by its number.
	Line(number int) ([]vt100.Cell, bool)
}

type openStream struct {
	identity string
	address  streamAddress
	epoch    uint64
	attempt  uint32
	view     terminalView
	window   *ptyprotocol.Size
	// closed: the connection ended after the program did.
	closed bool
	stream terminalStream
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
	selection *terminalSelection
	clicks    clickCounter
	// pressed: the program got a press and is owed its release.
	pressed bool
	// dismissed: the paused dialog is closed until the next key.
	dismissed bool
	// exits counts ends, so an answer from before one is not believed.
	exits int
	// repaint: the last answer needs a frame although Core gave the same one
	// before; the stream opens with the frame.
	repaint bool
	// acting is the member whose program Core is starting or continuing.
	acting string
	held   *heldInput
	// gather collects input instead of sending it.
	gather  *[]byte
	restart *frameRestart
	// ask is the one question before something that runs is ended.
	ask *frameAsk
	// silent is the member whose terminal gave Core no answer.
	silent string
	// typedAt is the last key or paste for the terminal, or the drawing of its
	// program's end or pause (endShown).
	typedAt  time.Time
	endShown bool
	// lifted: the lines about the end moved off the first rows.
	lifted bool
	menu   *frameMenu
	cursor int
	hits   []struct {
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
		if seen.located.address == (streamAddress{}) || seen.stale && (t.open == nil || t.open.identity != identity || t.open.address != seen.located.address) {
			return streamAddress{}, false
		}
		return seen.located.address, true
	}
	return streamAddress{}, false
}

func (t *terminalTab) recheckIn(identity string, seen *seenLocated, nowMS uint64) (time.Duration, bool) {
	var after uint64
	framed := t.framed != nil && *t.framed == identity
	switch seen.located.kind {
	case locatedStream:
		if !framed {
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
	if t.framed != nil && *t.framed == identity && answer.kind == locatedStream {
		if !answer.term.paused {
			t.dismissed = false
		}
		if before, _ := t.memberTerm(identity); before.ended != nil && answer.term.ended == nil || before.paused && !answer.term.paused {
			t.setNotice(identity, nil)
		}
		if open := t.open; open != nil && open.identity == identity && open.view.condition.kind == conditionExited && answer.term.ended == nil {
			// A program runs there again. The same connection carries it,
			// unless that ended with the last one.
			if open.view.condition = (condition{kind: conditionLive}); open.closed {
				t.open = nil
			}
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
	t.dismissed, t.menu, t.cursor, t.restart, t.ask, t.silent = false, nil, 0, nil, nil, ""
	t.endShown, t.lifted = false, false
	t.recheck(identity)
}

// closeFrame returns to the board; the stream drops on the next pass.
func (t *terminalTab) closeFrame() {
	t.framed, t.notice, t.menu, t.held = nil, nil, nil, nil
	t.hits, t.area, t.caret = nil, nil, nil
}

func (t *terminalTab) dismiss() { t.dismissed, t.cursor, t.ask = true, 0, nil }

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
	t.selection, t.pressed = nil, false
	return true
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
	return [...]string{"Your typing is kept and sent when the terminal connects.", "Input not sent.", "Input unconfirmed.", "Too much text while connecting: the last part was not sent."}[t.notice.notice], true
}

func (t *terminalTab) modes() vt100.Modes {
	if t.open != nil && t.open.view.screen != nil {
		return t.open.view.screen.Modes
	}
	return vt100.Modes{}
}

// streamEvent is what the stream reader reports.
type streamEvent struct {
	kind     string // connecting, screen, exited, evicted, refused, lost, denied, asks, input-not-sent, input-unconfirmed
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
		t.showScreen(event.screen)
		if term, _ := t.memberTerm(identity); term.ended != nil {
			// Perhaps a new program draws; only Core says that one runs.
			t.recheck(identity)
		}
		if open.view.condition.kind == conditionExited {
			return true
		}
		open.view.condition = condition{kind: conditionLive}
	case "exited":
		open.view.condition = condition{kind: conditionExited, exit: event.exit}
		t.exits++
		if seen := t.seen[identity]; seen != nil && seen.located.kind == locatedStream {
			seen.located.term = memberTerm{ended: ptr(exitWords(event.exit))}
		}
	case "evicted":
		open.view.condition = condition{kind: conditionEvicted, eviction: event.eviction}
	case "refused":
		open.view.condition = condition{kind: conditionRefused, refusal: event.refusal}
	case "lost":
		if open.view.condition.kind == conditionExited {
			open.closed = true
			t.recheck(identity)
			return true
		}
		open.view.condition = condition{kind: conditionLost, lost: event.lost}
	case "denied":
		open.view.condition = condition{kind: conditionDenied, lost: event.lost}
	case "asks":
		open.view.condition = condition{kind: conditionAsks}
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
