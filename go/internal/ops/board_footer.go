package ops

import (
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The footer's key line (board/view/footer.rs). Notices, input prompts,
// resize hints and overlay legends join with their owners.

const builtInHost = "pty"

type keyHint struct{ key, label string }

func hintText(hints []keyHint) string {
	parts := make([]string, len(hints))
	for index, hint := range hints {
		parts[index] = hint.key + " " + hint.label
	}
	return strings.Join(parts, "  ")
}

// fitHints drops core hints from the end until the tail fits, then the tail
// from its end; the way back (Esc) is the last to go. The optional note stays
// only when it evicts nothing.
func fitHints(hints, tail []keyHint, width int) []keyHint {
	hints = append([]keyHint(nil), hints...)
	noteAt := -1
	var note keyHint
	for index, hint := range hints {
		if hint.label == "note" {
			noteAt, note = index, hint
			hints = append(hints[:index], hints[index+1:]...)
			break
		}
	}
	fits := func(hints []keyHint) bool {
		return clistyle.DisplayWidth(hintText(append(append([]keyHint(nil), hints...), tail...))) <= width
	}
	for !fits(hints) {
		if len(hints) == 0 {
			if len(tail) == 0 {
				return nil
			}
			drop := len(tail) - 1
			for at, hint := range tail {
				if hint.key != "Esc" {
					drop = at
				}
			}
			tail = slices.Delete(slices.Clone(tail), drop, drop+1)
			continue
		}
		hints = hints[:len(hints)-1]
	}
	if noteAt >= 0 && noteAt <= len(hints) {
		with := append(append(append([]keyHint(nil), hints[:noteAt]...), note), hints[noteAt:]...)
		if fits(with) {
			hints = with
		}
	}
	return append(hints, tail...)
}

func paintHints(hints []keyHint, look Look, role clistyle.Role) tui.Line {
	var spans []tui.Span
	keyStyle := look.role(role).WithModifier(tui.ModifierBold)
	for index, hint := range hints {
		if index > 0 {
			spans = append(spans, tui.StyledSpan("  ", look.role(clistyle.RoleMuted)))
		}
		spans = append(spans, tui.StyledSpan(hint.key, keyStyle), tui.StyledSpan(" "+hint.label, look.role(clistyle.RoleMuted)))
	}
	return tui.LineFromSpans(spans...)
}

func (a *boardApp) selectedBuiltIn() bool {
	row := a.selectedRow()
	host, _ := Str(Path(row, "pane", "location", "host"))
	return row != nil && host == builtInHost
}

func firstLiteral(action *Action) (string, bool) {
	if len(action.Args) == 0 {
		return "", false
	}
	return action.Args[0].Literal()
}

// hintWord is the word a hint shows for an action.
func (a *boardApp) hintWord(action *Action) string {
	literal, ok := firstLiteral(action)
	if !ok {
		literal = "?"
	}
	if action.Verb == "swap" {
		return "swap " + literal
	}
	if a.tab == TabActivity {
		switch {
		case action.Verb == "talk" || uiIs(action, "Inspect"):
			return "chat in Agents"
		case action.Verb == "next-pane":
			return "Exchanges"
		case uiIs(action, "MonitorDetails"):
			return "details"
		}
	}
	if a.snapshot() != nil && action.Verb == "run" {
		return "run " + literal
	}
	switch action.Verb {
	case "next-pane":
		return "pane"
	case "pick-tab":
		return "tabs"
	case "token-window":
		return "window"
	case "ask-lead":
		return "ask lead"
	case "jump":
		switch {
		case ok && literal == "lead":
			return "jump lead"
		case a.selectedBuiltIn():
			return "full screen"
		}
		return "host"
	case "menu":
		return "menu"
	case "talk", "reply":
		if a.tab == TabAgents {
			return "talk"
		}
		return "chat"
	case "annotate":
		switch {
		case ok && literal == "member":
			return "note member"
		case a.snapshot() != nil:
			return "note"
		}
		return "write"
	case "home-message":
		return "expand"
	case "view-reply":
		return "reader"
	}
	switch {
	case uiIs(action, "RevealHidden"):
		return "hidden"
	case uiIs(action, "Search") && a.workspace.Query != "":
		return "edit filter"
	case action.UI != nil:
		return action.UI.label
	}
	return action.Verb
}

// agentsLegend is the Agents tab's keys for the selected row, then
// search, help and quit. Moving, terminal and saved-terminal legends join
// with their surfaces.
func (a *boardApp) agentsLegend() (keys, tail []keyHint, ok bool) {
	if a.saved.moving != nil {
		return []keyHint{{"↑↓", "choose"}, {"←→", "outdent/nest"}, {"⏎", "drop"}}, []keyHint{{"Esc", "cancel"}}, true
	}
	if selected := a.workspace.Selected; selected != nil && selected.Kind == TargetSavedTerminal {
		return []keyHint{{"⏎", "Output"}, {"r", "Run again"}, {"t", "Open a shell here"}, {"m", "Move"}, {"x", "Remove"}}, nil, true
	}
	if m := a.moving; m != nil {
		cancel := []keyHint{{"Tab", "squads"}, {"Esc", "cancel"}}
		if !sameRoom(m.source, m.target) {
			return []keyHint{{"↑↓", "move"}, {"⏎", "review link"}}, cancel, true
		}
		if m.order != nil {
			return []keyHint{{"↑↓", "move"}, {"→", "nest"}, {"←", "out"}, {"⏎", "drop"}}, cancel, true
		}
		return []keyHint{{"↑↓", "choose squad"}, {"⏎", "move to " + m.targetName(a.rows())}}, cancel, true
	}
	if a.tab != TabAgents || a.isFramed() || a.modalOpen() || a.input != nil || a.searching {
		return nil, nil, false
	}
	if pane, shown := a.focusedPane(); shown && pane == PaneReplies {
		return nil, nil, false
	}
	bindings := a.bindings()
	find := func(name, preferred string) string { return a.effectiveKey(bindings, isUI(name), preferred) }
	bound := func(key, name string) bool { return bindings[key] != nil && uiIs(bindings[key], name) }
	if a.workspace.Selected != nil && a.workspace.Selected.Kind == TargetTerminal {
		// A terminal row: mock 8's keys, in its order.
		_, row := a.selectedTerminal()
		for _, each := range [][3]string{{"TerminalNew", "t", "New terminal"}, {"TerminalType", "enter", "Type"},
			{"TerminalFullScreen", "z", "Full screen"}, {"TerminalRename", "e", "Rename"}, {"TerminalClose", "x", "Close"}} {
			switch {
			case each[0] == "TerminalType" && (row == nil || !a.canTypeInTerminal(row)):
				continue
			case each[0] == "TerminalRename" && (row == nil || row.ended):
				continue
			}
			if key := find(each[0], each[1]); key != "" {
				keys = append(keys, keyHint{keyLabel(key), each[2]})
			}
		}
		keys = append(keys, keyHint{a.memberBackLabel(), "Back to list"})
		if key := find("Help", "?"); key != "" {
			tail = append(tail, keyHint{keyLabel(key), "Help"})
		}
		return keys, tail, true
	}
	if bound("up", "Previous") && bound("down", "Next") && bound("left", "Fold") && bound("right", "Expand") {
		keys = append(keys, keyHint{"↑↓←→", "move"})
	} else {
		for _, entry := range [][3]string{{"Previous", "up", "previous"}, {"Next", "down", "next"}, {"Fold", "left", "fold"}, {"Expand", "right", "expand"}} {
			if key := find(entry[0], entry[1]); key != "" {
				keys = append(keys, keyHint{keyLabel(key), entry[2]})
			}
		}
	}
	keys = append(keys, a.heldHint()...)
	if enter := bindings["enter"]; enter != nil && a.rowAllows(enter) &&
		!(enter.UI != nil && (enter.UI.action == "PaneTalk" || enter.UI.action == "PaneMeasure" || uiIs(enter, "Quit", "Help", "KeepReply"))) {
		word := a.hintWord(enter)
		if a.formOpen() {
			word = "form"
		}
		keys = append(keys, keyHint{"⏎", word})
	}
	var row [][3]string
	selected := a.workspace.Selected
	switch {
	case a.selectedMember() != nil:
		row = [][3]string{{"NewMember", "n", "new"}, {"Rename", "e", "edit"}, {"OrderMember", "m", "move"}, {"RemoveMember", "x", "remove"}, {"MemberSession", "R", "resume"}}
	case selected != nil && selected.Kind == TargetSquad && a.snapshot() != nil && a.snapshot().Preferences.Hidden[selected.Room]:
		row = [][3]string{{"NewMember", "n", "new"}, {"Rename", "e", "edit"}, {"Manage", "e", "manage"}, {"CreateSquad", "N", "create squad"}, {"ShowSquad", "S", ""}}
	case selected != nil && selected.Kind == TargetSquad:
		row = [][3]string{{"NewMember", "n", "new"}, {"Rename", "e", "edit"}, {"Manage", "e", "manage"}, {"DeleteSquad", "x", "delete"}, {"CreateSquad", "N", "create squad"}, {"HideSquad", "H", ""}}
	case selected != nil && selected.Kind == TargetPool:
		row = [][3]string{{"NewMember", "n", "new"}, {"Manage", "e", "manage"}, {"CreateSquad", "N", "create squad"}}
	default:
		row = [][3]string{{"NewMember", "n", "new"}}
	}
	for _, entry := range row {
		if key := find(entry[0], entry[1]); key != "" {
			word := entry[2]
			if word == "" {
				word = a.hintWord(bindings[key])
			}
			keys = append(keys, keyHint{keyLabel(key), word})
		}
	}
	searchWord := "search"
	if a.workspace.Query != "" {
		searchWord = "edit filter"
	}
	for _, entry := range [][3]string{{"Search", "/", searchWord}, {"Help", "?", "help"}, {"Quit", "q", "quit"}} {
		if key := find(entry[0], entry[1]); key != "" {
			tail = append(tail, keyHint{keyLabel(key), entry[2]})
		}
	}
	quit := false
	for _, action := range bindings {
		quit = quit || uiIs(action, "Quit")
	}
	if !quit {
		tail = append(tail, keyHint{"Ctrl-C", "quit"})
	}
	if a.workspace.Query != "" {
		tail = append(tail, keyHint{"Esc", "clear filter"})
	}
	return keys, tail, true
}

// agentsLine fits the legend, then offers the label key after talk.
func (a *boardApp) agentsLine(width int) ([]keyHint, bool) {
	keys, tail, ok := a.agentsLegend()
	if !ok {
		return nil, false
	}
	complete := fitHints(keys, tail, 1<<62)
	fitted := fitHints(keys, tail, width)
	if hintText(fitted) == hintText(complete) && a.moving == nil && a.selectedMember() != nil {
		at := -1
		for index, hint := range fitted {
			if hint.key == "⏎" && (hint.label == "talk" || hint.label == "form") {
				at = index + 1
				break
			}
		}
		if key := a.effectiveKey(a.bindings(), isUI("MemberLabel"), "l"); at >= 0 && key != "" {
			candidate := append(append(append([]keyHint(nil), fitted[:at]...), keyHint{keyLabel(key), "label"}), fitted[at:]...)
			if clistyle.DisplayWidth(hintText(candidate)) <= width {
				fitted = candidate
			}
		}
	}
	return fitted, true
}

// paintFooter paints the last row's key line.
func (a *boardApp) paintFooter(buffer *tui.Buffer, footer tui.Rect) {
	area := tui.NewRect(footer.X, satSub16(footer.Bottom(), 1), footer.Width, min(footer.Height, 1))
	if b := a.resize.find(a.resize.hover); b != nil && area.Width >= 3 {
		hint := "↕ "
		if b.columns() {
			hint = "↔ "
		}
		tui.PaintLeft(buffer, area, tui.StyledLine(hint, a.role(clistyle.RoleAccent)))
		area.X += 3
		area.Width -= 3
	}
	// A held notice takes the right of the row; whole hints fit the rest.
	if a.notice != nil && a.err == nil {
		area = a.notice.paint(buffer, area, a.look)
	}
	// A held reload keeps its place at the right; hints fit the rest.
	if waiting := a.reloadWaiting(); waiting != "" {
		note := fit(" "+waiting+" ", int(area.Width))
		width := uint16(clistyle.DisplayWidth(note))
		tui.PaintLeft(buffer, tui.NewRect(area.Right()-width, area.Y, width, area.Height), tui.StyledLine(note, a.role(clistyle.RoleDim)))
		area.Width -= width
	}
	// An agent in several squads says where it is, before the row's keys (#7534).
	if note := a.multiSquadNote(); note != "" && a.tab == TabAgents && a.notice == nil && a.err == nil && a.input == nil &&
		!a.searching && !a.modal && a.moving == nil {
		note = " " + note + "  "
		width := min(uint16(clistyle.DisplayWidth(note)), area.Width)
		tui.PaintLeft(buffer, tui.NewRect(area.X, area.Y, width, area.Height), tui.StyledLine(note, a.role(clistyle.RoleMuted)))
		area = tui.NewRect(area.X+width, area.Y, area.Width-width, area.Height)
	}
	// A message or label without a band of its own edits on the key line.
	if input := a.input; input != nil && input.compose == composeTalk && a.inputBand == nil && a.err == nil {
		prompt := input.prompt + " › "
		width := uint16(min(clistyle.DisplayWidth(prompt), int(area.Width/3)))
		tui.PaintLeft(buffer, tui.NewRect(area.X, area.Y, width, area.Height), tui.StyledLine(prompt, a.role(clistyle.RoleAccent)))
		editor := tui.NewRect(area.X+width, area.Y, area.Width-width, area.Height)
		if !editor.IsEmpty() {
			base := a.role(clistyle.RoleText)
			layout := input.text.Layout(editor.Width)
			skip := layout.Reveal(0, editor.Height)
			a.inputCaret = layout.Paint(buffer, editor, skip, input.text.Selection(), base, base.WithModifier(tui.ModifierReversed))
			a.inputViewport = &editor
		}
		return
	}
	area = a.paintFilterFooter(buffer, area)
	var line tui.Line
	switch {
	case a.composerFocused():
		// Conversation editing keys live in its stable information line.
	case a.input != nil:
		// An open editor without a band of its own reads on the key line;
		// the conversation's input band joins with the composer.
		line = tui.Line{Spans: []tui.Span{tui.RawSpan(a.input.prompt + " › " + a.input.text.String() + "▏")}}
	case a.searching:
		line = tui.StyledLine(tui.FitFooter("↑↓ move · ⏎ done · Esc clear", " · ", int(area.Width)), a.role(clistyle.RoleText))
	case a.err != nil:
		line = tui.StyledLine(*a.err, a.role(clistyle.RoleBlocked))
	case a.modalOpen():
	case a.typingSelectedTerminal():
		line = tui.StyledLine(fit(" "+a.memberBackLabel()+" back to list · drag to copy", int(area.Width)), a.role(clistyle.RoleMuted))
	case a.heldHoverHint() != "":
		line = tui.StyledLine(fit(" "+a.heldHoverHint(), int(area.Width)), a.role(clistyle.RoleMuted))
	case a.memberLinkHint() != "":
		role := clistyle.RoleAccent
		if a.tab == TabAgents {
			role = clistyle.RoleText
		}
		line = legacyHintLine(a.memberLinkHint(), a.look, a.look.role(role))
	case a.tab == TabAgents && a.renderedSelectionHint(int(satSub16(area.Width, 1))) != "":
		// The focused Replies pane's guidance takes the key line; it names Esc back.
		width := int(satSub16(area.Width, 1))
		line = tui.LineFromSpans(tui.RawSpan(" "), tui.StyledSpan(tui.FitFooter(a.renderedSelectionHint(width), " · ", width), a.role(clistyle.RoleMuted)))
	default:
		width := int(area.Width)
		if a.tab == TabAgents {
			width = int(satSub16(area.Width, 1))
		}
		// The Activity legend and the Replies guidance join with their panes.
		if hints, ok := a.agentsLine(width); ok {
			line = paintHints(hints, a.look, clistyle.RoleText)
		} else if a.tab == TabAgents {
			line = paintHints(a.workspacePairs(width), a.look, clistyle.RoleText)
		} else if a.tab == TabActivity {
			line = paintHints(a.digestHints(width), a.look, clistyle.RoleAccent)
		}
		if a.tab == TabAgents && len(line.Spans) > 0 {
			line.Spans = append([]tui.Span{tui.RawSpan(" ")}, line.Spans...)
		}
	}
	tui.PaintLeft(buffer, area, line)
}

// boardNotice is the transient footer notice (board/notice.rs); the loop
// that expires it joins with the input port. Member-name links in the
// text join with the Talk links.
type boardNotice struct {
	text   string
	failed bool
}

// chipWidth is what the whole text takes: its end often says what to do next,
// and the key hints beside it come back when it goes.
func (n *boardNotice) chipWidth(area tui.Rect) uint16 {
	marker := 0
	if n.failed {
		marker = 2
	}
	return uint16(min(clistyle.DisplayWidth(trimFailed(n.text))+marker+2, int(area.Width)))
}

func trimFailed(text string) string {
	for strings.HasPrefix(text, "✕ ") {
		text = strings.TrimPrefix(text, "✕ ")
	}
	return text
}

// paint draws the chip at the right and returns the hint area left.
func (n *boardNotice) paint(buffer *tui.Buffer, area tui.Rect, look Look) tui.Rect {
	if area.Width == 0 || area.Height == 0 || n.text == "" {
		return area
	}
	width := n.chipWidth(area)
	text := trimFailed(n.text)
	marker, markerStyle := "", look.role(clistyle.RoleText)
	if n.failed {
		marker, markerStyle = "✕ ", look.role(clistyle.RoleBlocked)
	}
	chip := tui.NewRect(area.Right()-width, area.Y, width, 1)
	fill := look.role(clistyle.RoleText).Patch(look.role(clistyle.RoleTrack))
	line := tui.LineFromSpans(tui.RawSpan(" "), tui.StyledSpan(marker, markerStyle),
		tui.StyledSpan(fit(text, int(satSub16(width, uint16(clistyle.DisplayWidth(marker))+2))), look.role(clistyle.RoleText)))
	line.Style = fill
	tui.PaintLeft(buffer, chip, line)
	area.Width = satSub16(area.Width, width+1)
	return area
}

// squadsOf are the names of the squads id is in, sorted.
func squadsOf(roster *OpsRoster, id string) []string {
	var names []string
	for _, squad := range roster.Squads {
		if slices.Contains(squad.Members, id) {
			names = append(names, squad.Name)
		}
	}
	sort.Strings(names)
	return names
}

// multiSquadNote is "worker is in 2 squads: infra, product" for a selected
// agent in more than one squad.
func (a *boardApp) multiSquadNote() string {
	selected, snapshot := a.workspace.Selected, a.snapshot()
	if selected == nil || selected.Kind != TargetMember || snapshot == nil {
		return ""
	}
	member := snapshot.Roster.Members[selected.Identity]
	squads := squadsOf(&snapshot.Roster, selected.Identity)
	if member == nil || len(squads) < 2 {
		return ""
	}
	for i := range squads {
		squads[i] = singleLine(squads[i])
	}
	return singleLine(member.Name) + " is in " + strconv.Itoa(len(squads)) + " squads: " + strings.Join(squads, ", ")
}

// actionOrder is a hint's rank in the generic key line (action.rs order).
func actionOrder(action *Action) uint8 {
	if action.UI != nil {
		return action.UI.rank
	}
	literal, _ := firstLiteral(action)
	lead := literal == "lead"
	switch action.Verb {
	case "reply":
		return 0
	case "talk":
		return 1
	case "annotate", "update-status":
		return 2
	case "digest", "swap":
		return 3
	case "jump":
		if lead {
			return 11
		}
		return 3
	case "open":
		return 4
	case "copy":
		return 5
	case "notes":
		return 6
	case "run":
		return 7
	case "tab":
		return 8
	case "view":
		return 12
	case "theme":
		return 13
	case "settings":
		return 14
	case "refresh":
		return 15
	case "pick-tab":
		return 16
	case "toggle":
		return 17
	case "back":
		return 18
	case "menu", "next-pane", "token-window":
		return 19
	}
	// ask-lead, home-message, view-reply, home-write, home-pick, retired, unbound.
	return 10
}

// helpOnly actions are listed in Help, never on the key line.
func helpOnly(action *Action) bool {
	switch action.Verb {
	case "next-pane", "copy", "jump", "open":
		return true
	}
	return uiIs(action, "WorkspaceSnapshots", "Unread", "RevealHidden", "Timers", "AllTimers")
}

// workspacePairs is the Agents tab's generic key line, when no row legend
// owns it (footer.rs workspace_pairs). The Activity legend and the usage
// chart's keys join with their owners.
func (a *boardApp) workspacePairs(width int) []keyHint {
	formTakes, own := a.formFooter()
	if own != nil {
		return fitHints(own, nil, width)
	}
	bindings := a.bindings()
	pane, shown := a.focusedPane()
	replies := shown && pane == PaneReplies
	type entry struct {
		event  string
		action *Action
	}
	var entries []entry
	for _, event := range sortedEvents(bindings) {
		action := bindings[event]
		switch {
		case event == "click" || event == "double-click", helpOnly(action), formTakes != nil && formTakes(event),
			uiIs(action, "ScrollUp", "ScrollDown") && (replies || a.isFramed()),
			action.UI != nil && (!footerHint(action) || uiIs(action, "KeepReply")),
			uiIs(action, "Agents", "Activity", "First", "Last", "PageUp", "PageDown", "ScrollTop", "ScrollBottom", "ScrollPageUp", "ScrollPageDown", "OpenWeb"),
			// The Digest estimate's unit hit joins with its painter.
			uiIs(action, "SavingsUnit"),
			uiIs(action, "KeepMessage") && !a.keepMessageCapable(),
			!a.rowAllows(action):
			continue
		}
		entries = append(entries, entry{event, action})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		rank := func(e entry) uint8 {
			if width < 80 && uiIs(e.action, "RunCommand") {
				return 255
			}
			return actionOrder(e.action)
		}
		return rank(entries[i]) < rank(entries[j])
	})
	var hints, tail []keyHint
	if formTakes != nil {
		tail = append(tail, keyHint{"←", "list"})
	}
	if replies && (formTakes == nil || !formTakes("esc")) {
		tail = append(tail, keyHint{"Esc", "back"})
	}
	if a.workspace.Query != "" {
		tail = append(tail, keyHint{"Esc", "clear filter"})
	}
	seen := map[string]bool{}
	quit := false
	for _, e := range entries {
		if seen[e.action.Text] {
			continue
		}
		seen[e.action.Text] = true
		hint := keyHint{keyLabel(e.event), a.hintWord(e.action)}
		switch {
		case uiIs(e.action, "Help", "Quit"):
			tail = append(tail, hint)
		default:
			hints = append(hints, hint)
		}
	}
	for _, action := range bindings {
		quit = quit || uiIs(action, "Quit")
	}
	if !quit {
		tail = append(tail, keyHint{"Ctrl-C", "quit"})
	}
	return fitHints(hints, tail, width)
}

// footerHint: the member tab keys live on their tab strip.
func footerHint(action *Action) bool { return !uiIs(action, "PaneTalk", "PaneMeasure") }

// legacyHintLine styles "key label" hints split by two spaces
// (key_hints.rs legacy_line).
func legacyHintLine(text string, look Look, keyStyle tui.Style) tui.Line {
	var spans []tui.Span
	for index, hint := range strings.Split(text, "  ") {
		if index > 0 {
			spans = append(spans, tui.StyledSpan("  ", look.role(clistyle.RoleMuted)))
		}
		if key, label, ok := strings.Cut(hint, " "); ok {
			spans = append(spans, tui.StyledSpan(key, keyStyle.WithModifier(tui.ModifierBold)), tui.StyledSpan(" "+label, look.role(clistyle.RoleMuted)))
		} else {
			spans = append(spans, tui.StyledSpan(hint, look.role(clistyle.RoleMuted)))
		}
	}
	return tui.LineFromSpans(spans...)
}

// notesHints are the Checklist page's keys, as its surface lists them
// (#7256). closable is whether the page still shows its own way out.
func (a *boardApp) notesHints(c *notesController, width int, closable bool) []keyHint {
	if c.ownsTyping(&a.notes) {
		hints := []keyHint{{"↑↓", "title/link"}}
		if c.seededForm(&a.notes) {
			hints = append(hints, keyHint{"←→", "kind"})
		}
		hints = append(hints, keyHint{"⏎", "save"})
		return fitHints(hints, []keyHint{{"Esc", "close keeping the draft"}}, width)
	}
	hints := []keyHint{{"↑↓", "choose"}}
	if c.selectedHasLink(&a.notes) {
		hints = append(hints, keyHint{"⏎", "open"})
	}
	hints = append(hints, keyHint{"x", "delete"}, keyHint{"Shift+↑↓", "move"})
	if c.selectedCanReference(a) {
		hints = append(hints, keyHint{"#", "reference"})
	}
	var tail []keyHint
	if !closable {
		tail = []keyHint{{"Esc", "close"}}
	}
	return fitHints(hints, tail, width)
}
