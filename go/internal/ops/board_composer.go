package ops

import (
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The message composer's frame (board/input_field.rs, input_field/info.rs,
// view/waiting.rs final_input, composer.rs projection) drawn from the
// model: the empty, unfocused box with its placeholder and info line.
// Editing, drafts, sending and their hints belong to S5 Talk.

const (
	composerGutter    = 1
	composerTextInset = 2
	composerPadRows   = 1
	composerMaxText   = 6
)

func composerPadded(frameRows uint16) bool { return frameRows >= 28 }

func composerPadding(padded bool) uint16 {
	if padded {
		return 2 * composerPadRows
	}
	return 0
}

func composerEditorWidth(bandWidth uint16) uint16 {
	inset := uint16(0)
	if bandWidth > composerTextInset*2 {
		inset = composerTextInset
	}
	return satSub16(bandWidth, inset*2)
}

// composerBoxRows is one text row when empty, then one per wrapped or
// explicit line up to six, plus the padding.
func composerBoxRows(text *tui.Editor, bandWidth uint16, padded bool) uint16 {
	lines := 1
	if width := composerEditorWidth(bandWidth); text != nil && width > 0 {
		lines = len(*text.Layout(width).Lines)
	}
	return uint16(min(max(lines, 1), composerMaxText)) + composerPadding(padded)
}

// composerRows is the box plus the info line.
func composerRows(text *tui.Editor, bandWidth uint16, padded bool) uint16 {
	return composerBoxRows(text, bandWidth, padded) + 1
}

type composerProjection struct {
	recipient string
	// key is the draft's sender and recipient, nil without a sender.
	key *draftKey
	// text is the focused draft; focused when the Talk input owns the keys.
	text    *tui.Editor
	focused bool
	// quotes is the draft's quote provenance by fold.
	quotes map[uint64]quoteSource
	// keepReply: the draft asks to keep the reply to it.
	keepReply bool
}

// composerProjection is the conversation the composer writes to, while no
// other input owns the keyboard.
func (a *boardApp) composerProjection() *composerProjection {
	target := a.messageTarget()
	snapshot := a.snapshot()
	if target == nil || snapshot == nil || !snapshot.Roster.contains(*target) {
		return nil
	}
	if input := a.input; input != nil {
		if input.compose != composeTalk || input.target == nil || *input.target != *target {
			return nil
		}
		return &composerProjection{recipient: input.to, key: input.draftKey, text: &input.text, focused: true, quotes: input.inlineQuotes, keepReply: input.keepReply}
	}
	row := snapshot.Rows[*target]
	if row == nil {
		return nil
	}
	if _, ok := Str(row.Get("id")); !ok {
		return nil
	}
	name, ok := Str(row.Get("name"))
	if !ok {
		return nil
	}
	projection := &composerProjection{recipient: name}
	if id, _ := Str(row.Get("id")); a.view.meID != nil {
		projection.key = &draftKey{sender: *a.view.meID, recipient: id}
		if draft, kept := a.composer.drafts[*projection.key]; kept {
			projection.text, projection.quotes, projection.keepReply = &draft.text, draft.inlineQuotes, draft.keepReply
		}
	}
	return projection
}

// A retained draft shows resolved labels. Editing always uses the original
// source. Attachment folds own their source ranges and removal targets.
func (a *boardApp) draftPreview(text *tui.Editor) *tui.Editor {
	if len(text.Folds()) != 0 {
		return text
	}
	raw := text.String()
	mentions := resolveMentions(raw, &a.references)
	if len(mentions) == 0 {
		return text
	}
	var preview strings.Builder
	start := 0
	for _, mention := range mentions {
		preview.WriteString(raw[start:mention.start])
		preview.WriteString(mention.name)
		start = mention.end
	}
	preview.WriteString(raw[start:])
	return ptr(tui.NewEditor(preview.String()))
}

// composerStart is the key that starts a message.
func (a *boardApp) composerStart() string {
	return a.composerKey(func(string) bool { return false })
}

// composerHint is the key that starts a message now: an open form keeps some
// keys, or all of them, for itself. "" leaves the mouse.
func (a *boardApp) composerHint() string {
	takes, own := a.formFooter()
	return a.composerKey(func(event string) bool {
		return own != nil || takes != nil && takes(event) || event == "enter" && a.formOpen()
	})
}

func (a *boardApp) composerKey(taken func(event string) bool) string {
	bindings := a.bindings()
	starts := func(action *Action) bool {
		return action != nil && (action.Verb == "reply" || action.Verb == "talk") && a.rowAllows(action)
	}
	owned := a.memberLinkOwnsEnter() || taken("enter")
	if !owned && starts(bindings["enter"]) {
		return "enter"
	}
	for _, event := range sortedEvents(bindings) {
		if !(event == "enter" && owned) && !taken(event) && starts(bindings[event]) {
			return event
		}
	}
	return ""
}

func (a *boardApp) ctrlLIsChecklist() bool {
	action := a.bindings()["ctrl-l"]
	return action != nil && uiIs(action, "MemberNotes")
}

func inputMutedStyle(look Look, focused bool) tui.Style {
	base := inputFieldStyle(look, focused)
	if base.AddModifier&tui.ModifierReversed != 0 {
		return base.WithModifier(tui.ModifierDim)
	}
	return base.Patch(look.role(clistyle.RoleMuted))
}

// paintComposerBox paints the box, and its placeholder while it has no
// draft rows; it returns the editor area (input_field.rs paint).
func paintComposerBox(buffer *tui.Buffer, area tui.Rect, recipient string, colab bool, start string, focused bool, draftRows *uint16, padded bool, look Look) tui.Rect {
	infoRows := uint16(0)
	if area.Height >= 2 {
		infoRows = 1
	}
	wanted := 1 + composerPadding(padded)
	if draftRows != nil {
		wanted = *draftRows
	}
	wanted = min(max(wanted, 1), composerMaxText+2*composerPadRows)
	rows := min(satSub16(area.Height, infoRows), wanted)
	bottom := satSub16(area.Bottom(), infoRows)
	box := tui.NewRect(area.X, satSub16(bottom, rows), area.Width, rows)
	base := inputFieldStyle(look, focused)
	for y := box.Y; y < box.Bottom(); y++ {
		tui.PaintLeft(buffer, tui.NewRect(box.X, y, box.Width, 1), tui.StyledLine(strings.Repeat(" ", int(box.Width)), base))
	}
	inset := satSub16(area.Width, composerEditorWidth(area.Width)) / 2
	if inset > 0 && rows > 0 && look.Depth == clistyle.TrueColor {
		rail := look.wash(clistyle.RoleAccent, 25)
		if focused {
			if ink := look.role(clistyle.RoleAccent); ink.HasFg {
				rail = tui.NewStyle().WithBg(ink.Fg)
			}
		}
		buffer.SetStyle(tui.NewRect(box.X, box.Y, 1, box.Height), rail)
	}
	pad := uint16(0)
	if padded {
		pad = min(satSub16(rows, wanted-composerPadding(padded))/2, composerPadRows)
	}
	editor := tui.NewRect(box.X+inset, box.Y+pad, satSub16(box.Width, inset*2), box.Height-2*pad)
	if draftRows != nil || editor.IsEmpty() {
		return editor
	}
	muted, key := inputMutedStyle(look, focused), base.WithModifier(tui.ModifierBold)
	line := tui.LineFromSpans(tui.StyledSpan(start, key), tui.StyledSpan(" to message "+singleLine(recipient), muted))
	for _, entry := range []struct {
		symbol       string
		descriptions []string
	}{{"@", []string{" mention an agent"}}, {"#", []string{" Colab pages and sections · ## to-dos", " Colab pages/sections · ## to-dos", " Colab · ## to-dos"}}} {
		if entry.symbol == "#" && !colab {
			break
		}
		found := ""
		for _, description := range entry.descriptions {
			if line.Width()+clistyle.DisplayWidth(description)+4 <= int(editor.Width) {
				found = description
				break
			}
		}
		if found == "" {
			break
		}
		line.Spans = append(line.Spans, tui.StyledSpan(" · ", muted), tui.StyledSpan(entry.symbol, key))
		// The to-do trigger is emphasized as its own key.
		if pages, todos, ok := strings.Cut(found, "##"); ok {
			line.Spans = append(line.Spans, tui.StyledSpan(pages, muted), tui.StyledSpan("##", key), tui.StyledSpan(todos, muted))
		} else {
			line.Spans = append(line.Spans, tui.StyledSpan(found, muted))
		}
	}
	tui.PaintLeft(buffer, tui.NewRect(editor.X, editor.Y, editor.Width, 1), line)
	return editor
}

// composerViewport keeps the overflow label outside the editable rectangle;
// narrowing can add lines, so it converges while the width only shrinks
// (input_field.rs viewport).
func composerViewport(area tui.Rect, text *tui.Editor) (tui.Rect, tui.Rect, string) {
	if area.IsEmpty() {
		return area, tui.Rect{}, ""
	}
	width := area.Width
	for {
		count := len(*text.Layout(width).Lines)
		if count <= int(area.Height) {
			return area, tui.Rect{}, ""
		}
		label := strconv.Itoa(count-int(area.Height)) + " more ↑"
		reserved := uint16(min(clistyle.DisplayWidth(label)+1, int(satSub16(area.Width, 1))))
		if next := area.Width - reserved; next < width {
			width = next
			continue
		}
		editor := tui.Rect{X: area.X, Y: area.Y, Width: width, Height: area.Height}
		hintX := min(editor.Right()+1, area.Right())
		return editor, tui.NewRect(hintX, area.Bottom()-1, area.Right()-hintX, 1), label
	}
}

// paintComposer is final_input for the unfocused composer.
func (a *boardApp) paintComposer(buffer *tui.Buffer, body tui.Rect) {
	a.composer.pasteHits = nil
	projection := a.composerProjection()
	if projection == nil || a.inputBand == nil {
		return
	}
	band := a.inputBand.Intersect(body)
	// A modal hides the composer, except a focused one on the Agents tab.
	if band.IsEmpty() || a.modalOpen() && !a.pastePreviewShown() && (a.tab != TabAgents || !projection.focused) {
		return
	}
	start := "click"
	if key := a.composerHint(); key != "" {
		start = keyLabel(key)
		if a.formOpen() {
			start += " or click"
		}
	}
	checklist := a.conversationChecklistKey()
	padded := composerPadded(a.screen.Height) && !a.glance.tight
	if !projection.focused && projection.text != nil {
		projection.text = a.draftPreview(projection.text)
	}
	var draftRows *uint16
	if projection.text != nil && !projection.text.IsEmpty() {
		rows := composerBoxRows(projection.text, band.Width, padded)
		draftRows = &rows
	}
	// # completes Colab pages only once work references are known (#7500).
	content := paintComposerBox(buffer, band, projection.recipient, a.work.references() != nil, start, projection.focused, draftRows, padded, a.look)
	editor, overflow, label := content, tui.Rect{}, ""
	if projection.text != nil {
		editor, overflow, label = composerViewport(content, projection.text)
	}
	if projection.text != nil && (projection.focused || !projection.text.IsEmpty()) {
		base := inputFieldStyle(a.look, projection.focused)
		layout := projection.text.Layout(editor.Width)
		skip := layout.Reveal(0, editor.Height)
		selected := tui.ByteRange{}
		if projection.focused {
			selected = projection.text.Selection()
		}
		pos := layout.Paint(buffer, editor, skip, selected, base, base.WithModifier(tui.ModifierReversed))
		if projection.focused && !a.modalOpen() {
			a.inputCaret = pos
		}
		a.inputViewport = &editor
		a.paintPasteChips(buffer, projection, editor, skip)
	} else {
		a.inputViewport = &editor
	}
	actions := &a.composerActions
	actions.draft, actions.notes = projection.key, checklist
	if area := a.composerInfo(projection, checklist != nil).paint(buffer, band, a.look, a.composerUnreadHover, actions); area != nil && projection.key != nil {
		a.composerUnreadHit = &composerUnreadHit{area: *area, key: *projection.key}
	}
	if projection.key != nil && band.Height >= 2 {
		if fallback := a.chatFallback(*projection.key, projection.recipient); fallback != "" {
			*actions = composerActionHits{}
			a.composerUnreadHit = nil
			tui.PaintLeft(buffer, tui.NewRect(band.X, band.Bottom()-1, band.Width, 1), tui.StyledLine(fit(fallback, int(band.Width)), a.look.role(clistyle.RoleMuted)))
		}
	}
	if !a.modalOpen() && !a.composerHover.IsEmpty() && (a.composerHover == actions.keep || a.composerHover == actions.checklist) {
		buffer.SetStyle(a.composerHover, a.look.keycap(true).WithModifier(tui.ModifierUnderlined))
	}
	if label != "" {
		tui.PaintRight(buffer, overflow, tui.StyledLine(label, inputMutedStyle(a.look, projection.focused)))
	}
}
