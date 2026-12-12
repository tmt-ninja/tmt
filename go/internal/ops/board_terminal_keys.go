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
		title = "Set up Ops for " + f.driverName() + " · 1 / 2"
	case f.guide:
		title = "Set up Ops for " + f.driverName() + " · 2 / 2"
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
		dialog.Hints = "↑↓ choose · Esc later"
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
		fields := radioRows([]string{"Prefix + G   ·   uses your prefix", "M-g          ·   no prefix", "Custom key…   ·   → edit", "None         ·   switch windows yourself"}, f.returnChoice)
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
		intro = "From an agent pane, how do you come back here?"
	default:
		intro = "Clear the key to stop using it."
	}
	tail := ""
	switch {
	case f.returnPicker() && f.driver == KeyTmux:
		tail = "Ops saves its own ops.tmux.conf. Load it in tmux to use the key."
	case f.returnPicker() && f.driver == KeyHerdr:
		tail = "Ops shows what to add to your Herdr configuration."
	case f.page == keysJump:
		tail = "Preview   z → " + a.jumpPreview(f) + "   ·   Back: " + map[int]string{0: "prefix + G", 1: "M-g", 2: f.chord.String(), 3: "switch windows"}[min(f.returnChoice, 3)]
	}
	width := max(int(dialog.Areas(body, [2]uint16{72, 4}, false).Content.Width), 1)
	introLines := noteWrap(intro, width)
	var tailLines []string
	if tail != "" {
		tailLines = noteWrap(tail, width)
	}
	demand := uint16(min(len(introLines)+len(fields)+len(tailLines)+4, 65535))
	areas := dialog.Areas(body, [2]uint16{72, demand}, false)
	look := a.look
	hits := dialog.Paint(areas, &f.state, buffer, tui.DialogLook{Theme: look.Theme, Depth: look.Depth, Active: true})
	content := hits.Content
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
	room := int(satSub16(content.Bottom(), y))
	first := max(max(focused, 0)-max(room-1, 0), 0)
	hits.Fields = make([]tui.Rect, len(fields))
	for index := first; index < len(fields) && index-first < room; index++ {
		rect := tui.NewRect(content.X, y, content.Width, 1)
		tui.PaintLeft(buffer, rect, tui.StyledLine(fit(fields[index].text, int(content.Width)), look.selected(focused == index, look.role(clistyle.RoleText))))
		hits.Fields[index] = rect
		y++
	}
	for _, line := range tailLines {
		if y >= content.Bottom() {
			break
		}
		tui.PaintLeft(buffer, tui.NewRect(content.X, y, content.Width, 1), tui.StyledLine(line, look.role(clistyle.RoleMuted)))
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
