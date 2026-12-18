package ops

import (
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Saved terminals (standalone/saved.rs): a kept Run result is a tree row
// under Local, a squad or a member, with its output previewed beside it;
// m moves it, r runs it again and x removes it, each guarded by its
// revision. Its full output page and its shell join with the Run pages.

type savedPlacement struct {
	kind     targetKind // TargetLocalTerminals, TargetSquad or TargetMember
	room     string
	hasRoom  bool
	identity string
}

func parseSavedPlacement(value any) (savedPlacement, bool) {
	kind, _ := Str(Path(value, "kind"))
	switch kind {
	case "local":
		return savedPlacement{kind: TargetLocalTerminals}, true
	case "room":
		room, ok := Str(Path(value, "roomId"))
		return savedPlacement{kind: TargetSquad, room: room}, ok
	case "member":
		identity, ok := Str(Path(value, "identityId"))
		room, hasRoom := Str(Path(value, "roomId"))
		return savedPlacement{kind: TargetMember, identity: identity, room: room, hasRoom: hasRoom}, ok
	}
	return savedPlacement{}, false
}

func (p savedPlacement) document() *Object {
	switch p.kind {
	case TargetSquad:
		return Obj("kind", "room", "roomId", p.room)
	case TargetMember:
		var room any
		if p.hasRoom {
			room = p.room
		}
		return Obj("kind", "member", "identityId", p.identity, "roomId", room)
	}
	return Obj("kind", "local")
}

func (p savedPlacement) target() OpsTarget {
	switch p.kind {
	case TargetSquad:
		return squadTarget(p.room)
	case TargetMember:
		return OpsTarget{Kind: TargetMember, Identity: p.identity, Room: p.room, HasRoom: p.hasRoom}
	}
	return OpsTarget{Kind: TargetLocalTerminals}
}

func savedPlacementOf(target OpsTarget) (savedPlacement, bool) {
	switch target.Kind {
	case TargetLocalTerminals:
		return savedPlacement{kind: TargetLocalTerminals}, true
	case TargetSquad:
		return savedPlacement{kind: TargetSquad, room: target.Room}, true
	case TargetMember:
		return savedPlacement{kind: TargetMember, identity: target.Identity, room: target.Room, hasRoom: target.HasRoom}, true
	}
	return savedPlacement{}, false
}

type savedRow struct {
	terminalID         string
	revision           uint64
	command, cwd       string
	startedMS, endedMS uint64
	exitCode, signal   *int64
	timedOut           bool
	truncated          bool
	placement          savedPlacement
}

func optionalInt(value any) *int64 {
	if parsed, ok := I64(value); ok {
		return &parsed
	}
	return nil
}

func parseSavedRow(value any) (savedRow, bool) {
	var row savedRow
	var ok [9]bool
	row.terminalID, ok[0] = Str(Path(value, "terminalId"))
	row.revision, ok[1] = U64(Path(value, "revision"))
	row.command, ok[2] = Str(Path(value, "command"))
	row.cwd, ok[3] = Str(Path(value, "cwd"))
	row.startedMS, ok[4] = U64(Path(value, "startedMs"))
	row.endedMS, ok[5] = U64(Path(value, "endedMs"))
	row.timedOut, ok[6] = Path(value, "timedOut").(bool)
	row.truncated, ok[7] = Path(value, "truncated").(bool)
	row.placement, ok[8] = parseSavedPlacement(Path(value, "placement"))
	row.exitCode, row.signal = optionalInt(Path(value, "exitCode")), optionalInt(Path(value, "signal"))
	for _, held := range ok {
		if !held {
			return row, false
		}
	}
	return row, true
}

func (r savedRow) target() OpsTarget {
	return OpsTarget{Kind: TargetSavedTerminal, Terminal: r.terminalID}
}

func (r savedRow) expected() *Object {
	return Obj("terminalId", r.terminalID, "expectedRevision", Num(r.revision))
}

func (r savedRow) treeRow(clock *frameClock, depth int) OpsTreeRow {
	var state string
	switch {
	case r.timedOut:
		state = "✕ timed out"
	case r.exitCode != nil && *r.exitCode == 0:
		state = "✓ exit 0"
	case r.exitCode != nil:
		state = "✕ exit " + itoa(int(*r.exitCode))
	case r.signal != nil:
		state = "✕ signal " + itoa(int(*r.signal))
	case r.truncated:
		state = "output truncated"
	default:
		state = "finished"
	}
	state += " · " + clock.age(nowMS(), r.endedMS) + " ago"
	return OpsTreeRow{Target: r.target(), Title: singleLine(r.command), Depth: depth, State: &state}
}

func (r savedRow) summary() *Object {
	number := func(value *int64) any {
		if value == nil {
			return nil
		}
		return Num(*value)
	}
	return Obj("startedMs", Num(r.startedMS), "endedMs", Num(r.endedMS), "exitCode", number(r.exitCode), "signal", number(r.signal),
		"timedOut", r.timedOut, "truncated", r.truncated)
}

type savedKey struct {
	id       string
	revision uint64
}

func (r savedRow) key() savedKey { return savedKey{r.terminalID, r.revision} }

type savedMoving struct {
	row            savedRow
	origin, parent savedPlacement
}

type savedPreview struct {
	key   savedKey
	lines []string
	read  bool
}

// savedTerminals is the controller's saved part.
type savedTerminals struct {
	rows            []savedRow
	generation      uint64
	refreshDue      bool
	listPending     bool
	listSupported   bool
	listUnsupported bool
	localFolded     bool
	moving          *savedMoving
	preview         *savedPreview
	previewPending  *savedKey
	// shell is the open shell on a saved terminal, framed by its id.
	shell *savedShell
}

type savedShell struct {
	id, title string
	address   streamAddress
}

// framedShell is the saved terminal shell the frame shows, if it is one.
func (a *boardApp) framedShell() (*savedShell, bool) {
	shell := a.saved.shell
	if shell == nil || !a.isFramed() {
		return nil, false
	}
	framed, _ := a.terminal.framedIdentity()
	return shell, framed == shell.id
}

func (s *savedTerminals) changed() {
	s.generation++
	s.refreshDue = true
}

func (s *savedTerminals) updateRow(row savedRow) {
	kept := s.rows[:0]
	for _, saved := range s.rows {
		if saved.terminalID != row.terminalID {
			kept = append(kept, saved)
		}
	}
	s.rows = append([]savedRow{row}, kept...)
}

// listJob is the next saved list read, checking the capability first.
func (a *boardApp) savedListJob() (LaneJob, bool) {
	s := &a.saved
	if s.listUnsupported || s.listPending || !s.refreshDue {
		return LaneJob{}, false
	}
	s.refreshDue, s.listPending = false, true
	check, generation := !s.listSupported, s.generation
	return LaneJob{work: func(core *Core) func(*boardApp) {
		if check {
			capabilities, err := core.API("capabilities", Obj())
			if err != nil {
				return func(a *boardApp) { a.savedListed(generation, nil, err) }
			}
			operations, _ := Arr(Path(capabilities, "operations"))
			supported := false
			for _, name := range operations {
				supported = supported || name == "terminal.saved.list"
			}
			if !supported {
				return func(a *boardApp) {
					a.savedListed(generation, nil, &SquadError{Code: "SAVED_TERMINALS_UNSUPPORTED", Message: "Core does not support saved terminals."})
				}
			}
		}
		value, err := core.API("terminal.saved.list", Obj())
		return func(a *boardApp) { a.savedListed(generation, value, err) }
	}}, true
}

func (a *boardApp) savedListed(generation uint64, value any, err *SquadError) {
	s := &a.saved
	s.listPending = false
	if generation != s.generation {
		return
	}
	switch {
	case err != nil && err.Code == "SAVED_TERMINALS_UNSUPPORTED":
		s.listUnsupported = true
		return
	case err != nil:
		a.say("Saved terminal list is stale.")
		return
	}
	list, ok := Arr(Path(value, "terminals"))
	rows := make([]savedRow, 0, len(list))
	for _, item := range list {
		row, parsed := parseSavedRow(item)
		ok = ok && parsed
		rows = append(rows, row)
	}
	if !ok {
		a.say("Saved terminal list is stale.")
		return
	}
	s.listSupported, s.rows = true, rows
}

// savedPreviewJob reads the selected saved terminal's output once per revision.
func (a *boardApp) savedPreviewJob() (LaneJob, bool) {
	s := &a.saved
	row := a.selectedSaved()
	if s.previewPending != nil || a.tab != TabAgents || row == nil || !a.selectionVisible() || s.preview != nil && s.preview.key == row.key() {
		return LaneJob{}, false
	}
	key := row.key()
	s.previewPending = &key
	return LaneJob{work: func(core *Core) func(*boardApp) {
		value, err := core.API("terminal.saved.get", Obj("terminalId", key.id))
		return func(a *boardApp) { a.savedPreviewed(key, value, err) }
	}}, true
}

func (a *boardApp) savedPreviewed(key savedKey, value any, err *SquadError) {
	s := &a.saved
	s.previewPending = nil
	if selected := a.selectedSaved(); selected == nil || selected.key() != key {
		return
	}
	preview := &savedPreview{key: key}
	if revision, ok := U64(Path(value, "revision")); err == nil && Equal(Path(value, "terminalId"), key.id) && ok && revision == key.revision {
		if object, ok := value.(*Object); ok {
			preview.lines, preview.read = runOutputLines(object), true
		}
	}
	s.preview = preview
}

func (a *boardApp) selectedSaved() *savedRow {
	selected := a.workspace.Selected
	if selected == nil || selected.Kind != TargetSavedTerminal {
		return nil
	}
	for index := range a.saved.rows {
		if a.saved.rows[index].terminalID == selected.Terminal {
			return &a.saved.rows[index]
		}
	}
	return nil
}

// savedParent is where row shows: its placement, or a visible row of its member.
func (a *boardApp) savedParent(row savedRow, visible []OpsTreeRow) (OpsTarget, bool) {
	target := row.placement.target()
	if row.placement.kind != TargetMember {
		return target, true
	}
	if snapshot := a.snapshot(); snapshot != nil && snapshot.Roster.contains(target) {
		return target, true
	}
	for _, candidate := range visible {
		if candidate.Target.Kind == TargetMember && candidate.Target.Identity == row.placement.identity {
			return candidate.Target, true
		}
	}
	return OpsTarget{}, false
}

func (a *boardApp) hasSavedChildren(target OpsTarget, rows []OpsTreeRow) bool {
	for _, row := range a.saved.rows {
		if parent, ok := a.savedParent(row, rows); ok && parent == target {
			return true
		}
	}
	return false
}

// withSavedRows inserts saved results after each visible parent's
// children, and the Local group first; a folded or filtered parent never
// promotes one into another scope.
func (a *boardApp) withSavedRows(rows []OpsTreeRow) []OpsTreeRow {
	s := &a.saved
	if len(s.rows) == 0 || a.tab != TabAgents {
		return rows
	}
	query := a.workspace.Query
	searching := query != ""
	type placed struct {
		row    savedRow
		parent OpsTarget
	}
	var shown []placed
	for _, row := range s.rows {
		if searching && !matchesQuery(row.command, query) {
			continue
		}
		if parent, ok := a.savedParent(row, rows); ok {
			shown = append(shown, placed{row, parent})
		}
	}
	result := make([]OpsTreeRow, 0, len(rows)+len(shown)+1)
	var local []placed
	for _, entry := range shown {
		if entry.parent.Kind == TargetLocalTerminals {
			local = append(local, entry)
		}
	}
	if len(local) > 0 || s.moving != nil {
		result = append(result, OpsTreeRow{Target: OpsTarget{Kind: TargetLocalTerminals}, Title: "Local"})
		if !s.localFolded || searching {
			for _, entry := range local {
				result = append(result, entry.row.treeRow(&a.clock, 1))
			}
		}
	}
	type parent struct {
		target OpsTarget
		depth  int
	}
	var parents []parent
	appendChildren := func(held parent) {
		for _, entry := range shown {
			if entry.parent == held.target {
				result = append(result, entry.row.treeRow(&a.clock, held.depth+1))
			}
		}
	}
	for _, row := range rows {
		for len(parents) > 0 && parents[len(parents)-1].depth >= row.Depth {
			appendChildren(parents[len(parents)-1])
			parents = parents[:len(parents)-1]
		}
		accepts := false
		switch row.Target.Kind {
		case TargetSquad:
			accepts = searching || a.workspace.Expanded[row.Target.Room]
		case TargetMember:
			accepts = searching || !a.workspace.FoldedMembers[row.Target]
		}
		if accepts {
			parents = append(parents, parent{row.Target, row.Depth})
		}
		result = append(result, row)
	}
	for len(parents) > 0 {
		appendChildren(parents[len(parents)-1])
		parents = parents[:len(parents)-1]
	}
	return result
}

// savedMovingPlacement is a lifted saved row's placement in rows.
func (a *boardApp) savedMovingPlacement(rows []OpsTreeRow) *movingPlacement {
	m := a.saved.moving
	if m == nil {
		return nil
	}
	source, index := -1, -1
	for at, row := range rows {
		if row.Target == m.row.target() {
			source = at
		}
		if index < 0 && row.Target == m.parent.target() {
			index = at
		}
	}
	if source < 0 || index < 0 {
		return nil
	}
	depth := rows[index].Depth + 1
	placement := &movingPlacement{source: source, depth: depth}
	if m.parent != m.origin {
		after := index
		for after+1 < len(rows) && rows[after+1].Depth >= depth {
			after++
		}
		placement.after = &after
	}
	return placement
}

func (a *boardApp) savedMovingTitle(rows []OpsTreeRow) (string, bool) {
	m := a.saved.moving
	if m == nil {
		return "", false
	}
	target := m.parent.target()
	for _, row := range rows {
		if row.Target == target {
			return singleLine(m.row.command) + " → " + row.Title, true
		}
	}
	return "", false
}

// paintSavedRow paints the Local group or a saved terminal row.
func (a *boardApp) paintSavedRow(buffer *tui.Buffer, stripe tui.Rect, slots []fieldSlot, rows []OpsTreeRow, at int, selected bool) {
	row := &rows[at]
	if row.Target.Kind == TargetLocalTerminals {
		paintTreeLine(buffer, stripe, !a.saved.localFolded, []tui.Span{tui.StyledSpan(row.Title, a.look.role(clistyle.RoleText))}, selected, a.look)
		return
	}
	paintTerminalRow(buffer, stripe, slots, row, false, row.State, !continues(rows, at+1, row.Depth), false, selected, a.look)
}

// showSavedSummary paints the selected saved terminal's summary and output.
func (a *boardApp) showSavedSummary(buffer *tui.Buffer, area tui.Rect) bool {
	row := a.selectedSaved()
	if row == nil || !a.selectionVisible() {
		return false
	}
	look := a.look
	rows := a.rows()
	label := "Local"
	if parent, ok := a.savedParent(*row, rows); ok {
		for _, candidate := range rows {
			if candidate.Target == parent {
				label = candidate.Title
				break
			}
		}
	}
	command := singleLine(row.command)
	title := label + " · ›_ " + command + " · " + singleLine(row.cwd)
	paintSectionRule(buffer, tui.NewRect(area.X, area.Y, area.Width, min(area.Height, 1)), title, tui.Line{}, false, look)
	status := command + " · " + runResultStatus(row.summary()) + " · kept until you remove it (x)"
	preview := a.saved.preview
	if preview != nil && preview.key != row.key() {
		preview = nil
	}
	lines := []string{"Loading output…"}
	switch {
	case preview != nil && preview.read:
		lines = preview.lines
	case preview != nil:
		lines = []string{"Output unavailable"}
	}
	height := int(satSub16(area.Height, 1))
	inset := uint16(0)
	if area.Width > 0 {
		inset = 1
	}
	for offset, line := range append([]string{status}, lines...) {
		if offset >= height {
			break
		}
		rect := tui.NewRect(area.X+inset, area.Y+uint16(offset)+1, satSub16(area.Width, 1), 1)
		role := clistyle.RoleText
		if offset == 0 || preview == nil || !preview.read {
			role = clistyle.RoleDim
		}
		tui.PaintLeft(buffer, rect, tui.StyledLine(fit(line, int(rect.Width)), look.role(role)))
	}
	return true
}

// savedRowKey is a key on the Local group or a selected saved terminal.
func (a *boardApp) savedRowKey(key tui.KeyEvent) bool {
	if a.tab != TabAgents || a.focused() != PaneRows || key.Modifiers != 0 || !a.selectionVisible() {
		return false
	}
	selected := a.workspace.Selected
	if selected == nil {
		return false
	}
	s := &a.saved
	if selected.Kind == TargetLocalTerminals {
		switch key.Code.Kind {
		case tui.KeyEnter:
			s.localFolded = !s.localFolded
		case tui.KeyLeft:
			s.localFolded = true
		case tui.KeyRight:
			s.localFolded = false
		default:
			return false
		}
		return true
	}
	row := a.selectedSaved()
	if row == nil {
		return false
	}
	held := *row
	char := rune(0)
	if key.Code.Kind == tui.KeyChar {
		char = key.Code.Char
	}
	if key.Code.Kind != tui.KeyEnter && !strings.ContainsRune("rtmx", char) || char == 0 && key.Code.Kind != tui.KeyEnter {
		return false
	}
	if a.revealBusyRun() {
		return true
	}
	if char != 'r' && a.standalone.finished() {
		a.standalone.shown = true
		notice := "Close this result before using the saved terminal."
		a.standalone.notice = &notice
		return true
	}
	switch char {
	case 'r':
		discard, notice := a.replaceRunPage()
		target := held.expected()
		target.Set("kind", "saved")
		a.standalone.show(&runPage{kind: runPageForm, form: &runForm{command: tui.NewEditor(held.command), saved: Obj("target", target),
			targets: []runTarget{{label: "Saved terminal", input: Obj("cwd", held.cwd)}}}})
		if notice != "" {
			a.standalone.notice = &notice
		}
		if discard {
			a.standaloneTaskDo(&standaloneTask{kind: taskDiscard})
		}
	case 'm':
		parent, ok := a.savedParent(held, a.rows())
		origin, placed := savedPlacementOf(parent)
		if ok && placed {
			s.moving = &savedMoving{row: held, origin: origin, parent: origin}
		}
	case 'x':
		a.savedAction("terminal.saved.remove", held, Obj("force", false))
	case 't':
		a.savedAction("terminal.saved.openShell", held, Obj())
	default:
		a.savedAction("terminal.saved.get", held, nil)
	}
	return true
}

// savedMovingKey moves the lifted saved row between placements.
func (a *boardApp) savedMovingKey(key tui.KeyEvent) bool {
	s := &a.saved
	m := s.moving
	if m == nil {
		return false
	}
	if key.Code.Kind == tui.KeyEsc {
		s.moving = nil
		return true
	}
	rows := a.rows()
	index := -1
	for at, row := range rows {
		if row.Target == m.parent.target() {
			index = at
			break
		}
	}
	if index < 0 {
		a.say("The destination is no longer visible. Esc cancels the move.")
		return true
	}
	depth := rows[index].Depth
	var next *savedPlacement
	find := func(candidates []OpsTreeRow, keep func(OpsTreeRow) bool) {
		for _, row := range candidates {
			if !keep(row) {
				continue
			}
			if placement, ok := savedPlacementOf(row.Target); ok {
				next = &placement
				return
			}
		}
	}
	before := slicesReversed(rows[:index])
	switch key.Code.Kind {
	case tui.KeyEnter:
		s.moving = nil
		if m.parent != m.origin {
			a.savedAction("terminal.saved.move", m.row, Obj("placement", m.parent.document()))
		}
		return true
	case tui.KeyUp:
		find(before, func(row OpsTreeRow) bool { return row.Depth <= depth })
	case tui.KeyDown:
		find(rows[index+1:], func(row OpsTreeRow) bool { return row.Depth <= depth })
	case tui.KeyLeft:
		for _, row := range before {
			if row.Depth < depth {
				if placement, ok := savedPlacementOf(row.Target); ok {
					next = &placement
				}
				break
			}
		}
		if next == nil {
			next = &savedPlacement{kind: TargetLocalTerminals}
		}
	case tui.KeyRight:
		var deeper []OpsTreeRow
		for _, row := range rows[index+1:] {
			if row.Depth <= depth {
				break
			}
			deeper = append(deeper, row)
		}
		find(deeper, func(OpsTreeRow) bool { return true })
	}
	if next != nil {
		m.parent = *next
	}
	return true
}

func slicesReversed(rows []OpsTreeRow) []OpsTreeRow {
	reversed := make([]OpsTreeRow, len(rows))
	for index, row := range rows {
		reversed[len(rows)-1-index] = row
	}
	return reversed
}

// savedAction is one revision-guarded write on the action lane.
func (a *boardApp) savedAction(operation string, row savedRow, extra *Object) {
	a.standalone.pending = true
	input := Obj("terminalId", row.terminalID)
	if extra != nil {
		input = row.expected()
		for _, key := range extra.Keys() {
			input.Set(key, extra.Get(key))
		}
	}
	a.submit("", func(core *Core) func(*boardApp) {
		value, err := core.API(operation, input)
		return func(a *boardApp) { a.savedActed(operation, row, value, err) }
	})
}

func (a *boardApp) savedActed(operation string, row savedRow, value any, err *SquadError) {
	a.standalone.pending = false
	s := &a.saved
	removing := a.standalone.page != nil && a.standalone.page.kind == runPageRemove
	switch {
	case operation == "terminal.saved.get" && err == nil:
		if selected := a.workspace.Selected; selected != nil && *selected == row.target() {
			if object, ok := value.(*Object); ok {
				a.standalone.show(&runPage{kind: runPageSaved, result: object})
			}
		}
	case operation == "terminal.saved.remove" && err != nil && err.Code == "TERMINAL_SAVED_SHELL_BUSY" && !removing:
		held := row
		a.standalone.show(&runPage{kind: runPageRemove, saved: &held})
	case err != nil && removing:
		a.standalone.notice = &err.Message
		s.refreshDue = true
	case err != nil:
		a.say(err.Message)
		s.refreshDue = true
	case operation == "terminal.saved.openShell":
		if revision, ok := U64(Path(value, "revision")); ok {
			for index := range s.rows {
				if s.rows[index].terminalID == row.terminalID {
					s.rows[index].revision = max(s.rows[index].revision, revision)
				}
			}
		}
		id, okID := Str(Path(value, "shellId"))
		socket, okSocket := Str(Path(value, "socket"))
		if selected := a.workspace.Selected; selected != nil && *selected == row.target() && okID && okSocket {
			s.shell = &savedShell{id: id, title: singleLine(row.command), address: streamAddress{socket: socket, pane: id}}
			a.openMemberFrame(id)
		}
		s.changed()
	case operation == "terminal.saved.remove":
		if removing {
			a.standalone.close()
		}
		kept := s.rows[:0]
		for _, saved := range s.rows {
			if saved.terminalID != row.terminalID {
				kept = append(kept, saved)
			}
		}
		s.rows = kept
		if selected := a.workspace.Selected; selected != nil && *selected == row.target() {
			a.workspace.Selected = nil
		}
		s.changed()
		a.say("Saved terminal removed.")
	case operation == "terminal.saved.move":
		if moved, ok := parseSavedRow(value); ok {
			switch moved.placement.kind {
			case TargetLocalTerminals:
				s.localFolded = false
			case TargetSquad:
				a.workspace.Expanded[moved.placement.room] = true
			case TargetMember:
				if moved.placement.hasRoom {
					a.workspace.Expanded[moved.placement.room] = true
				} else {
					a.workspace.PoolExpanded = true
				}
				delete(a.workspace.FoldedMembers, moved.placement.target())
			}
			s.updateRow(moved)
		}
		s.changed()
		a.say("Saved terminal moved.")
	}
}
