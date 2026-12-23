package ops

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The label studio is one dialog for everything about labels: put one on the
// selected agent, and add, change, order, delete or reset them. The right
// side always shows the label as the board will draw it.

type labelField int

const (
	labelList labelField = iota // the list has the keys
	labelName
	labelSymbol
	labelColor
)

type labelAsk int

const (
	labelAskNothing labelAsk = iota
	labelAskDelete
	labelAskReset
)

var (
	labelSymbols = []string{"●", "◆", "◇", "▲", "■", "★", "✓", "✕", "◷", "Ⅱ", "⚑", "♥"}
	labelEmoji   = []string{"🚀", "🔥", "🐛", "👀", "🧪", "🚧", "✅", "⛔", "💤", "📦", "🎨", "💡"}
)

type labelHit struct {
	area tui.Rect
	act  func(*boardApp)
}

type labelStudio struct {
	// target is the agent the studio opened on; nil only manages labels.
	target *OpsTarget
	at     int // selected definition; len(definitions) is "New label"
	field  labelField
	isNew  bool
	draft  BoardLabel
	name   tui.Editor
	ask    labelAsk
	saving bool
	note   string
	failed bool
	outer  tui.Rect
	hits   []labelHit
}

func (a *boardApp) openMemberLabel() {
	selected, snapshot := a.workspace.Selected, a.snapshot()
	if snapshot == nil || a.modalOpen() {
		return
	}
	s := &labelStudio{}
	if selected != nil && selected.Kind == TargetMember {
		s.target = ptr(*selected)
		current := snapshot.Preferences.Labels.Members[selected.Identity]
		s.at = max(0, slices.IndexFunc(snapshot.Preferences.Labels.Definitions, func(l BoardLabel) bool { return l.ID == current }))
	}
	a.menu, a.labelStudio = nil, s
}

func (a *boardApp) labelDefinitions() []BoardLabel {
	if snapshot := a.snapshot(); snapshot != nil {
		return snapshot.Preferences.Labels.Definitions
	}
	return nil
}

// shown is the label on the right side: the draft, or the selected one.
func (s *labelStudio) shown(labels []BoardLabel) (BoardLabel, bool) {
	if s.field != labelList {
		draft := s.draft
		draft.Name = s.name.String()
		return draft, true
	}
	if s.at < len(labels) {
		return labels[s.at], true
	}
	return BoardLabel{}, false
}

// labelHue is a color the person can pick, under the name of what they see.
type labelHue struct {
	role clistyle.Role
	name string
}

// labelHues are the board's label colors without two that look the same.
func labelHues(look Look) []labelHue {
	names := map[clistyle.Role]string{clistyle.RoleBlocked: "Red", clistyle.RoleWaiting: "Yellow", clistyle.RoleMatrixUrgent: "Bright yellow", clistyle.RoleWorking: "Green",
		clistyle.RoleLink: "Cyan", clistyle.RoleUnread: "Blue", clistyle.RoleReview: "Magenta", clistyle.RoleAccent: "Accent", clistyle.RoleText: "Plain", clistyle.RoleMuted: "Grey"}
	var hues []labelHue
	var inks []clistyle.Ink
	used := map[string]int{}
	for _, role := range []clistyle.Role{clistyle.RoleAccent, clistyle.RoleBlocked, clistyle.RoleWaiting, clistyle.RoleMatrixUrgent, clistyle.RoleWorking, clistyle.RoleLink, clistyle.RoleUnread, clistyle.RoleReview, clistyle.RoleText, clistyle.RoleMuted} {
		ink := look.Theme.Ink(role, look.Depth)
		if look.Depth != clistyle.NoColor && slices.Contains(inks, ink) {
			continue
		}
		inks = append(inks, ink)
		name := names[role]
		if ink.Kind == clistyle.InkRGB {
			name = hueName(ink.RGB)
		}
		if used[name]++; used[name] > 1 {
			name += " " + strconv.Itoa(used[name])
		}
		hues = append(hues, labelHue{role, name})
	}
	return hues
}

// hueName is a plain word for a color.
func hueName(rgb uint32) string {
	r, g, b := float64(rgb>>16&255), float64(rgb>>8&255), float64(rgb&255)
	high, low := max(r, g, b), min(r, g, b)
	if high-low < 26 {
		switch {
		case high > 225:
			return "White"
		case high < 60:
			return "Black"
		}
		return "Grey"
	}
	var hue float64
	switch high {
	case r:
		hue = math.Mod((g-b)/(high-low)+6, 6)
	case g:
		hue = (b-r)/(high-low) + 2
	default:
		hue = (r-g)/(high-low) + 4
	}
	for _, each := range []struct {
		until float64
		name  string
	}{{18, "Red"}, {42, "Orange"}, {68, "Yellow"}, {165, "Green"}, {200, "Teal"}, {252, "Blue"}, {292, "Purple"}, {351, "Pink"}} {
		if hue*60 < each.until {
			return each.name
		}
	}
	return "Red"
}

// hueAt is the picked color's place in hues, by what it looks like.
func hueAt(look Look, hues []labelHue, color string) int {
	role, _ := lookRole(color)
	ink := look.Theme.Ink(role, look.Depth)
	at := slices.IndexFunc(hues, func(h labelHue) bool { return h.role == role })
	if at < 0 {
		at = slices.IndexFunc(hues, func(h labelHue) bool { return look.Theme.Ink(h.role, look.Depth) == ink })
	}
	return at
}

func (a *boardApp) labelSay(text string, failed bool) {
	if s := a.labelStudio; s != nil {
		s.note, s.failed = text, failed
		return
	}
	a.notice = &boardNotice{text: text, failed: failed}
}

// labelEditAt opens the fields of a label, or of a new one.
func (a *boardApp) labelEditAt(index int, field labelField) {
	s, labels := a.labelStudio, a.labelDefinitions()
	s.at, s.isNew, s.note = index, false, ""
	if index < len(labels) {
		s.draft = labels[index]
	} else {
		if len(labels) >= 32 {
			a.labelSay("32 labels is the most a board keeps. Delete one first.", true)
			return
		}
		id := ""
		for number := 1; id == ""; number++ {
			if try := "label-" + strconv.Itoa(number); !slices.ContainsFunc(labels, func(l BoardLabel) bool { return l.ID == try }) {
				id = try
			}
		}
		// Start with a symbol and a color that no other label has.
		s.isNew, s.draft = true, BoardLabel{ID: id, Glyph: labelSymbols[0], Color: "text"}
		for _, glyph := range labelSymbols {
			if !slices.ContainsFunc(labels, func(l BoardLabel) bool { return l.Glyph == glyph }) {
				s.draft.Glyph = glyph
				break
			}
		}
		hues := labelHues(a.look)
		for i, hue := range hues {
			if !slices.ContainsFunc(labels, func(l BoardLabel) bool { return hueAt(a.look, hues, l.Color) == i }) {
				s.draft.Color = hue.role.String()
				break
			}
		}
	}
	s.name, s.field = tui.NewEditor(s.draft.Name), field
}

// labelSubmit saves one change and keeps the studio open on label id.
func (a *boardApp) labelSubmit(edit labelEdit, id, done string) {
	s, snapshot := a.labelStudio, a.snapshot()
	if s.saving || snapshot == nil {
		return
	}
	expected := snapshot.Preferences.Labels
	s.saving, s.ask, s.note = true, labelAskNothing, ""
	a.submit("Saving labels…", func(core *Core) func(a *boardApp) {
		config, err := LoadConfig(core)
		if err == nil {
			err = config.SaveLabelEdit(expected, edit)
		}
		var preferences OpsPreferences
		if err == nil {
			preferences, err = config.WorkspacePreferences()
		}
		return func(a *boardApp) {
			s.saving = false
			if err != nil {
				if a.labelStudio == s {
					a.labelSay(err.Message, true)
				} else {
					a.notice = &boardNotice{text: err.Message, failed: true}
				}
				return
			}
			a.finishedWorkspacePreferences(preferences, done)
			if a.labelStudio != s {
				return
			}
			s.field, s.isNew = labelList, false
			s.at = max(0, min(s.at, len(preferences.Labels.Definitions)-1))
			if at := slices.IndexFunc(preferences.Labels.Definitions, func(l BoardLabel) bool { return l.ID == id }); at >= 0 {
				s.at = at
			}
			a.labelSay("✓ "+done, false)
		}
	})
}

func (a *boardApp) labelSaveDraft() {
	s := a.labelStudio
	label, _ := s.shown(nil)
	label.Name = strings.TrimSpace(label.Name)
	switch {
	case !validLabelName(label.Name):
		s.field = labelName
		a.labelSay("Give the label a name.", true)
	case !tui.IsSingleCellOrWideGrapheme(label.Glyph):
		s.field = labelSymbol
		a.labelSay("Pick or type one symbol.", true)
	default:
		done := "Saved " + label.Name
		if s.isNew {
			done = "Added " + label.Name
		}
		a.labelSubmit(labelEdit{kind: labelUpsert, label: label}, label.ID, done)
	}
}

// labelAssign puts a label on the agent, or takes its own label off.
func (a *boardApp) labelAssign(index int) {
	s, labels := a.labelStudio, a.labelDefinitions()
	if s.target == nil {
		if index >= 0 && index < len(labels) {
			a.labelEditAt(index, labelName)
		}
		return
	}
	if a.workspace.Selected == nil || *a.workspace.Selected != *s.target || !a.selectionVisible() {
		a.labelSay("The selected agent changed. Close this and press l on the agent you want.", true)
		return
	}
	id := ""
	if index >= 0 && index < len(labels) && a.snapshot().Preferences.Labels.Members[s.target.Identity] != labels[index].ID {
		id = labels[index].ID
	}
	a.labelStudio = nil
	a.saveMemberLabel(id)
}

func (a *boardApp) labelMove(step int) {
	s, labels := a.labelStudio, a.labelDefinitions()
	if to := s.at + step; s.at < len(labels) && to >= 0 && to < len(labels) {
		a.labelSubmit(labelEdit{kind: labelMove, id: labels[s.at].ID, index: to}, labels[s.at].ID, "Moved "+labels[s.at].Name)
	}
}

func (a *boardApp) labelAsking(ask labelAsk) {
	s := a.labelStudio
	if ask == labelAskDelete && s.at >= len(a.labelDefinitions()) {
		return
	}
	s.ask, s.note = ask, ""
}

// labelUsers counts the agents on this board that carry label id; an empty
// id counts every labelled agent.
func (a *boardApp) labelUsers(match func(id string) bool) int {
	count := 0
	for _, id := range a.snapshot().Preferences.Labels.Members {
		if match(id) {
			count++
		}
	}
	return count
}

func (a *boardApp) labelConfirm(clearOnly bool) {
	s, labels := a.labelStudio, a.labelDefinitions()
	switch {
	case s.ask == labelAskDelete && s.at < len(labels):
		a.labelSubmit(labelEdit{kind: labelDelete, id: labels[s.at].ID}, "", "Deleted "+labels[s.at].Name)
	case s.ask == labelAskReset && clearOnly:
		a.labelSubmit(labelEdit{kind: labelClear}, "", "Took the labels off every agent")
	case s.ask == labelAskReset:
		s.at = 0
		a.labelSubmit(labelEdit{kind: labelReset}, "", "Back to the standard labels")
	}
}

// labelPick steps through the symbols or colors.
func (a *boardApp) labelPick(step int) {
	s := a.labelStudio
	s.note = ""
	if s.field == labelColor {
		hues := labelHues(a.look)
		at := hueAt(a.look, hues, s.draft.Color)
		s.draft.Color = hues[((at+step)%len(hues)+len(hues))%len(hues)].role.String()
		return
	}
	all := slices.Concat(labelSymbols, labelEmoji)
	at := slices.Index(all, s.draft.Glyph)
	if at < 0 && step < 0 {
		at = 0
	}
	s.draft.Glyph = all[((at+step)%len(all)+len(all))%len(all)]
}

func (a *boardApp) labelText(text string) {
	s := a.labelStudio
	switch s.field {
	case labelName:
		if !hasControl(text, "") {
			s.name.Insert(sanitize(text), 256)
		}
	case labelSymbol:
		text = strings.TrimSpace(text)
		// A terminal may send an emoji's variation, tone or second flag half
		// as its own key.
		if first, _ := utf8.DecodeRuneInString(text); first == '\ufe0f' || first >= '\U0001f3fb' && first <= '\U0001f3ff' || first >= '\U0001f1e6' && first <= '\U0001f1ff' {
			if whole := s.draft.Glyph + text; tui.IsSingleCellOrWideGrapheme(whole) {
				text = whole
			} else if first == '\ufe0f' {
				return
			}
		}
		if tui.IsSingleCellOrWideGrapheme(text) {
			s.draft.Glyph, s.note = text, ""
		} else {
			a.labelSay("Use one character or one emoji. Joined emoji, like 👩‍💻, do not fit.", true)
		}
	}
}

func (a *boardApp) labelKey(key tui.KeyEvent) {
	s := a.labelStudio
	if s.saving {
		if key.Code.Kind == tui.KeyEsc {
			a.labelStudio = nil
		}
		return
	}
	char, plain := rune(0), !key.Modifiers.Contains(tui.KeyModControl) && !key.Modifiers.Contains(tui.KeyModAlt)
	if key.Code.Kind == tui.KeyChar && plain {
		char = key.Code.Char
	}
	if s.ask != labelAskNothing {
		switch {
		case char == 'y':
			a.labelConfirm(false)
		case char == 'a' && s.ask == labelAskReset:
			a.labelConfirm(true)
		case key.Code.Kind == tui.KeyEsc || char == 'n':
			s.ask = labelAskNothing
		}
		return
	}
	if s.field != labelList {
		a.labelFieldKey(key, char)
		return
	}
	labels := a.labelDefinitions()
	shifted := key.Modifiers.Contains(tui.KeyModShift) || key.Modifiers.Contains(tui.KeyModAlt)
	step := 0
	switch key.Code.Kind {
	case tui.KeyEsc:
		a.labelStudio = nil
	case tui.KeyUp:
		step = -1
	case tui.KeyDown:
		step = 1
	case tui.KeyRight, tui.KeyTab:
		a.labelEditAt(s.at, labelName)
	case tui.KeyDelete, tui.KeyBackspace:
		a.labelAsking(labelAskDelete)
	case tui.KeyEnter:
		if s.at >= len(labels) {
			a.labelEditAt(s.at, labelName)
		} else {
			a.labelAssign(s.at)
		}
	}
	switch {
	case char == 'k':
		step = -1
	case char == 'j':
		step = 1
	case char == 'K' || char == 'J':
		step, shifted = map[rune]int{'K': -1, 'J': 1}[char], true
	case char == 'e':
		a.labelEditAt(s.at, labelName)
	case char == 'n' || char == '+':
		a.labelEditAt(len(labels), labelName)
	case char == 'd':
		a.labelAsking(labelAskDelete)
	case char == 'R' || char == 'r':
		a.labelAsking(labelAskReset)
	case char == 'q':
		a.labelStudio = nil
	case char == '0':
		if s.target != nil {
			a.labelAssign(-1)
		}
	case char >= '1' && char <= '9' && int(char-'1') < len(labels):
		a.labelAssign(int(char - '1'))
	}
	if step != 0 && shifted {
		a.labelMove(step)
	} else if step != 0 {
		s.at, s.note = max(0, min(s.at+step, len(labels))), ""
	}
}

func (a *boardApp) labelFieldKey(key tui.KeyEvent, char rune) {
	s := a.labelStudio
	step := 0
	switch key.Code.Kind {
	case tui.KeyEsc:
		s.field, s.isNew, s.note = labelList, false, ""
		return
	case tui.KeyEnter:
		a.labelSaveDraft()
		return
	case tui.KeyUp, tui.KeyBackTab:
		step = -1
	case tui.KeyDown:
		step = 1
	case tui.KeyTab:
		step = 1
		if key.Modifiers.Contains(tui.KeyModShift) {
			step = -1
		}
	}
	if step != 0 {
		s.field = labelName + labelField((int(s.field-labelName)+step+3)%3)
		return
	}
	switch {
	case s.field == labelName:
		s.note = ""
		s.name.Key(key, 200, 256)
	case key.Code.Kind == tui.KeyLeft:
		a.labelPick(-1)
	case key.Code.Kind == tui.KeyRight || char == ' ':
		a.labelPick(1)
	case s.field == labelSymbol && char != 0:
		a.labelText(string(char))
	}
}

func (a *boardApp) labelMouse(event tui.MouseEvent) {
	s := a.labelStudio
	at := tui.Position{X: event.Column, Y: event.Row}
	if event.Kind == tui.MouseScrollUp || event.Kind == tui.MouseScrollDown {
		if s.field == labelList && s.ask == labelAskNothing {
			code := tui.KeyDown
			if event.Kind == tui.MouseScrollUp {
				code = tui.KeyUp
			}
			a.labelKey(plainKey(tui.KeyCode{Kind: code}))
		}
		return
	}
	for _, hit := range s.hits {
		if hit.area.Contains(at) {
			if event.Kind == tui.MouseMoved {
				a.pointerCue = hit.area
			}
			if left(event, tui.MouseDown) && !s.saving {
				hit.act(a)
			}
			return
		}
	}
	if left(event, tui.MouseDown) && !s.outer.Contains(at) && s.field == labelList {
		a.labelStudio = nil
	}
}

func (a *boardApp) paintLabelStudio(b *tui.Buffer, body tui.Rect) {
	s, labels, look := a.labelStudio, a.labelDefinitions(), a.look
	s.hits = s.hits[:0]
	a.inputCaret = nil
	if body.Height < 20 {
		body = b.Area
	}
	w, h := min(body.Width, 86), min(body.Height, uint16(max(20, len(labels)+8)))
	s.outer = tui.NewRect(body.X+(body.Width-w)/2, body.Y+(body.Height-h)/2, w, h)
	b.Clear(s.outer)
	text, muted, dim := look.role(clistyle.RoleText), look.role(clistyle.RoleMuted), look.role(clistyle.RoleDim)
	accent := look.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold)
	title := " Labels "
	if s.target != nil {
		if member := a.snapshot().Roster.Members[s.target.Identity]; member != nil {
			title = " Labels  ·  " + fit(singleLine(member.Name), min(clistyle.DisplayWidth(singleLine(member.Name)), int(w)-20)) + " "
		}
	}
	outline := tui.Outline{Border: accent, Title: tui.StyledLine(title, accent)}
	outline.PaintRounded(s.outer, b)
	in := outline.Inner(s.outer).Inner(1, 0)
	if in.Width < 30 || in.Height < 10 {
		tui.PaintLeft(b, in, tui.StyledLine("Make the window larger to edit labels · Esc", text))
		return
	}
	// One side at a time when both do not fit.
	split, list := in.Width >= 64, in
	side := in
	if split {
		list.Width = 31
		side.X, side.Width = in.X+33, in.Width-33
	}
	list.Height, side.Height = in.Height-3, in.Height-3
	hit := func(r tui.Rect, act func(*boardApp)) { s.hits = append(s.hits, labelHit{r, act}) }
	if split || s.field == labelList {
		a.paintLabelList(b, list, labels, hit)
	}
	if split {
		for y := in.Y; y < list.Bottom(); y++ {
			b.SetString(in.X+31, y, cardGlyph{ascii: a.asciiGlyphs}.pick("│", "|"), dim)
		}
	}
	if split || s.field != labelList {
		a.paintLabelSide(b, side, labels, hit)
	}
	note := tui.NewRect(in.X, in.Bottom()-2, in.Width, 1)
	foot := tui.NewRect(in.X, in.Bottom()-1, in.Width, 1)
	type button struct {
		label string
		style tui.Style
		act   func(*boardApp)
	}
	key := func(code tui.KeyCode) func(*boardApp) {
		return func(a *boardApp) { a.labelKey(plainKey(code)) }
	}
	main, plain := roleChip("", clistyle.RoleAccent, look).Style.WithModifier(tui.ModifierBold), look.keycap(false)
	var buttons []button
	switch {
	case s.saving:
		tui.PaintLeft(b, note, tui.StyledLine("Saving…", muted))
	case s.ask == labelAskDelete && s.at < len(labels):
		users := a.labelUsers(func(id string) bool { return id == labels[s.at].ID })
		question := "Delete " + singleLine(labels[s.at].Name) + "?"
		if users > 0 {
			question += " " + orchPlural(users, "agent") + " will have no label."
		}
		tui.PaintLeft(b, note, tui.StyledLine(fit(question, int(note.Width)), look.role(clistyle.RoleBlocked).WithModifier(tui.ModifierBold)))
		buttons = []button{{"y Delete", roleChip("", clistyle.RoleBlocked, look).Style.WithModifier(tui.ModifierBold), key(tui.CharKey('y'))}, {"Esc Keep", plain, key(tui.KeyCode{Kind: tui.KeyEsc})}}
	case s.ask == labelAskReset:
		standard := defaultLabels().Definitions
		lost := a.labelUsers(func(id string) bool {
			return !slices.ContainsFunc(standard, func(l BoardLabel) bool { return l.ID == id })
		})
		question := fmt.Sprintf("Reset to the %d standard labels? Deletes your own", len(standard))
		if lost > 0 {
			question += "; " + orchPlural(lost, "agent") + " will have no label"
		}
		tui.PaintLeft(b, note, tui.StyledLine(fit(question+".", int(note.Width)), look.role(clistyle.RoleWaiting).WithModifier(tui.ModifierBold)))
		buttons = []button{{"y Reset labels", roleChip("", clistyle.RoleWaiting, look).Style.WithModifier(tui.ModifierBold), key(tui.CharKey('y'))},
			{"a Only take them off all agents", plain, key(tui.CharKey('a'))}, {"Esc", plain, key(tui.KeyCode{Kind: tui.KeyEsc})}}
	case s.field != labelList:
		buttons = []button{{"⏎ Save", main, key(tui.KeyCode{Kind: tui.KeyEnter})}, {"↑↓ field", plain, key(tui.KeyCode{Kind: tui.KeyDown})}, {"Esc Undo", plain, key(tui.KeyCode{Kind: tui.KeyEsc})}}
	default:
		first := "⏎ Edit"
		if s.at >= len(labels) {
			first = "⏎ Add"
		} else if s.target != nil {
			first = "⏎ Put on"
			if a.snapshot().Preferences.Labels.Members[s.target.Identity] == labels[s.at].ID {
				first = "⏎ Take off"
			}
		}
		buttons = []button{{first, main, key(tui.KeyCode{Kind: tui.KeyEnter})}, {"e Edit", plain, key(tui.CharKey('e'))}, {"n New", plain, key(tui.CharKey('n'))},
			{"d Delete", plain, key(tui.CharKey('d'))}, {"R Reset…", plain, key(tui.CharKey('R'))}, {"Esc", plain, key(tui.KeyCode{Kind: tui.KeyEsc})}}
		if s.note == "" {
			tui.PaintLeft(b, note, tui.StyledLine(fit("1–9 puts a label on at once  ·  0 takes it off  ·  Shift+↑↓ moves it", int(note.Width)), dim))
		}
	}
	if s.note != "" && !s.saving && s.ask == labelAskNothing {
		role := clistyle.RoleWorking
		if s.failed {
			role = clistyle.RoleBlocked
		}
		tui.PaintLeft(b, note, tui.StyledLine(fit(singleLine(s.note), int(note.Width)), look.role(role).WithModifier(tui.ModifierBold)))
	}
	specs := make([]tui.ChipSpec, len(buttons))
	for i, each := range buttons {
		specs[i] = tui.ChipSpec{Label: each.label, Style: each.style}
	}
	for i, area := range tui.PaintChips(b, foot, specs, clistyle.AlignLeft) {
		if area != nil {
			hit(*area, buttons[i].act)
		}
	}
}

func (a *boardApp) paintLabelList(b *tui.Buffer, r tui.Rect, labels []BoardLabel, hit func(tui.Rect, func(*boardApp))) {
	s, look := a.labelStudio, a.look
	text, muted, dim := look.role(clistyle.RoleText), look.role(clistyle.RoleMuted), look.role(clistyle.RoleDim)
	tui.PaintLeft(b, tui.NewRect(r.X, r.Y, r.Width, 1), tui.StyledLine("    LABEL", muted))
	tui.PaintRight(b, tui.NewRect(r.X, r.Y, r.Width, 1), tui.StyledLine("AGENTS ", muted))
	current := ""
	if s.target != nil {
		current = a.snapshot().Preferences.Labels.Members[s.target.Identity]
	}
	room := int(r.Height) - 1
	offset := max(0, min(s.at-room+2, len(labels)+1-room))
	for i := offset; i <= len(labels) && i-offset < room; i++ {
		row := tui.NewRect(r.X, r.Y+1+uint16(i-offset), r.Width, 1)
		selected := i == s.at
		style := text
		if selected {
			style = look.focusStyle()
			if s.field != labelList {
				style = text.WithModifier(tui.ModifierBold)
			}
			b.SetStyle(row, style)
		}
		mark := "  "
		if selected {
			mark = cardGlyph{ascii: a.asciiGlyphs}.pick("▸ ", "> ")
		}
		if i == len(labels) {
			line := tui.StyledLine(fit(mark+"  +  New label", int(row.Width)), style)
			if s.isNew {
				draft, _ := s.shown(labels)
				chip := labelChip(draft, look)
				line = tui.LineFromSpans(tui.StyledSpan(mark+"+ ", style), chip, tui.StyledSpan(strings.Repeat(" ", max(1, 5-chip.Width()))+fit(singleLine(draft.Name), max(0, int(r.Width)-15)), style))
			}
			tui.PaintLeft(b, row, line)
			hit(row, func(a *boardApp) { a.labelEditAt(i, labelName) })
			continue
		}
		label := labels[i]
		if selected && s.field != labelList && !s.isNew {
			label, _ = s.shown(labels)
		}
		number := " "
		if i < 9 {
			number = strconv.Itoa(i + 1)
		}
		chip := labelChip(label, look)
		tui.PaintLeft(b, row, tui.LineFromSpans(tui.StyledSpan(mark+number+" ", style), chip,
			tui.StyledSpan(strings.Repeat(" ", max(1, 5-chip.Width()))+fit(singleLine(label.Name), max(0, int(r.Width)-15)), style)))
		users := a.labelUsers(func(id string) bool { return id == labels[i].ID })
		count, ink := "", dim
		if users > 0 {
			count, ink = strconv.Itoa(users), muted
		}
		if labels[i].ID == current {
			count, ink = strings.TrimSpace(count+" ✓"), look.role(clistyle.RoleWorking).WithModifier(tui.ModifierBold)
		}
		tui.PaintRight(b, tui.NewRect(row.X, row.Y, row.Width-1, 1), tui.StyledLine(count, ink))
		hit(row, func(a *boardApp) {
			if s := a.labelStudio; s.field == labelList && s.at == i && s.ask == labelAskNothing {
				a.labelAssign(i)
				return
			}
			s := a.labelStudio
			s.at, s.field, s.isNew, s.ask, s.note = i, labelList, false, labelAskNothing, ""
		})
	}
}

func (a *boardApp) paintLabelSide(b *tui.Buffer, r tui.Rect, labels []BoardLabel, hit func(tui.Rect, func(*boardApp))) {
	s, look := a.labelStudio, a.look
	text, muted := look.role(clistyle.RoleText), look.role(clistyle.RoleMuted)
	label, ok := s.shown(labels)
	if !ok {
		tui.PaintLeft(b, tui.NewRect(r.X, r.Y, r.Width, 1), tui.StyledLine("Make your own label", text.WithModifier(tui.ModifierBold)))
		tui.PaintLeft(b, tui.NewRect(r.X, r.Y+2, r.Width, 1), tui.StyledLine("A name, one symbol or emoji, and a color.", muted))
		return
	}
	role, _ := lookRole(label.Color)
	line := func(y int) tui.Rect { return tui.NewRect(r.X, r.Y+uint16(y), r.Width, 1).Intersect(r) }
	// edit moves the keys to a field, from the list too.
	edit := func(a *boardApp, field labelField) {
		if s := a.labelStudio; s.field == labelList {
			a.labelEditAt(s.at, field)
		} else {
			s.field = field
		}
	}
	name := singleLine(label.Name)
	if strings.TrimSpace(name) == "" {
		name = "Name"
	}
	heading := func(y int, field labelField, title, hint string) {
		style, mark := muted, "  "
		if s.field == field {
			style, mark = look.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold), cardGlyph{ascii: a.asciiGlyphs}.pick("▸ ", "> ")
			title += "   " + hint
		}
		tui.PaintLeft(b, line(y), tui.StyledLine(fit(mark+title, int(r.Width)), style))
		hit(line(y), func(a *boardApp) { edit(a, field) })
	}
	// The label as the board draws it: in the list and beside a chat.
	agent := "agent"
	if s.target != nil {
		if member := a.snapshot().Roster.Members[s.target.Identity]; member != nil {
			agent = singleLine(member.Name)
		}
	}
	tui.PaintLeft(b, line(0), tui.LineFromSpans(tui.StyledSpan("  ├─ ", muted), labelChip(label, look), tui.StyledSpan(" "+fit(agent, min(clistyle.DisplayWidth(agent), 18))+"   ", text),
		roleChip(label.Glyph+" "+name, role, look)))

	heading(2, labelName, "NAME", "type to change")
	box := line(3)
	box.X, box.Width = box.X+2, min(satSub16(box.Width, 3), 34)
	field := look.keycap(false)
	b.SetStyle(box, field)
	inner := box.Inner(1, 0)
	if s.field == labelName {
		layout := s.name.Layout(200)
		// A long name scrolls so that the caret stays visible.
		value, caret := s.name.String(), layout.Cursor[1]
		if caret >= int(inner.Width) {
			drop := caret - int(inner.Width) + 1
			for drop > 0 && value != "" {
				_, rest, cells, _ := clistyle.NextDisplayGrapheme(value, -1)
				value, drop, caret = rest, drop-cells, caret-cells
			}
		}
		tui.PaintLeft(b, inner, tui.StyledLine(value, field.WithModifier(tui.ModifierBold)))
		if value == "" {
			tui.PaintLeft(b, inner, tui.StyledLine("Name, for example Needs QA", field.WithModifier(tui.ModifierDim)))
		}
		if s.ask == labelAskNothing && !s.saving {
			a.inputCaret = &tui.Position{X: inner.X + uint16(max(0, caret)), Y: inner.Y}
		}
	} else {
		tui.PaintLeft(b, inner, tui.StyledLine(fit(name, int(inner.Width)), field))
	}
	hit(box, func(a *boardApp) { edit(a, labelName) })

	heading(5, labelSymbol, "SYMBOL", "←→ or type / paste an emoji")
	paintSymbols := func(y int, symbols []string) {
		x := line(y).X + 1
		for _, symbol := range symbols {
			cell := tui.NewRect(x, line(y).Y, 4, 1)
			if cell.Right() > r.Right() || line(y).IsEmpty() {
				break
			}
			if clistyle.DisplayWidth(symbol) == 1 {
				cell.Width = 3
			}
			span := tui.StyledSpan(" "+symbol+" ", text)
			if symbol == label.Glyph {
				span = roleChip(symbol, role, look)
			}
			tui.PaintLeft(b, cell, tui.LineFromSpans(span))
			hit(cell, func(a *boardApp) {
				edit(a, labelSymbol)
				a.labelStudio.draft.Glyph = symbol
			})
			x += 4
		}
	}
	custom := !slices.Contains(labelSymbols, label.Glyph) && !slices.Contains(labelEmoji, label.Glyph)
	paintSymbols(6, labelSymbols)
	paintSymbols(7, labelEmoji)
	if custom {
		tui.PaintLeft(b, line(8), tui.LineFromSpans(tui.RawSpan(" "), roleChip(label.Glyph, role, look), tui.StyledSpan("  your own", muted)))
	}

	heading(10, labelColor, "COLOR", "←→ to change")
	hues := labelHues(look)
	picked := hueAt(look, hues, label.Color)
	columns := max(1, int(r.Width-2)/15)
	for i, hue := range hues {
		at := line(11 + i/columns)
		if at.IsEmpty() {
			break
		}
		cell := tui.NewRect(at.X+2+uint16(i%columns*15), at.Y, 14, 1)
		mark := "  "
		if i == picked {
			mark = "✓ "
		}
		swatch := roleChip(label.Glyph, hue.role, look)
		style := text
		if i == picked {
			style = look.focusStyle()
		}
		tui.PaintLeft(b, cell, tui.LineFromSpans(swatch, tui.StyledSpan(fit(" "+hue.name, 14-swatch.Width()-2)+mark, style)))
		hit(cell, func(a *boardApp) {
			edit(a, labelColor)
			a.labelStudio.draft.Color = hue.role.String()
		})
	}
}
