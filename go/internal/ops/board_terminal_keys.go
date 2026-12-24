package ops

import (
	"sort"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The terminal keys form (board/terminal_keys.rs): the first-run guide's
// return key and z pages, a key's edit form and the finish instructions.
// Keys, the explicit save and recheck join with the input port.

type keysPage int

const (
	keysReturn keysPage = iota
	keysJump
	keysInstructions
)

type terminalKeysForm struct {
	guide                  bool
	driver                 KeyDriver
	slot                   string
	page                   keysPage
	chord, custom, command tui.Editor
	prefix                 bool
	action, returnChoice   int
	jump                   int
	// jumpChanged: the z page chose a preset or typed a command.
	jumpChanged     bool
	instructions    string
	instructionsTop int
	waiting         bool
	state           tui.DialogState
	// before is the keys the form opened on, which a save checks.
	before DriverKeys
	// hits are this frame's painted dialog.
	hits tui.DialogHits
}

func newTerminalKeysForm(keys *KeyObservation, slot string, guide bool) *terminalKeysForm {
	form := &terminalKeysForm{guide: guide, driver: keys.Driver, slot: slot, before: keys.Settings, state: tui.DialogState{Focus: tui.Focus{Kind: tui.FocusField}}}
	for _, entry := range keys.Settings.Entries() {
		if entry.Slot != slot {
			continue
		}
		form.chord, form.prefix = tui.NewEditor(entry.Key.Key), entry.Key.Prefix
		switch action := entry.Key.Action; {
		case action.Kind == KeyBack:
			form.action = 1
		case action.Kind == KeyPopup:
			form.action = 2
		case action.Kind == KeyCommand:
			form.action = 3
			var words []string
			for _, arg := range action.Command {
				words = append(words, "'"+strings.ReplaceAll(arg, "'", `'\''`)+"'")
			}
			form.custom = tui.NewEditor(strings.Join(words, " "))
		case action.Kind == KeySplit:
			form.action = 4
		case action.Kind == KeyLead:
			form.action = 5
		}
	}
	// A first-run guide opens on its primary button when its first field
	// takes typing.
	if fields := form.fields(); guide && len(fields) > 0 && fields[0].kind == tui.FieldText {
		form.state.Focus = tui.Focus{Kind: tui.FocusButtons}
	}
	return form
}

// untouched: the form has only what it opened with, so that closing it loses
// nothing.
func (f *terminalKeysForm) untouched() bool {
	opened := newTerminalKeysForm(&KeyObservation{Driver: f.driver, Settings: f.before}, f.slot, f.guide)
	return !f.waiting && f.page != keysInstructions && !f.jumpChanged && f.prefix == opened.prefix &&
		f.action == opened.action && f.returnChoice == opened.returnChoice && f.jump == opened.jump &&
		f.chord.String() == opened.chord.String() && f.custom.String() == opened.custom.String() &&
		f.command.String() == opened.command.String()
}

func (f *terminalKeysForm) driverName() string {
	return map[KeyDriver]string{KeyHosted: "TMT hosted", KeyTmux: "tmux", KeyHerdr: "Herdr"}[f.driver]
}

func (f *terminalKeysForm) dialog() tui.Dialog {
	var title string
	switch {
	case f.page == keysInstructions:
		title = "Finish setup · " + f.driverName()
	case f.guide && f.driver == KeyHosted:
		title = "Welcome · TMT hosted"
	case f.guide && f.page == keysReturn:
		title = f.driverName() + "   /   Return to board   1 of 2"
	case f.guide:
		title = f.driverName() + "   /   Open agent   2 of 2"
	default:
		title = "Change key · " + f.driverName()
	}
	dialog := tui.Dialog{Title: title, Kind: tui.DialogForm, Placement: tui.PlacementCenter}
	switch {
	case f.page == keysInstructions:
		dialog.Kind = tui.DialogList
		dialog.Buttons = []tui.Button{tui.PrimaryButton("Done"), tui.SecondaryButton("Copy")}
		dialog.Hints = "↑↓ scroll · c copy · r recheck · Esc close"
		return dialog
	case f.guide && f.driver != KeyHosted:
		dialog.Hints = "↑↓ choose · Tab move · Esc close"
		if f.page == keysJump {
			dialog.Hints = "↑↓ choose · Tab move · Esc back"
		}
	default:
		dialog.Hints = "↑↓ fields · ←→ choices · Esc later"
	}
	caption, alt := "Save", "Later"
	switch {
	case f.guide && f.driver == KeyHosted:
		caption = "Got it"
	case f.guide && f.page == keysReturn:
		caption = "Next"
	}
	if f.page == keysJump {
		alt = "Back"
	}
	dialog.Buttons = []tui.Button{tui.PrimaryButton(caption).WithEnabled(!f.waiting), tui.SecondaryButton(alt)}
	if f.page == keysReturn {
		dialog.Buttons = append(dialog.Buttons, tui.SecondaryButton("All keys").WithEnabled(!f.waiting))
	}
	return dialog
}

func (f *terminalKeysForm) choices() []string {
	switch f.driver {
	case KeyHosted:
		return []string{"Go to the Ops board", "Back to the board", "Open the board", "Run my command"}
	case KeyHerdr:
		return []string{"Go to the Ops board", "Back to where I was before " + hostActionKey, "Open a zoomed board split", "Run my command", "Open a board split", "Go to the squad lead"}
	}
	return []string{"Go to the Ops board", "Back to where I was before " + hostActionKey, "Open the board as a popup", "Run my command", "Open a board split", "Go to the squad lead"}
}

type keysField struct {
	kind tui.FieldKind
	text string
}

func radioRows(labels []string, choice int) []keysField {
	var rows []keysField
	for index, label := range labels {
		mark := "○"
		if index == choice {
			mark = "●"
		}
		rows = append(rows, keysField{tui.FieldChoice, mark + " " + label})
	}
	return rows
}

func (f *terminalKeysForm) returnPicker() bool {
	return f.guide && f.page == keysReturn && f.driver != KeyHosted
}

func (f *terminalKeysForm) fields() []keysField {
	switch {
	case f.page == keysInstructions:
		return nil
	case f.page == keysJump:
		fields := radioRows([]string{"Go to its pane", "Swap it next to this board", "Open its conversation here", "Custom command…"}, f.jump)
		if f.jump == 3 {
			fields = append(fields, keysField{tui.FieldText, "Command   " + f.command.String()})
		}
		return fields
	case f.returnPicker():
		fields := radioRows([]string{"Prefix + G     Use your prefix", "Alt + g        One chord", "Custom         Choose key and action", "None           Switch windows manually"}, f.returnChoice)
		if f.returnChoice == 2 {
			fields = append(fields, f.bindingFields()...)
		}
		return fields
	}
	return f.bindingFields()
}

func (f *terminalKeysForm) bindingFields() []keysField {
	fields := []keysField{{tui.FieldText, "Key             " + f.chord.String()}}
	if f.driver != KeyHosted {
		answer := "No"
		if f.prefix {
			answer = "Yes"
		}
		fields = append(fields, keysField{tui.FieldChoice, "Prefix          ‹ " + answer + " ›"})
	}
	choice := "Go to the Ops board"
	if choices := f.choices(); f.action < len(choices) {
		choice = choices[f.action]
	}
	fields = append(fields, keysField{tui.FieldChoice, "Action          ‹ " + choice + " ›"})
	if f.action == 3 {
		fields = append(fields, keysField{tui.FieldText, "Command         " + f.custom.String()})
	}
	return fields
}

// Each editable binding displays exactly one visual line. Use the same
// text area for the caret, click and drag, including a long command.
func (f *terminalKeysForm) editorAt(index int, rect tui.Rect) (*tui.Editor, tui.Rect) {
	field := &f.chord
	label := uint16(18)
	switch {
	case f.page == keysJump:
		field = &f.command
		label = 12
	case index != 0 && !(f.returnPicker() && index == 4):
		field = &f.custom
	}
	label = min(rect.Width, label)
	return field, tui.NewRect(rect.X+label, rect.Y, rect.Width-label, 1)
}

func (a *boardApp) renderTerminalKeys(buffer *tui.Buffer, body tui.Rect) {
	f := a.terminalKeys
	if f == nil {
		return
	}
	dialog := f.dialog()
	fields := f.fields()
	var intro string
	switch {
	case f.page == keysInstructions:
		intro = f.instructions
	case f.page == keysJump:
		intro = "What should " + hostActionKey + " do on an agent?"
	case f.driver == KeyHosted:
		intro = "Press " + hostActionKey + " to open an agent’s terminal. Use this key to come back."
	case f.returnPicker():
		intro = "How do you get back from an agent pane?"
	default:
		intro = "Clear the key to stop using it."
	}
	tail := ""
	switch {
	case f.returnPicker() && f.driver == KeyTmux:
		tail = "Load ops.tmux.conf in tmux to activate your changes."
	case f.returnPicker() && f.driver == KeyHerdr:
		tail = "Ops shows what to add to your Herdr configuration."
	case f.page == keysJump:
		back := map[int]string{0: "Prefix + G", 1: "Alt + g", 2: f.chord.String(), 3: "manual"}[min(f.returnChoice, 3)]
		if f.returnChoice == 2 && f.prefix {
			back = "Prefix + " + back
		}
		tail = "z → " + a.jumpPreview(f) + "    ·    Return: " + back
	}
	// Keep the two steps, edits and activation instructions under the
	// same toolbar control. On a compact screen use all remaining rows.
	widthCap := uint16(60)
	if f.page == keysInstructions {
		widthCap = 76
	}
	outer := a.driverPanel(buffer.Area, widthCap)
	x, y0, w := outer.X, outer.Y, outer.Width
	dialog.Placement = tui.PlacementBody
	width := max(int(w)-4, 1)
	introLines := noteWrap(intro, width)
	var tailLines []string
	if tail != "" {
		tailLines = noteWrap(tail, width)
	}
	demand := uint16(min(len(introLines)+len(fields)+len(tailLines)+4, 65535))
	pad := uint16(0)
	if len(fields) > 0 && int(outer.Bottom())-int(y0) >= int(demand)+2 {
		pad = 1
	}
	h := min(demand+2*pad, satSub16(outer.Bottom(), y0))
	area := tui.NewRect(x, y0, w, h)
	areas := dialog.Areas(area, [2]uint16{w, h}, false)
	look := a.look
	if dialog.FooterWidth() > areas.Footer.Width {
		if f.page == keysInstructions {
			dialog.Hints = "↑↓ scroll · Esc close"
		} else if f.page == keysJump {
			dialog.Hints = "↑↓ pick · Tab · Esc back"
		} else {
			dialog.Hints = "↑↓ pick · Tab · Esc close"
		}
		if dialog.FooterWidth() > areas.Footer.Width {
			dialog.Hints = "Tab · Esc"
		}
	}
	hits := dialog.Paint(areas, &f.state, buffer, tui.DialogLook{Theme: look.Theme, Depth: look.Depth, Active: true, Hovered: &a.pointerCue})
	a.frameDialogCard(buffer, areas, false)
	if f.state.Focus.Kind == tui.FocusButtons {
		a.focusButton(buffer, hits, f.state.Focus.Index, clistyle.RoleAccent)
	}
	content := hits.Content
	accent := look.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold)
	if f.guide && f.driver != KeyHosted && f.page != keysInstructions && !areas.Position.IsEmpty() {
		n := areas.Position.Width / 2
		if f.page == keysJump {
			n = areas.Position.Width
		}
		tui.PaintLeft(buffer, areas.Position, tui.StyledLine(strings.Repeat("─", int(areas.Position.Width)), look.role(clistyle.RoleDim)))
		tui.PaintLeft(buffer, areas.Position, tui.StyledLine(strings.Repeat("━", int(n)), accent))
	}
	focused := -1
	if f.state.Focus.Kind == tui.FocusField {
		focused = f.state.Focus.Index
	}
	reserved := 0
	if focused >= 0 {
		reserved = 1
	}
	y := content.Y
	visible := max(int(content.Height)-reserved, 0)
	top := min(f.instructionsTop, max(len(introLines)-visible, 0))
	for index := top; index < len(introLines) && index-top < visible; index++ {
		tui.PaintLeft(buffer, tui.NewRect(content.X, y, content.Width, 1), tui.StyledLine(introLines[index], look.role(clistyle.RoleMuted)))
		y++
	}
	y += pad
	room := int(satSub16(content.Bottom(), y))
	first := max(max(focused, 0)-max(room-1, 0), 0)
	showDiagram := f.page == keysJump && first == 0 && room >= 4 && content.Width >= 52
	hits.Fields = make([]tui.Rect, len(fields))
	for index := first; index < len(fields) && index-first < room; index++ {
		rect := tui.NewRect(content.X, y, content.Width, 1)
		if showDiagram && index < 4 {
			rect.Width -= 19
		}
		text := fields[index].text
		prefix := "  "
		if focused == index {
			prefix = "› "
		}
		style := look.role(clistyle.RoleText)
		if strings.HasPrefix(text, "●") {
			style = accent
		}
		if focused == index {
			style = look.focusStyle()
		}
		tui.PaintLeft(buffer, rect, tui.StyledLine(fit(prefix+text, int(rect.Width)), style))
		hits.Fields[index] = rect
		if f.returnPicker() && index < 4 && rect.Width >= 41 {
			// Key, description and radio are separate so the key stays
			// easy to scan without moving the hit area.
			key := [...]string{"Prefix + G", "Alt + g", "Custom", "None"}[index]
			keyStyle := look.keycap(false)
			if f.returnChoice == index {
				keyStyle = roleChip("", clistyle.RoleAccent, look).Style.WithModifier(tui.ModifierBold)
			}
			r := tui.NewRect(rect.X+3, rect.Y, 12, 1)
			buffer.Clear(r)
			tui.PaintLeft(buffer, r, tui.StyledLine(tui.FitLine(key, r.Width, tui.TruncateFlow(), clistyle.AlignCenter), keyStyle))
		}
		if focused == index && fields[index].kind == tui.FieldText {
			editor, field := f.editorAt(index, rect)
			if !field.IsEmpty() {
				layout := editor.Layout(field.Width)
				buffer.Clear(field)
				buffer.SetStyle(field, style)
				a.inputCaret = layout.Paint(buffer, field, layout.Cursor[0], editor.Selection(), style, style.WithModifier(tui.ModifierReversed))
			}
		}
		y++
	}
	if showDiagram {
		// Preview the actual destination beside the choices. The preview
		// follows selection and never creates a second set of controls.
		var panes [3]string
		switch f.jump {
		case 0:
			panes = [3]string{"╭─────────────╮", "│   ▶ Agent   │", "╰─────────────╯"}
		case 1:
			panes = [3]string{"╭──────┬──────╮", "│Board │Agent │", "╰──────┴──────╯"}
		case 2:
			panes = [3]string{"╭─── Talk ────╮", "│ ▰▰▰▰   ▰▰▰  │", "╰─────────────╯"}
		case 3:
			panes = [3]string{"╭─── Shell ───╮", "│ $ run ▌     │", "╰─────────────╯"}
		}
		for i, line := range panes {
			r := tui.NewRect(content.Right()-17, hits.Fields[0].Y+uint16(i), 15, 1)
			style := accent
			if i == 1 {
				style = look.role(clistyle.RoleText).WithModifier(tui.ModifierBold)
			}
			tui.PaintLeft(buffer, r, tui.StyledLine(line, style))
		}
	}
	y += pad
	for _, line := range tailLines {
		if y >= content.Bottom() {
			break
		}
		tui.PaintLeft(buffer, tui.NewRect(content.X, y, content.Width, 1), tui.StyledLine(line, look.role(clistyle.RoleAccent)))
		y++
	}
	f.hits = hits
}

// jumpPreview says what z does with the chosen preset.
func (a *boardApp) jumpPreview(f *terminalKeysForm) string {
	switch f.jump {
	case 1:
		return "swap the agent next to this board"
	case 2:
		return "open the agent’s conversation here"
	case 3:
		return f.command.String()
	}
	snapshot := a.snapshot()
	var row *Object
	if snapshot != nil {
		hasPane := func(candidate *Object) bool {
			_, ok := Path(candidate, "pane", "id").(string)
			return candidate != nil && ok
		}
		if selected := a.workspace.Selected; selected != nil && hasPane(snapshot.Rows[*selected]) {
			row = snapshot.Rows[*selected]
		} else {
			targets := make([]OpsTarget, 0, len(snapshot.Rows))
			for target := range snapshot.Rows {
				targets = append(targets, target)
			}
			sort.Slice(targets, func(i, j int) bool { return targets[i].less(targets[j]) })
			for _, target := range targets {
				if hasPane(snapshot.Rows[target]) {
					row = snapshot.Rows[target]
					break
				}
			}
		}
	}
	if row == nil {
		return "go to the agent’s pane"
	}
	name, ok := row.Get("name").(string)
	if !ok {
		name = "agent"
	}
	pane, _ := Path(row, "pane", "id").(string)
	if window, ok := Path(row, "pane", "location", "window").(string); ok {
		return name + " → " + window + ", pane " + pane
	}
	return name + " → pane " + pane
}
