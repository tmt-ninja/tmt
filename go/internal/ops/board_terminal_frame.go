package ops

import (
	"sort"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// What the board does for the member frame (board/terminal_tab/board.rs):
// `z` on a built-in member fills the board with its terminal under one TMT
// header row, and the frame's painting (paint.rs).

func (a *boardApp) isFramed() bool { return a.terminal.framed != nil }

// terminalView is what the open stream shows, when it is the framed member's.
func (a *boardApp) terminalView() *terminalView {
	identity, ok := a.terminal.framedIdentity()
	if !ok {
		return nil
	}
	return a.terminal.view(identity)
}

func (a *boardApp) framedTerm() (memberTerm, bool) {
	identity, ok := a.terminal.framedIdentity()
	if !ok {
		return memberTerm{}, false
	}
	return a.terminal.memberTerm(identity)
}

// identityRow is identity's row among the board's rows.
func (a *boardApp) identityRow(identity string) *Object {
	snapshot := a.snapshot()
	if snapshot == nil {
		return nil
	}
	for _, shown := range a.rows() {
		if row, ok := snapshot.Rows[shown.Target]; ok {
			if id, _ := Str(row.Get("id")); id == identity {
				return row
			}
		}
	}
	return nil
}

func (a *boardApp) terminalMemberName() string {
	if shell, ok := a.framedShell(); ok {
		return shell.title
	}
	if identity, ok := a.terminal.framedIdentity(); ok {
		return a.memberName(identity)
	}
	return "agent"
}

func (a *boardApp) memberName(identity string) string {
	if row := a.identityRow(identity); row != nil {
		if name, ok := Str(row.Get("name")); ok {
			return name
		}
	}
	return "agent"
}

func (a *boardApp) framedDigestHeld() uint64 {
	if identity, ok := a.terminal.framedIdentity(); ok {
		if row := a.identityRow(identity); row != nil {
			if held, ok := U64(Path(row, "digest", "heldCount")); ok {
				return held
			}
		}
	}
	return 0
}

// framedChecklistKey is the framed member's conversation checklist.
func (a *boardApp) framedChecklistKey() (checklistKey, bool) {
	identity, ok := a.terminal.framedIdentity()
	if !ok {
		return checklistKey{}, false
	}
	if target := a.workspace.Selected; target != nil && target.Kind == TargetMember && target.Identity == identity && target.HasRoom {
		return checklistKey{room: target.Room, member: identity}, true
	}
	return checklistKey{}, false
}

func (a *boardApp) framedChecklistOpen() string {
	if key, ok := a.framedChecklistKey(); ok {
		if summary, ok := a.notes.summary(key); ok && summary.counts != nil && summary.counts.todo > 0 {
			return itoa(summary.counts.todo)
		}
	}
	return ""
}

// memberBackLabel is the key bound to member-back, as the board writes keys.
func (a *boardApp) memberBackLabel() string {
	if keys := a.driverKeys; keys != nil && keys.Driver == KeyHosted && keys.Configured && keys.ReturnKey != nil {
		return *keys.ReturnKey
	}
	var bound []string
	for event, action := range a.effectiveBindings() {
		if uiIs(action, "MemberBack") {
			bound = append(bound, event)
		}
	}
	if len(bound) == 0 {
		return "Ctrl-g"
	}
	sort.Strings(bound)
	return keyLabel(bound[0])
}

type rosterEntry struct{ id, name, state string }

// frameRoster is every roster member by name with the state its dot shows.
func (a *boardApp) frameRoster() []rosterEntry {
	snapshot := a.snapshot()
	if snapshot == nil {
		return nil
	}
	stale, now := a.activityStale(), a.nowMS
	var entries []rosterEntry
	for _, member := range snapshot.Roster.Members {
		var states []OpsMembershipState
		for _, squad := range snapshot.Roster.Squads {
			if state, ok := squad.MemberStates[member.ID]; ok {
				states = append(states, state)
			}
		}
		flagged := func(word string) bool {
			if member.State != nil && *member.State == word {
				return true
			}
			for _, state := range states {
				if state.State != nil && *state.State == word {
					return true
				}
			}
			return false
		}
		waiting := member.Waiting
		for _, state := range states {
			waiting = waiting || state.Waiting
		}
		state := ""
		switch {
		case waiting:
			state = "waiting"
		case flagged("blocked"):
			state = "blocked"
		default:
			state = MemberActivity{Activity: member.Activity}.label(stale, now).state
		}
		entries = append(entries, rosterEntry{id: member.ID, name: singleLine(member.Name), state: state})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].name != entries[j].name {
			return entries[i].name < entries[j].name
		}
		return entries[i].id < entries[j].id
	})
	return entries
}

// nextMemberNeedingYou: after the framed member by name, the first waiting
// on you or blocked.
func (a *boardApp) nextMemberNeedingYou() (string, bool) {
	roster := a.frameRoster()
	framed, _ := a.terminal.framedIdentity()
	at := 0
	for index, entry := range roster {
		if entry.id == framed {
			at = index + 1
		}
	}
	for step := range roster {
		entry := roster[(at+step)%len(roster)]
		if entry.id != framed && (entry.state == "waiting" || entry.state == "blocked") {
			return entry.id, true
		}
	}
	return "", false
}

// Jump and Talk on plain programs share the same terminal eligibility.
func (a *boardApp) jumpToTerminal(row *Object) bool {
	id, _ := Str(row.Get("id"))
	if !uuidLike(id) {
		return false
	}
	if _, inTmux := a.tmuxMember(id); inTmux && a.driver == tmuxHost {
		return false // This tmux client goes to the pane itself.
	} else if !inTmux && Path(row, "pane", "location", "host") != builtInHost && !a.endedMember(row) {
		return false
	}
	a.openMemberFrame(id)
	return true
}

// openMemberFrame fills the board with identity's terminal.
func (a *boardApp) openMemberFrame(identity string) {
	// Settings, when Actions came from there, is not left under the frame.
	a.notice, a.help = nil, nil
	a.terminal.openFrame(identity)
}

func (a *boardApp) closeMemberFrame() {
	kept := a.terminal.held != nil
	name := a.terminalMemberName()
	a.terminal.closeFrame()
	if kept {
		a.say("Not sent to " + name + ": its terminal was still connecting.")
	}
}

func (a *boardApp) applyTerminalLocated(identity string, answer located) {
	framed, _ := a.terminal.framedIdentity()
	if answer.kind == locatedNoStream && framed == identity {
		row := a.identityRow(identity)
		// A restart leaves the member without a terminal between its two agents.
		starting, _ := a.frameRestarting(identity)
		// Nor has one whose silent terminal was ended a known host at first.
		term, _ := a.terminal.memberTerm(identity)
		known := starting || term.gone || a.terminal.silent == identity || row != nil && a.endedMember(row)
		if answer.unknown || !known && row != nil && Path(row, "pane", "location", "host") != builtInHost {
			a.terminal.located(identity, answer, a.nowMS)
			// Before the frame closes: it still has the typing that was not sent.
			a.loseTyping("The member's terminal is gone.")
			a.terminal.closeFrame()
			return
		}
		// Its supervisor ended with the program, as an older tmt's does. The
		// last screen stays, and a restart opens a new terminal.
		if term.ended == nil {
			term.ended = ptr("its terminal closed")
		}
		address := streamAddress{}
		if open := a.terminal.open; open != nil && open.identity == identity {
			address = open.address
		}
		answer = located{kind: locatedStream, address: address, term: memberTerm{ended: term.ended, gone: true}}
	}
	a.terminal.located(identity, answer, a.nowMS)
}

// terminalSync opens, replaces or drops the one stream to match the frame.
func (a *boardApp) terminalSync() bool {
	var wanted *string
	var address *streamAddress
	if id, found, ok := a.wantedTerminalStream(); ok {
		wanted, address = &id, &found
	} else if identity, ok := a.terminal.framedIdentity(); ok {
		if found, ok := a.terminal.address(identity); ok {
			wanted, address = &identity, &found
		}
	}
	changed := a.terminal.sync(wanted, address)
	a.terminal.fitWindow()
	return changed
}

// pausedDialog: the framed member is paused and its dialog is not dismissed.
func (a *boardApp) pausedDialog() bool {
	return a.isFramed() && !a.terminal.dismissed && a.terminal.ask == nil && a.framedState().kind == framedPaused
}

type dialogChoice struct {
	label string
	hit   frameHit
}

// frameDialog is the dialog over the framed terminal and its choices.
func (a *boardApp) frameDialog() ([]dialogChoice, bool) {
	switch {
	case a.isFramed() && a.terminal.ask != nil:
		return a.terminal.ask.choices(), true
	case a.pausedDialog():
		return pausedChoices(), true
	}
	return nil, false
}

func pausedChoices() []dialogChoice {
	return []dialogChoice{{"Resume", frameHit{kind: hitResume}}, {"Back to board", frameHit{kind: hitBack}}}
}

type frameMenuRowKind int

const (
	frameMenuChoice frameMenuRowKind = iota
	frameMenuNote
	frameMenuDivider
)

// frameMenuRow is one row of a header menu; a choice with no hit shows dim.
type frameMenuRow struct {
	kind  frameMenuRowKind
	state *string // a member's state dot
	open  bool    // an open checklist item, ☐
	label string
	key   string
	hit   *frameHit
}

func (a *boardApp) menuEntries(menu frameMenu) []frameMenuRow {
	term, _ := a.framedTerm()
	state := a.framedState()
	ended := state.kind == framedEnded
	choice := func(label string, hit *frameHit) frameMenuRow { return frameMenuRow{label: label, hit: hit} }
	when := func(on bool, hit frameHit) *frameHit {
		if on {
			return &hit
		}
		return nil
	}
	switch menu {
	case menuMembers:
		framed, _ := a.terminal.framedIdentity()
		var rows []frameMenuRow
		for _, entry := range a.frameRoster() {
			if entry.id == framed {
				continue
			}
			state := entry.state
			rows = append(rows, frameMenuRow{state: &state, label: entry.name, hit: &frameHit{kind: hitMember, member: entry.id}})
		}
		next := frameMenuRow{label: "Next member needing you", key: "n"}
		if id, ok := a.nextMemberNeedingYou(); ok {
			next.hit = &frameHit{kind: hitMember, member: id}
		}
		return append(rows, frameMenuRow{kind: frameMenuDivider},
			frameMenuRow{label: "Back to board", key: a.memberBackLabel(), hit: &frameHit{kind: hitBack}}, next)
	case menuSession:
		resume := "Continue (not paused now)"
		if term.paused {
			resume = "Continue"
		} else if term.suspended && term.held {
			resume = "Continue (stopped from outside: restart it)"
		} else if term.suspended {
			resume = "Continue: type fg in the terminal"
		}
		idle := state.member && (ended || state.kind == framedLive && term.shell)
		return []frameMenuRow{
			choice("Resume the last session", when(idle, frameHit{kind: hitRelaunch, relaunch: ptyprotocol.RelaunchResume})),
			choice("Start a new session", when(idle, frameHit{kind: hitRelaunch, relaunch: ptyprotocol.RelaunchNew})),
			choice("Restart, same conversation", when(state.member && state.kind == framedLive && !term.shell, frameHit{kind: hitRelaunch, relaunch: ptyprotocol.RelaunchResume})),
			choice(resume, when(term.paused, frameHit{kind: hitResume})),
			choice("Reset terminal…", when(state.member && !state.gone && !term.tmux, frameHit{kind: hitReset})),
		}
	}
	var rows []frameMenuRow
	var preview *ChecklistPreview
	if key, ok := a.framedChecklistKey(); ok {
		preview = a.notes.preview(key)
	}
	if preview == nil {
		rows = append(rows, frameMenuRow{kind: frameMenuNote, label: "Reading the checklist…"})
	} else {
		done := 0
		for _, view := range preview.Current.Items {
			if openItem(view.Item) {
				rows = append(rows, frameMenuRow{open: true, label: singleLine(view.Item.Content.Title), hit: &frameHit{kind: hitChecklist}})
			} else if !view.Item.Archived && view.Item.Complete {
				done++
			}
		}
		if done > 0 {
			rows = append(rows, frameMenuRow{kind: frameMenuNote, label: "▸ Done " + itoa(done)})
		}
	}
	return append(rows, frameMenuRow{kind: frameMenuDivider}, choice("+ Add item", &frameHit{kind: hitAddItem}))
}

// frameAct is a click on the header, a menu row or a dialog choice. It
// reports whether the kind has an action; a test asks it for every kind.
func (a *boardApp) frameAct(hit frameHit) bool {
	identity, framed := a.terminal.framedIdentity()
	if !framed {
		return true
	}
	a.terminal.setMenu(nil)
	switch hit.kind {
	case hitBack:
		a.closeMemberFrame()
	case hitMenu:
		menu := hit.menu
		a.terminal.setMenu(&menu)
		for index, row := range a.menuEntries(menu) {
			if row.hit != nil {
				a.terminal.cursor = index
				break
			}
		}
	case hitAddItem:
		key, ok := a.framedChecklistKey()
		a.closeMemberFrame()
		if ok {
			a.openNotesAdding(key)
		} else {
			a.say("This member's checklist is unavailable; refresh the board.")
		}
	case hitChecklist:
		a.closeMemberFrame()
		a.workspaceAction("MemberNotes")
	case hitDismiss:
		a.terminal.dismiss()
	case hitResume:
		a.terminal.setNotice(identity, nil)
		a.frameCall("Resuming…", "terminal.resume", Obj("identityId", identity), terminalActWithin)
	case hitActivate:
		a.activateFramed()
	case hitRelaunch:
		a.relaunchFramed(hit.relaunch, nil)
	case hitReset:
		a.resetFramed()
	case hitConfirm:
		if hit.ask != nil {
			a.confirmFramed(hit.ask)
		}
	case hitColab:
		a.openFramedColab()
	case hitMember:
		if row := a.identityRow(hit.member); row != nil && a.jumpToTerminal(row) {
			break
		}
		// A member on another host has no frame: its row is selected.
		a.closeMemberFrame()
		if target := a.memberLinkTarget(hit.member); target != nil {
			a.showInAgents(*target)
		} else {
			a.say("Not opened: that member is no longer on the board.")
		}
	default:
		return false
	}
	return true
}

// frameCall is one Core call for the framed program. The frame shows its
// progress and why Core refused it.
func (a *boardApp) frameCall(progress, operation string, input any, within time.Duration) {
	t := &a.terminal
	identity, _ := t.framedIdentity()
	if t.acting == identity {
		return
	}
	t.acting, t.dismissed, t.restart = identity, false, nil
	a.submit(progress, func(core *Core) func(*boardApp) {
		_, err := core.APIWithin(operation, input, within)
		return func(a *boardApp) {
			if a.notice = nil; a.terminal.acting == identity {
				a.terminal.acting = ""
			}
			framed, _ := a.terminal.framedIdentity()
			switch {
			case operation == "terminal.reset" && holdsTerminal(err) && framed == identity:
				a.resetFramed() // It changed since the question: ask about what is there now.
			case err != nil:
				a.terminal.restart = &frameRestart{identity: identity, failed: a.noticeNames(refusalText(err.Message))}
			}
			a.refreshWanted = true
			a.terminal.recheck(identity)
		}
	})
}

// openFramedColab opens Colab in the browser.
func (a *boardApp) openFramedColab() {
	opener := a.linkOpener()
	a.submitAct("Opening Colab…", func(core *Core) (string, *SquadError) {
		opened, err := core.JSON("colab", "open")
		if err != nil {
			return "", err
		}
		link, ok := Str(Path(opened, "link"))
		if !ok {
			link, ok = Str(Path(opened, "shortLink"))
		}
		if !ok {
			return "", newError("SQUAD_CORE_INVALID", "Colab gave no link. Start it with: tmt colab serve")
		}
		if err := openLink(link, opener); err != nil {
			return "", newError("SQUAD_LINK_FAILED", err.Error())
		}
		return "Opened Colab in the browser.", nil
	})
}

// renderMemberFrame is the whole board: the header on row 0, the member's
// screen below, then any menu or dialog.
func (a *boardApp) renderMemberFrame(buffer *tui.Buffer) {
	area := buffer.Area
	t := &a.terminal
	t.beginFrame()
	if area.IsEmpty() {
		return
	}
	look := a.look
	framed, _ := t.framedIdentity()
	if seen := t.seen[framed]; seen != nil {
		// Core is asked again with a frame: a still screen needs one too.
		if wait, ok := t.recheckIn(framed, seen, a.nowMS); ok {
			a.clock.changesAt(a.nowMS + uint64(wait.Milliseconds()))
		}
	}
	notice, hasNotice := t.inputNotice(framed)
	if area.Height < 2 || area.Width < 20 {
		a.paintTinyHeader(buffer, tui.NewRect(area.X, area.Y, area.Width, 1), notice, hasNotice)
		return
	}
	name := a.terminalMemberName()
	screenArea := tui.NewRect(area.X, area.Y+1, area.Width, area.Height-1)
	t.area = &screenArea
	view := a.terminalView()
	state := a.framedState()
	denied := view != nil && view.condition.kind == conditionDenied
	if view != nil && view.screen != nil {
		screen := view.screen
		live := view.condition.kind == conditionLive && state.kind == framedLive
		paintProgramCells(buffer, screenArea, screen, !live, look)
		t.paintSelection(buffer, screenArea, screen, look.selection())
		var caret *caretAt
		if live {
			caret = programCaret(screenArea, screen)
		}
		t.caret = caret
		if live && caret == nil {
			paintProgramCursor(buffer, screenArea, screen)
		}
		paintScrolledMark(buffer, screenArea, screen.Scrolled, look)
	} else if state.kind != framedEnded && state.kind != framedStarting && state.kind != framedAsks {
		text := "Looking for " + name + "'s terminal…"
		if view != nil {
			if view.condition.kind == conditionConnecting {
				text = "Connecting to " + name + "'s terminal…"
			} else {
				text = streamOver(view.condition)
			}
		}
		if denied {
			text = "" // The reason stands below, with its command.
		}
		frameSay(buffer, screenArea, text, look)
	}
	over := view != nil && view.condition.ended()
	_, dialogOpen := a.frameDialog()
	if !a.noProgram() && state.kind != framedPaused && !dialogOpen {
		t.endShown, t.lifted = false, false
	}
	switch {
	case a.noProgram():
		a.paintEnded(buffer, screenArea, state, name)
		over, hasNotice = false, false
	case dialogOpen:
		over, hasNotice = false, false // the dialog says it
	case over && hasNotice:
		notice += " " + streamOver(view.condition) + " ⏎ tries again."
	case denied:
		notice = streamOver(view.condition)
	case over:
		notice = streamOver(view.condition) + " ⏎ tries again."
	case !hasNotice && state.failed != "":
		notice, hasNotice = clistyle.MarkFailed.Symbol()+" "+state.failed, true
	}
	if !over && !hasNotice && a.notice != nil && a.notice.text != "" {
		// What a header or menu choice does, until the next key.
		notice, hasNotice = a.notice.text, true
	}
	if over || hasNotice {
		lines := reasonRows(notice, int(screenArea.Width)-1, int(screenArea.Height))
		for index, line := range lines {
			row := tui.NewRect(screenArea.X, screenArea.Bottom()-uint16(len(lines)-index), screenArea.Width, 1)
			buffer.Clear(row)
			frameSay(buffer, row, line, look)
		}
	}
	a.paintFrameHeader(buffer, tui.NewRect(area.X, area.Y, area.Width, 1), name)
	if dialogOpen {
		a.paintFrameDialog(buffer, screenArea, name)
	} else if t.menu != nil {
		a.paintFrameMenu(buffer, screenArea, *t.menu, name)
	}
}

func paintScrolledMark(buffer *tui.Buffer, area tui.Rect, lines int, look Look) {
	if lines == 0 || area.IsEmpty() {
		return
	}
	unit := "lines"
	if lines == 1 {
		unit = "line"
	}
	spans := []tui.Span{tui.StyledSpan(" ↑ scrolled back "+itoa(lines)+" "+unit+" ", look.role(clistyle.RoleAccent)),
		tui.StyledSpan("Shift+End", look.role(clistyle.RoleKeycap)), tui.StyledSpan(" ", look.role(clistyle.RoleAccent))}
	width := 0
	for _, span := range spans {
		width += span.Width()
	}
	if width > int(area.Width) {
		spans = []tui.Span{tui.StyledSpan(" ↑ "+itoa(lines)+" ", look.role(clistyle.RoleAccent))}
		width = spans[0].Width()
	}
	width = min(width, int(area.Width))
	mark := tui.NewRect(area.Right()-uint16(width), area.Y, uint16(width), 1)
	buffer.Clear(mark)
	tui.PaintLeft(buffer, mark, tui.Line{Spans: spans})
}

func (a *boardApp) paintTinyHeader(buffer *tui.Buffer, row tui.Rect, notice string, hasNotice bool) {
	if !hasNotice {
		notice = "Terminal too small"
	}
	look := a.look
	track := look.role(clistyle.RoleTrack)
	buffer.SetStyle(row, track)
	frameSay(buffer, row, notice, look)
	back := a.memberBackLabel()
	width := clistyle.DisplayWidth(back + "  Board")
	if clistyle.DisplayWidth(notice)+1+width <= int(row.Width) {
		hit := tui.NewRect(row.Right()-uint16(width), row.Y, uint16(width), 1)
		tui.PaintLeft(buffer, hit, tui.Line{Spans: []tui.Span{tui.StyledSpan(back, look.role(clistyle.RoleKeycap)),
			tui.StyledSpan("  Board", look.role(clistyle.RoleText).Patch(track))}})
		a.terminal.addHit(hit, frameHit{kind: hitBack})
	}
}

// streamOver is why a stream is over, in a few words.
func streamOver(c condition) string {
	switch c.kind {
	case conditionEvicted:
		if c.eviction == ptyprotocol.EvictionTakenOver {
			return "Another viewer took over this terminal."
		}
		return "This view fell behind and was dropped."
	case conditionRefused:
		reason := [...]string{"different protocol version", "bad handshake", "not the owner", "too many viewers"}[c.refusal]
		return "The terminal would not attach this view (" + reason + ")."
	case conditionLost:
		return "The terminal could not be reached: " + c.lost + "."
	case conditionDenied:
		return c.lost
	}
	return ""
}

type framePiece struct {
	text  string
	style tui.Style
	hit   *frameHit
}

// paintFrameHeader is `▌ name  state  Digest N held   ▾ Members  ▾ Session
// ▾ Checklist N  Colab   …   ctrl-g  Board`.
func (a *boardApp) paintFrameHeader(buffer *tui.Buffer, row tui.Rect, name string) {
	look := a.look
	bar := look.role(clistyle.RoleTrack)
	buffer.SetStyle(row, bar)
	if _, ok := a.framedShell(); ok {
		// A saved terminal's shell: its name and the way back.
		back := a.memberBackLabel()
		width := uint16(clistyle.DisplayWidth(back + "  Board"))
		if row.Width >= width {
			hit := tui.NewRect(row.Right()-width, row.Y, width, 1)
			tui.PaintLeft(buffer, hit, tui.Line{Spans: []tui.Span{tui.StyledSpan(back, look.role(clistyle.RoleKeycap)),
				tui.StyledSpan("  Board", look.role(clistyle.RoleText).Patch(bar))}})
			a.terminal.addHit(hit, frameHit{kind: hitBack})
			title := a.paintFrameReload(buffer, tui.NewRect(row.X, row.Y, satSub16(row.Width, width+1), row.Height))
			tui.PaintLeft(buffer, title, tui.StyledLine(fit("▌ "+name+" · Shell", int(title.Width)), look.role(clistyle.RoleText).Patch(bar)))
		}
		return
	}
	term, _ := a.framedTerm()
	view := a.terminalView()
	frame := a.framedState()
	ended := frame.kind == framedEnded || frame.kind == framedStarting
	operation, waits := tui.Line{}, false
	if identity, ok := a.terminal.framedIdentity(); ok {
		if o := a.operationOf(identity); o != nil && o.state != "done" && o.state != "failed" {
			operation, waits = a.operationState(o, 24)
		}
	}
	connecting := uint32(0)
	switch {
	case view == nil:
		connecting = 1
	case view.condition.kind == conditionConnecting:
		connecting = view.condition.attempt
	}
	state := clistyle.RoleWorking
	switch {
	case term.paused:
		state = clistyle.RoleBlocked
	case ended || term.shell || connecting > 0:
		state = clistyle.RoleMuted
	}
	mark := look.role(state).Patch(bar)
	plain := look.role(clistyle.RoleText).Patch(bar)
	muted := look.role(clistyle.RoleMuted).Patch(bar)
	button := look.role(clistyle.RoleKeycap)
	hit := func(h frameHit) *frameHit { return &h }
	pieces := []framePiece{{"▌", mark, nil}, {" " + name + "  ", plain.WithModifier(tui.ModifierBold), nil}}
	word, atShell := term.tmuxState()
	denied := view != nil && view.condition.kind == conditionDenied
	switch {
	case denied || frame.kind == framedAsks:
		pieces = append(pieces, framePiece{"○ not shown", look.role(clistyle.RoleMuted).Patch(bar), nil})
	case atShell:
		pieces = append(pieces, framePiece{word, look.role(clistyle.RoleBlocked).Patch(bar), nil})
	case term.paused:
		pieces = append(pieces, framePiece{"■ paused ", mark, nil}, framePiece{" Resume ", button, hit(frameHit{kind: hitResume})})
	case frame.kind == framedStarting:
		pieces = append(pieces, framePiece{"◌ starting…", mark, nil})
	case ended && !frame.member:
		pieces = append(pieces, framePiece{"○ ended", mark, nil})
	case ended:
		pieces = append(pieces, framePiece{"○ ended · ", mark, nil},
			framePiece{" Resume ", button, hit(frameHit{kind: hitRelaunch, relaunch: ptyprotocol.RelaunchResume})},
			framePiece{"  ", plain, nil}, framePiece{" New ", button, hit(frameHit{kind: hitRelaunch, relaunch: ptyprotocol.RelaunchNew})})
	case a.terminal.silent != "":
		pieces = append(pieces, framePiece{"◌ no answer · ", mark, nil}, framePiece{" Reset terminal… ", button, hit(frameHit{kind: hitReset})})
	case term.shell:
		pieces = append(pieces, framePiece{"○ shell · ", mark, nil},
			framePiece{" Resume ", button, hit(frameHit{kind: hitRelaunch, relaunch: ptyprotocol.RelaunchResume})},
			framePiece{"  ", plain, nil}, framePiece{" New ", button, hit(frameHit{kind: hitRelaunch, relaunch: ptyprotocol.RelaunchNew})})
	case waits && connecting == 0:
		pieces = append(pieces, framePiece{lineText(operation), operation.Style.Patch(bar), nil})
	case connecting > 1:
		pieces = append(pieces, framePiece{"◌ reconnecting…", mark, nil})
	case connecting == 1:
		pieces = append(pieces, framePiece{"◌ connecting…", mark, nil})
	default:
		pieces = append(pieces, framePiece{"● connected", mark, nil})
	}
	pieces = append(pieces, framePiece{"  Digest " + itoa(int(a.framedDigestHeld())) + " held   ", muted, nil})
	for _, each := range []struct {
		label string
		menu  frameMenu
	}{{"▾ Members", menuMembers}, {"▾ Session", menuSession}, {strings.TrimRight("▾ Checklist "+a.framedChecklistOpen(), " "), menuChecklist}} {
		style := plain
		if a.terminal.menu != nil && *a.terminal.menu == each.menu {
			style = look.selection()
		}
		pieces = append(pieces, framePiece{each.label, style, hit(frameHit{kind: hitMenu, menu: each.menu})}, framePiece{"  ", plain, nil})
	}
	pieces = append(pieces, framePiece{"Colab", plain.WithModifier(tui.ModifierUnderlined), hit(frameHit{kind: hitColab})})
	back := a.memberBackLabel()
	right := back + "  Board "
	rightWidth := uint16(clistyle.DisplayWidth(right))
	limit := satSub16(a.paintFrameReload(buffer, tui.NewRect(row.X, row.Y, satSub16(row.Width, rightWidth), 1)).Right(), 1)
	x := row.X
	for _, piece := range pieces {
		width := uint16(clistyle.DisplayWidth(piece.text))
		if x+width > limit {
			break
		}
		buffer.SetString(x, row.Y, piece.text, piece.style)
		if piece.hit != nil {
			a.terminal.addHit(tui.NewRect(x, row.Y, width, 1), *piece.hit)
		}
		x += width
	}
	at := satSub16(row.Right(), rightWidth)
	buffer.SetString(at, row.Y, right, plain)
	buffer.SetString(at, row.Y, back, look.role(clistyle.RoleKeycap))
	a.terminal.addHit(tui.NewRect(at, row.Y, rightWidth, 1), frameHit{kind: hitBack})
}

// paintFrameReload says before the back key that a reload waits until the
// person leaves the terminal, and returns what is left of the header.
func (a *boardApp) paintFrameReload(buffer *tui.Buffer, header tui.Rect) tui.Rect {
	note := reloadWaiting + " · "
	width := uint16(clistyle.DisplayWidth(note))
	if a.reloadWaiting() == "" || header.Width < width {
		return header
	}
	header.Width -= width
	buffer.SetString(header.Right(), header.Y, note, a.look.role(clistyle.RoleMuted).Patch(a.look.role(clistyle.RoleTrack)))
	return header
}

// overlayLines owns every cell of area: wide neighbours cut at its edges
// blank, the area resets, then the lines paint (view.rs overlay_lines).
func overlayLines(buffer *tui.Buffer, area tui.Rect, lines []tui.Line) {
	area = area.Intersect(buffer.Area)
	for y := area.Y; y < area.Bottom(); y++ {
		if area.X > buffer.Area.X && clistyle.DisplayWidth(buffer.At(area.X-1, y).Symbol) > 1 {
			buffer.At(area.X-1, y).SetSymbol(" ")
		}
		if area.Right() < buffer.Area.Right() && clistyle.DisplayWidth(buffer.At(area.Right()-1, y).Symbol) > 1 {
			buffer.At(area.Right(), y).SetSymbol(" ")
		}
		for x := area.X; x < area.Right(); x++ {
			buffer.At(x, y).Reset()
		}
	}
	for row, line := range lines {
		if row >= int(area.Height) {
			break
		}
		tui.PaintLeft(buffer, tui.NewRect(area.X, area.Y+uint16(row), area.Width, 1), line)
	}
}

// boxed is a titled box over the screen whose body fills its rows from the
// top; returns the inside.
func boxed(buffer *tui.Buffer, look Look, area tui.Rect, title string, body []tui.Line) tui.Rect {
	border := look.role(clistyle.RoleMuted)
	fill := look.conversation()
	inner := int(satSub16(area.Width, 4))
	title = strings.TrimRight(fit(" "+title, max(inner-1, 0)), " ") + " "
	lines := []tui.Line{{Spans: []tui.Span{tui.StyledSpan("┌─", border), tui.StyledSpan(title, look.role(clistyle.RoleText)),
		tui.StyledSpan(strings.Repeat("─", max(inner+1-clistyle.DisplayWidth(title), 0)), border), tui.StyledSpan("┐", border)}}}
	rows := int(satSub16(area.Height, 2))
	for index := range rows {
		var line tui.Line
		if index < len(body) {
			line = body[index]
		}
		spans := []tui.Span{tui.StyledSpan("│ ", border)}
		used := 0
		for _, span := range line.Spans {
			used += span.Width()
			span.Style = line.Style.Patch(span.Style)
			spans = append(spans, span)
		}
		spans = append(spans, tui.StyledSpan(strings.Repeat(" ", max(inner-used, 0)), fill), tui.StyledSpan(" │", border))
		lines = append(lines, tui.Line{Spans: spans})
	}
	lines = append(lines, tui.StyledLine("└"+strings.Repeat("─", inner+2)+"┘", border))
	overlayLines(buffer, area, lines)
	return tui.NewRect(area.X+2, area.Y+1, satSub16(area.Width, 4), satSub16(area.Height, 2))
}

// boxRow is left, then right against the edge, the whole width in style.
func boxRow(left, right string, width int, style tui.Style) tui.Line {
	left = fit(left, max(width-(clistyle.DisplayWidth(right)+1), 0))
	gap := max(width-(clistyle.DisplayWidth(left)+clistyle.DisplayWidth(right)), 0)
	return tui.StyledLine(left+strings.Repeat(" ", gap)+right, style)
}

// refusalText is Core's reason on one line, which can end with what a program
// said, in its colours.
func refusalText(reason string) string { return singleLine(stripANSI(reason)) }

// reasonRows wraps a reason onto as many rows as it needs. Its end says what
// went wrong, so that is what stays when room is short.
func reasonRows(reason string, width, room int) []string {
	if reason == "" || width < 1 {
		return nil
	}
	var rows []string
	for _, line := range wrapStyled(tui.RawLine(reason), width) {
		rows = append(rows, lineText(line))
	}
	if room = max(room, 1); len(rows) > room {
		rows = rows[len(rows)-room:]
		rows[0] = "…" + rows[0]
	}
	return rows
}

// paintFrameDialog draws the question about what would end, or the paused
// member's choices.
func (a *boardApp) paintFrameDialog(buffer *tui.Buffer, screen tui.Rect, name string) {
	look := a.look
	title, text := "Member paused", name+" got Ctrl-Z and is paused. Resume lets it run again."
	if _, refused := a.terminal.inputNotice(*a.terminal.framed); refused {
		text = cardGlyph{a.asciiGlyphs}.pick("◆", "*") + " Not sent: " + name + " is paused. Resume lets it run again."
	}
	choices, _ := a.frameDialog()
	ask := a.terminal.ask
	if ask != nil {
		title, text = ask.title, ask.text
	}
	a.terminal.showEnd()
	_, reason := a.frameRestarting(*a.terminal.framed)
	if reason == "" && a.notice != nil {
		reason = a.notice.text
	}
	width := min(uint16(64), satSub16(screen.Width, 2))
	said := []string{text}
	if ask != nil {
		// The question names what ends, so it is never cut to one row.
		said, reason = reasonRows(text, int(satSub16(width, 5)), max(int(screen.Height)-len(choices)-5, 1)), ""
	}
	notice := reasonRows(reason, int(satSub16(width, 4)), int(screen.Height)-len(choices)-6)
	height := min(uint16(len(choices)+5+len(said)+len(notice)), screen.Height)
	if width < 24 || height < 6 {
		return
	}
	area := tui.NewRect(screen.X+(screen.Width-width)/2, screen.Y+(screen.Height-height)/2, width, height)
	inner := int(width - 4)
	muted := look.role(clistyle.RoleMuted)
	cursor := min(a.terminal.cursor, len(choices)-1)
	var body []tui.Line
	for _, line := range said {
		body = append(body, boxRow(line, "", inner, muted))
	}
	body = append(body, tui.Line{})
	for index, choice := range choices {
		style := look.role(clistyle.RoleText)
		mark := " "
		if index == cursor {
			style, mark = look.selection(), "›"
		}
		cap := ""
		switch {
		case choice.hit.kind == hitBack:
			cap = a.memberBackLabel()
		case ask != nil && index == cursor, ask == nil && index == 0:
			cap = "⏎"
		}
		body = append(body, boxRow(mark+" "+choice.label, cap+" ", inner, style))
	}
	if notice != nil {
		body = append(body, tui.Line{})
	}
	for _, line := range notice {
		body = append(body, boxRow(line, "", inner, muted))
	}
	rows := int(height - 2)
	for len(body) < rows-1 {
		body = append(body, tui.Line{})
	}
	body = append(body[:max(rows-1, 0)], boxRow("↑↓ select · ⏎ choose · Esc close (the header works too)", "", inner, muted))
	inside := boxed(buffer, look, area, title, body)
	for index, choice := range choices {
		if y := inside.Y + uint16(len(said)+1+index); y < inside.Bottom() {
			a.terminal.addHit(tui.NewRect(inside.X, y, inside.Width, 1), choice.hit)
		}
	}
	a.terminal.addHit(tui.NewRect(area.Right()-3, area.Y, 3, 1), frameHit{kind: hitDismiss})
}

func (a *boardApp) paintFrameMenu(buffer *tui.Buffer, screen tui.Rect, menu frameMenu, name string) {
	look := a.look
	entries := a.menuEntries(menu)
	title := [...]string{"Members", "Session", "Checklist · " + name}[menu]
	width := min(uint16(46), screen.Width)
	height := min(uint16(len(entries))+3, screen.Height)
	if width < 8 || height < 4 {
		return
	}
	anchor, ok := a.terminal.menuAnchor(menu)
	if !ok {
		anchor = screen.X
	}
	anchor = min(anchor, satSub16(screen.Right(), width))
	area := tui.NewRect(anchor, screen.Y, width, height)
	inner := int(width - 4)
	rows := int(height - 2)
	var body []tui.Line
	for index, entry := range entries {
		if index >= rows-1 {
			break
		}
		body = append(body, a.menuLine(entry, index == a.terminal.cursor, inner))
	}
	for len(body) < rows-1 {
		body = append(body, tui.Line{})
	}
	body = append(body, boxRow("↑↓ select · ⏎ choose · Esc close", "", inner, look.role(clistyle.RoleMuted)))
	inside := boxed(buffer, look, area, title, body)
	for index, entry := range entries {
		if y := inside.Y + uint16(index); entry.hit != nil && y < satSub16(inside.Bottom(), 1) {
			a.terminal.addHit(tui.NewRect(inside.X, y, inside.Width, 1), *entry.hit)
		}
	}
}

// menuLine is one menu row width cells wide: the highlight mark, a state
// dot or ☐, the words, and the row's key against the edge.
func (a *boardApp) menuLine(entry frameMenuRow, selected bool, width int) tui.Line {
	look := a.look
	switch entry.kind {
	case frameMenuDivider:
		return tui.StyledLine(strings.Repeat("─", width), look.role(clistyle.RoleMuted))
	case frameMenuNote:
		return boxRow("  "+entry.label, "", width, look.role(clistyle.RoleDim))
	}
	style := look.role(clistyle.RoleText)
	switch {
	case entry.hit == nil:
		style = look.role(clistyle.RoleDim)
	case selected:
		style = look.selection()
	}
	lead := "  "
	if selected {
		lead = "› "
	}
	spans := []tui.Span{tui.StyledSpan(lead, style)}
	switch {
	case entry.state != nil:
		colour := look.role(activityRole(*entry.state))
		if *entry.state == "blocked" {
			colour = look.role(clistyle.RoleBlocked)
		}
		spans = append(spans, tui.StyledSpan(stateGlyph(entry.state, a.glyphs()), style.Patch(colour)), tui.StyledSpan(" ", style))
	case entry.open:
		spans = append(spans, tui.StyledSpan("☐ ", style))
	}
	key := ""
	if entry.key != "" {
		key = entry.key + " "
	}
	used := 0
	for _, span := range spans {
		used += span.Width()
	}
	label := fit(entry.label, max(width-(used+clistyle.DisplayWidth(key)+1), 0))
	gap := max(width-(used+clistyle.DisplayWidth(label)+clistyle.DisplayWidth(key)), 0)
	return tui.Line{Spans: append(spans, tui.StyledSpan(label, style), tui.StyledSpan(strings.Repeat(" ", gap), style), tui.StyledSpan(key, style))}
}

func frameSay(buffer *tui.Buffer, area tui.Rect, text string, look Look) {
	if area.IsEmpty() {
		return
	}
	tui.PaintLeft(buffer, tui.NewRect(area.X, area.Y, area.Width, 1), tui.StyledLine(fit(text, int(area.Width)), look.role(clistyle.RoleMuted)))
}

// programCaret is where the real cursor goes while typing, when inside area.
func programCaret(area tui.Rect, screen *programScreen) *caretAt {
	if screen.Caret == nil || screen.Caret.Column >= area.Width || screen.Caret.Row >= area.Height {
		return nil
	}
	return &caretAt{x: area.X + screen.Caret.Column, y: area.Y + screen.Caret.Row, shown: screen.Cursor != nil}
}

// paintProgramCursor reverses the program's cursor cell, when it shows one.
func paintProgramCursor(buffer *tui.Buffer, area tui.Rect, screen *programScreen) {
	if c := screen.Cursor; c != nil && c.Column < area.Width && c.Row < area.Height {
		buffer.At(area.X+c.Column, area.Y+c.Row).Modifier ^= tui.ModifierReversed
	}
}

// paintProgramCells paints the program's cells in area: a bigger screen is
// cut, a smaller one leaves the rest blank, and a wide character that would
// straddle the edge is not drawn.
func paintProgramCells(buffer *tui.Buffer, area tui.Rect, screen *programScreen, dim bool, look Look) {
	span := func(wide bool) uint16 {
		if wide {
			return 2
		}
		return 1
	}
	for row := uint16(0); row < min(screen.Rows, area.Height); row++ {
		limit := min(screen.Cols, area.Width)
		for column := uint16(0); column < limit; {
			cell, ok := screen.Cell(column, row)
			if !ok || column+span(cell.Wide) > limit {
				break
			}
			// Equal neighbours are drawn as one run.
			var text strings.Builder
			end := column
			for end < limit {
				next, ok := screen.Cell(end, row)
				if !ok || next.Attributes != cell.Attributes || end+span(next.Wide) > limit {
					break
				}
				if !next.Continuation {
					if next.Text == "" {
						text.WriteByte(' ')
					} else {
						text.WriteString(next.Text)
					}
				}
				end += span(next.Wide)
			}
			style := tui.ForeignStyle(tui.CellAttr(cell.Attributes), look.Depth)
			if dim {
				style = style.WithModifier(tui.ModifierDim)
			}
			buffer.SetString(area.X+column, area.Y+row, text.String(), style)
			column = max(end, column+1)
		}
	}
}
