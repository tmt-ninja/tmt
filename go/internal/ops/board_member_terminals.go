package ops

import (
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// A built-in member's extra terminals on the board (board/member_terminals):
// login shells Core opens under the member. Core keeps no record of an
// ended terminal; the board keeps the row it last saw, greyed as ended, for
// this session only. Every Core call joins with the action lane.

// terminalRow is one terminal row under a member.
type terminalRow struct {
	id string
	// number is "Terminal N", per member in the order the board saw them.
	number        int
	socket        string
	busy, ended   bool
	shell         *string
	program, name *string
}

func (r *terminalRow) title() string {
	if r.name != nil {
		return *r.name
	}
	return "Terminal " + itoa(r.number)
}

// state is the word shown for the terminal (#7189).
func (r *terminalRow) state() string {
	switch {
	case r.ended:
		return "ended"
	case r.busy:
		return "running"
	}
	return "idle"
}

// listedTerminal is one terminal as Core lists it.
type listedTerminal struct {
	id, socket           string
	busy                 bool
	createdMS            uint64
	shell, program, name *string
}

type terminalList struct {
	terminals   []listedTerminal
	unavailable bool
	failed      *string
}

type terminalMember struct {
	rows                    []terminalRow
	numbered                int
	listedMS, unavailableMS *uint64
}

// terminalSurface is where a frame painted a terminal's screen.
type terminalSurface struct {
	id   string
	area tui.Rect
}

type memberTerminals struct {
	members map[string]*terminalMember
	// typing: keys go to this terminal in the right panel until the back key.
	typing *string
	// opening is the member whose new terminal gets the keys once it is there.
	opening *string
	// lost says where the keys went when their terminal closed. They run
	// nothing until Esc.
	lost  string
	panel *struct {
		id   string
		area tui.Rect
	}
	// surface is the panel screen this frame painted.
	surface *terminalSurface
	// queued is what the person asked for, in order; out: a job is with the lane.
	queued []terminalTask
	out    bool
	// automatic lists on its own (off in fixtures); swept: the list of every member was asked.
	automatic, swept bool
}

func (m *memberTerminals) rows(identity string) []terminalRow {
	if member := m.members[identity]; member != nil {
		return member.rows
	}
	return nil
}

func (m *memberTerminals) row(identity, terminal string) *terminalRow {
	if member := m.members[identity]; member != nil {
		for index := range member.rows {
			if member.rows[index].id == terminal {
				return &member.rows[index]
			}
		}
	}
	return nil
}

// find is the member and row of terminal, wherever it is listed.
func (m *memberTerminals) find(terminal string) (string, *terminalRow) {
	ids := make([]string, 0, len(m.members))
	for id := range m.members {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if row := m.row(id, terminal); row != nil {
			return id, row
		}
	}
	return "", nil
}

func (m *memberTerminals) member(identity string) *terminalMember {
	if m.members == nil {
		m.members = map[string]*terminalMember{}
	}
	if m.members[identity] == nil {
		m.members[identity] = &terminalMember{}
	}
	return m.members[identity]
}

// listed applies one member's `terminal.list` answer.
func (m *memberTerminals) listed(identity string, list terminalList, nowMS uint64) {
	member := m.member(identity)
	switch {
	case list.unavailable:
		// The member is closed or unbound: nothing it owned is shown.
		member.rows, member.listedMS, member.unavailableMS = nil, &nowMS, &nowMS
	case list.failed != nil:
		member.listedMS = &nowMS
	default:
		listed := append([]listedTerminal(nil), list.terminals...)
		sort.Slice(listed, func(i, j int) bool {
			if listed[i].createdMS != listed[j].createdMS {
				return listed[i].createdMS < listed[j].createdMS
			}
			return listed[i].id < listed[j].id
		})
		member.listedMS, member.unavailableMS = &nowMS, nil
		for index := range member.rows {
			row := &member.rows[index]
			row.ended = true
			for _, terminal := range listed {
				if terminal.id == row.id {
					row.ended = false
				}
			}
			if row.ended {
				row.name = nil
			}
		}
		for _, terminal := range listed {
			m.add(identity, terminal)
		}
	}
}

func (m *memberTerminals) add(identity string, terminal listedTerminal) {
	member := m.member(identity)
	for index := range member.rows {
		if row := &member.rows[index]; row.id == terminal.id {
			row.busy, row.ended, row.program, row.name = terminal.busy, false, terminal.program, terminal.name
			if terminal.shell != nil {
				row.shell = terminal.shell
			}
			return
		}
	}
	member.numbered++
	member.rows = append(member.rows, terminalRow{id: terminal.id, number: member.numbered, socket: terminal.socket,
		busy: terminal.busy, shell: terminal.shell, program: terminal.program, name: terminal.name})
}

// terminalTarget is the selection target of one terminal row under its member.
func terminalTarget(member OpsTarget, terminal string) (OpsTarget, bool) {
	if member.Kind != TargetMember {
		return OpsTarget{}, false
	}
	target := member
	target.Kind, target.Terminal = TargetTerminal, terminal
	return target, true
}

// selectedTerminal is the selected terminal row, with its member.
func (a *boardApp) selectedTerminal() (string, *terminalRow) {
	target := a.workspace.Selected
	if target == nil || target.Kind != TargetTerminal {
		return "", nil
	}
	return target.Identity, a.terminals.row(target.Identity, target.Terminal)
}

// present: target still has its row in the tree, or would have it unfolded.
// The roster knows members and squads, the terminal lists know the rest.
func (a *boardApp) present(roster *OpsRoster, target OpsTarget) bool {
	switch target.Kind {
	case TargetTerminal:
		member := target
		member.Kind, member.Terminal = TargetMember, ""
		return roster.contains(member) && a.terminals.row(target.Identity, target.Terminal) != nil
	case TargetSavedTerminal:
		return slices.ContainsFunc(a.saved.rows, func(row savedRow) bool { return row.terminalID == target.Terminal })
	case TargetLocalTerminals:
		return a.saved.moving != nil || slices.ContainsFunc(a.saved.rows, func(row savedRow) bool { return row.placement.kind == TargetLocalTerminals })
	}
	return roster.contains(target)
}

// keepSelection holds the selection on its row through a refresh. A member
// that moved keeps it, and so does the member of a terminal that is gone.
func (a *boardApp) keepSelection(roster *OpsRoster) {
	selected := a.workspace.Selected
	if selected == nil || !roster.complete() || a.present(roster, *selected) {
		return
	}
	typing := a.typingSelected()
	a.workspace.Selected = nil
	if kind := selected.Kind; kind == TargetMember || kind == TargetTerminal {
		places := []OpsTarget{memberTarget(nil, selected.Identity)}
		for _, squad := range roster.Squads {
			places = append(places, memberTarget(&squad.RoomID, selected.Identity))
		}
		for _, target := range append([]OpsTarget{*selected}, places...) {
			target.Kind, target.Terminal = kind, selected.Terminal
			if !a.present(roster, target) {
				target.Kind, target.Terminal = TargetMember, ""
			}
			if a.present(roster, target) {
				a.workspace.Selected = &target
				break
			}
		}
	}
	if typing && !a.typingSelected() {
		a.loseTyping("The terminal you typed into is gone.")
	}
}

// withTerminalRows puts each member's terminal rows under its row, unless folded.
func (a *boardApp) withTerminalRows(rows []OpsTreeRow) []OpsTreeRow {
	if len(a.terminals.members) == 0 {
		return rows
	}
	spliced := make([]OpsTreeRow, 0, len(rows))
	for _, row := range rows {
		spliced = append(spliced, row)
		if row.Target.Kind != TargetMember || a.workspace.FoldedMembers[row.Target] {
			continue
		}
		for index := range a.terminals.rows(row.Target.Identity) {
			terminal := &a.terminals.rows(row.Target.Identity)[index]
			target, _ := terminalTarget(row.Target, terminal.id)
			state := terminal.state()
			spliced = append(spliced, OpsTreeRow{Target: target, Title: terminal.title(), Depth: row.Depth + 1, State: &state, Observation: row.Observation})
		}
	}
	return spliced
}

// wantedTerminalStream is the terminal stream the board keeps open when it
// is one of these terminals: the live one selected in the list.
func (a *boardApp) wantedTerminalStream() (string, streamAddress, bool) {
	if shell, ok := a.framedShell(); ok {
		return shell.address.pane, shell.address, true
	}
	if a.isFramed() {
		framed, _ := a.terminal.framedIdentity()
		if !strings.HasPrefix(framed, "term_") {
			return "", streamAddress{}, false
		}
		_, row := a.terminals.find(framed)
		if row == nil {
			return "", streamAddress{}, false
		}
		return framed, streamAddress{socket: row.socket, pane: framed}, true
	}
	_, row := a.selectedTerminal()
	if row == nil || row.ended && a.terminal.view(row.id) == nil {
		return "", streamAddress{}, false
	}
	// The last screen of one that ended stays while its row is selected.
	return row.id, streamAddress{socket: row.socket, pane: row.id}, true
}

// terminalEnded: Core no longer lists it, or its stream told its end.
func (a *boardApp) terminalEnded(row *terminalRow) bool {
	if row == nil || row.ended {
		return row != nil
	}
	view := a.terminal.view(row.id)
	return view != nil && view.condition.kind == conditionExited
}

func (a *boardApp) canTypeInTerminal(row *terminalRow) bool {
	view := a.terminal.view(row.id)
	return !row.ended && view != nil && view.condition.kind == conditionLive
}

// terminalType types into the selected terminal in the right panel.
func (a *boardApp) terminalType() {
	_, row := a.selectedTerminal()
	switch {
	case row == nil:
	case a.terminalEnded(row):
		a.say("This terminal has ended; x removes it.")
	default:
		id := row.id
		a.terminals.typing, a.terminals.lost = &id, ""
		if !a.canTypeInTerminal(row) && !a.typingConnects() {
			a.terminals.typing = nil
			a.say("You can type when the terminal is ready.")
			return
		}
		a.focus = 1
	}
}

const programColumns = 24

func programLabel(program string) string {
	return fit(program, min(programColumns, clistyle.DisplayWidth(program)))
}

// terminalClose closes the selected terminal, asking first while a program
// runs; an ended row is only dropped.
func (a *boardApp) terminalClose() {
	identity, row := a.selectedTerminal()
	if row == nil {
		return
	}
	if a.terminalEnded(row) {
		row.ended = true
		a.terminals.forget(identity, row.id)
		a.selectMemberOf(identity)
		return
	}
	if row.busy {
		a.askTerminalClose(identity, row.id)
		return
	}
	a.terminals.close(identity, row.id, false)
}

// askTerminalClose asks before a close ends the program in a terminal. Core can
// find one that the board's last list did not show.
func (a *boardApp) askTerminalClose(identity, id string) {
	member := a.terminals.members[identity]
	if member == nil {
		return
	}
	at := slices.IndexFunc(member.rows, func(row terminalRow) bool { return row.id == id })
	if at < 0 {
		return
	}
	row := member.rows[at]
	if a.overlayOpen() {
		a.say("Not closed: a program runs in " + row.title() + ". Close it again to end both.")
		return
	}
	line := "A program is still running. Closing ends it."
	if row.program != nil {
		line = "A program is still running (" + programLabel(*row.program) + "). Closing ends it."
	}
	a.confirmWith("Close "+row.title()+"?", []string{line}, "Close", false, func(a *boardApp) {
		a.terminals.close(identity, id, true)
	})
}

// renderTerminalPanel is the right panel while a terminal row is selected:
// the title rule, a status line, the live terminal and one footer line.
func (a *boardApp) renderTerminalPanel(buffer *tui.Buffer, area tui.Rect) {
	look := a.look
	identity, row := a.selectedTerminal()
	if row == nil || area.IsEmpty() {
		return
	}
	view, ended := a.terminal.view(row.id), a.terminalEnded(row)
	waiting := ""
	switch {
	case ended:
	case view != nil && view.condition.kind == conditionConnecting && view.condition.attempt > 1:
		waiting = "Reconnecting"
	case view != nil && view.condition.kind == conditionConnecting, view == nil:
		waiting = "Connecting"
	}
	notice, hasNotice := a.terminal.inputNotice(row.id)
	a.terminal.caret = nil
	member := "agent"
	if snapshot := a.snapshot(); snapshot != nil {
		if found, ok := snapshot.Roster.Members[identity]; ok {
			member = found.Name
		}
	}
	title := member + " · " + row.title()
	if directory, ok := a.memberDirectory(identity); ok {
		title += " · " + directory
	}
	if area.Height < 4 {
		if waiting == "" {
			return
		}
		text := waiting + " · " + title
		if hasNotice {
			text = notice
		}
		paintSectionRule(buffer, tui.NewRect(area.X, area.Y, area.Width, 1), text, tui.Line{}, false, look)
		return
	}
	a.terminals.panel = &struct {
		id   string
		area tui.Rect
	}{row.id, area}
	typing := a.terminals.typing != nil && *a.terminals.typing == row.id
	note := tui.Line{}
	if typing {
		note = tui.Line{Spans: []tui.Span{tui.RawSpan("typing")}, Style: look.role(clistyle.RoleText)}
	}
	paintSectionRule(buffer, tui.NewRect(area.X, area.Y, area.Width, 1), title, note, typing, look)
	screenArea := tui.NewRect(area.X, area.Y+2, area.Width, area.Height-3)
	status := tui.NewRect(area.X, area.Y+1, area.Width, 1)
	footer := tui.NewRect(area.X, area.Bottom()-1, area.Width, 1)
	state := waiting
	switch {
	case ended:
		state = "ended"
	case state == "":
		state = row.state()
	}
	shell := "shell"
	if row.shell != nil {
		shell = *row.shell
	}
	muted := func(area tui.Rect, text string) {
		tui.PaintLeft(buffer, area, tui.StyledLine(fit(text, int(area.Width)), look.role(clistyle.RoleMuted)))
	}
	muted(status, " "+shell+" · "+state+" · "+itoa(int(screenArea.Width))+"×"+itoa(int(screenArea.Height)))
	if !ended {
		a.terminal.area = &screenArea
	}
	var screen *programScreen
	if view != nil {
		screen = view.screen
	}
	if screen != nil {
		live := !ended && view.condition.kind == conditionLive
		paintProgramCells(buffer, screenArea, screen, !live, look)
		a.terminals.surface = &terminalSurface{id: row.id, area: screenArea}
		a.terminal.paintSelection(buffer, screenArea, screen, look.selection())
		paintScrolledMark(buffer, screenArea, screen.Scrolled, look)
		if typing && live {
			caret := programCaret(screenArea, screen)
			a.terminal.caret = caret
			if caret == nil {
				paintProgramCursor(buffer, screenArea, screen)
			}
		}
	} else {
		text := " " + waiting + " to " + row.title() + "…"
		if ended {
			text = " " + row.title() + " ended."
		}
		tui.PaintLeft(buffer, tui.NewRect(screenArea.X, screenArea.Y, screenArea.Width, 1), tui.StyledLine(text, look.role(clistyle.RoleMuted)))
	}
	words := ""
	switch {
	case ended && typing:
		words = " " + row.title() + " ended · Esc back to the list"
		if hasNotice {
			words = " Not sent:" + words
		}
	case ended:
		words = " " + row.title() + " ended · x removes it"
	case hasNotice:
		words = " " + notice
	case typing:
		words = " Typing into " + row.title()
	case waiting != "":
		words = " z full screen"
	default:
		words = " " + row.title() + " live · click to type · ⏎ type in · z full screen"
	}
	muted(footer, words)
}

// memberDirectory is the member's working directory, home as `~`.
func (a *boardApp) memberDirectory(identity string) (string, bool) {
	snapshot := a.snapshot()
	if snapshot == nil {
		return "", false
	}
	for target, row := range snapshot.Rows {
		if target.Kind != TargetMember || target.Identity != identity {
			continue
		}
		cwd, ok := Str(Path(row, "pane", "cwd"))
		if !ok {
			continue
		}
		if home := invoke.Getenv("HOME"); home != "" {
			if rest, found := strings.CutPrefix(cwd, home); found && (rest == "" || strings.HasPrefix(rest, "/")) {
				return "~" + rest, true
			}
		}
		return cwd, true
	}
	return "", false
}

// paintTerminalRow is a terminal row in the Agents tree (tree_row.rs
// paint_terminal): its branch, the ›_ marker, its title and its state.
func paintTerminalRow(buffer *tui.Buffer, area tui.Rect, slots []fieldSlot, source *OpsTreeRow, ended bool, status *string, last, trunk, selected bool, look Look) {
	base := look.selected(selected, look.role(clistyle.RoleText))
	for y := area.Y; y < area.Bottom(); y++ {
		tui.PaintLeft(buffer, tui.NewRect(area.X, y, area.Width, 1), tui.StyledLine(strings.Repeat(" ", int(area.Width)), base))
	}
	muted := look.selected(selected, look.role(clistyle.RoleMuted))
	if selected && !base.HasBg {
		muted = muted.WithModifier(tui.ModifierDim)
	}
	name := muted
	if ended {
		name = muted.WithModifier(tui.ModifierDim)
	}
	branchEnd := "├ "
	if last {
		branchEnd = "└ "
	}
	for _, slot := range slots {
		cell := tui.NewRect(slot.rect.X, area.Y, slot.rect.Width, min(area.Height, 1)).Intersect(area)
		if cell.IsEmpty() {
			continue
		}
		var line tui.Line
		switch slot.field {
		case FieldAgent:
			var branch string
			if status != nil {
				branch = strings.Repeat("  ", min(source.Depth, int(cell.Width)/2)) + branchEnd
			} else {
				indent := strings.Repeat("  ", min(max(source.Depth-2, 0), int(satSub16(cell.Width, 11))/2))
				stem := "    "
				if trunk {
					stem = "  │ "
				}
				branch = indent + stem + branchEnd
			}
			const marker = "›_ "
			width := max(int(cell.Width)-(1+clistyle.DisplayWidth(branch)+clistyle.DisplayWidth(marker)), 0)
			line = tui.Line{Spans: []tui.Span{tui.StyledSpan(" ", muted), tui.StyledSpan(branch, muted), tui.StyledSpan(marker, muted), tui.StyledSpan(fit(source.Title, width), name)}}
		case FieldState:
			word := "running"
			switch {
			case status != nil:
				word = *status
			case ended:
				word = "ended"
			}
			line = tui.StyledLine(word, name)
		default:
			continue
		}
		tui.PaintLeft(buffer, cell, line)
	}
}

// typingSelectedTerminal: keys go to the selected terminal in the right panel.
func (a *boardApp) typingSelectedTerminal() bool {
	_, row := a.selectedTerminal()
	return row != nil && a.terminals.typing != nil && *a.terminals.typing == row.id
}

// all is every listed row with its member, members in id order.
func (m *memberTerminals) all() []struct {
	identity string
	row      *terminalRow
} {
	var rows []struct {
		identity string
		row      *terminalRow
	}
	ids := make([]string, 0, len(m.members))
	for id := range m.members {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		for index := range m.members[id].rows {
			rows = append(rows, struct {
				identity string
				row      *terminalRow
			}{id, &m.members[id].rows[index]})
		}
	}
	return rows
}

// terminalLabel is "member > name" for a listed terminal that has not ended.
func (a *boardApp) terminalLabel(terminal string) (string, bool) {
	identity, row := a.terminals.find(terminal)
	if row == nil || row.ended {
		return "", false
	}
	member, ok := a.references.agents[identity]
	if !ok {
		return "", false
	}
	return sanitize(member.name) + " > " + sanitize(row.title()), true
}

// syncTerminalLinks copies live terminal labels into the held inventory, so
// a transcript names each tmt/terminal/<id> (mentions.rs).
func (a *boardApp) syncTerminalLinks() {
	links := map[string]terminalLink{}
	ended := map[string]bool{}
	for _, entry := range a.terminals.all() {
		if label, ok := a.terminalLabel(entry.row.id); ok {
			links[entry.row.id] = terminalLink{identity: entry.identity, label: label}
		}
		if entry.row.ended {
			ended[entry.row.id] = true
		}
	}
	if !maps.Equal(links, a.references.terminals) || !maps.Equal(ended, a.references.endedTerminals) {
		a.references.terminals, a.references.endedTerminals = links, ended
		a.references.generation++
	}
}

// terminalCandidateID prefixes a member terminal mention candidate; its fold
// is labelled `member > name`.
const terminalCandidateID = "terminal:"

// terminalCandidates is one candidate per live member terminal.
func (a *boardApp) terminalCandidates() []tui.Candidate {
	if !a.messageField() {
		return nil
	}
	var candidates []tui.Candidate
	for _, entry := range a.terminals.all() {
		if label, ok := a.terminalLabel(entry.row.id); ok {
			candidates = append(candidates, tui.Candidate{ID: terminalCandidateID + entry.row.id, Kind: "terminal", Label: label,
				Insertion: terminalReference + entry.row.id})
		}
	}
	return candidates
}
