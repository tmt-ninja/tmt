package ops

import (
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

// composerRows is the empty box plus the info line.
func composerRows(padded bool) uint16 { return 1 + composerPadding(padded) + 1 }

type composerProjection struct {
	recipient string
	hasKey    bool
}

// composerProjection is the conversation the composer writes to, while no
// other input owns the keyboard.
func (a *boardApp) composerProjection() *composerProjection {
	target := a.messageTarget()
	snapshot := a.snapshot()
	if target == nil || snapshot == nil || a.input != nil || !snapshot.Roster.contains(*target) {
		return nil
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
	return &composerProjection{recipient: name, hasKey: a.view.meID != nil}
}

// composerStart is the key that starts a message.
func (a *boardApp) composerStart() string {
	bindings := a.bindings()
	starts := func(action *Action) bool {
		return action != nil && (action.Verb == "reply" || action.Verb == "talk") && a.rowAllows(action)
	}
	if starts(bindings["enter"]) {
		return "enter"
	}
	for _, event := range sortedEvents(bindings) {
		if starts(bindings[event]) {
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

// paintComposerBox paints the empty box and its placeholder.
func paintComposerBox(buffer *tui.Buffer, area tui.Rect, recipient string, colab bool, start string, padded bool, look Look) {
	infoRows := uint16(0)
	if area.Height >= 2 {
		infoRows = 1
	}
	wanted := min(max(1+composerPadding(padded), 1), composerMaxText+2*composerPadRows)
	rows := min(satSub16(area.Height, infoRows), wanted)
	bottom := satSub16(area.Bottom(), infoRows)
	box := tui.NewRect(area.X, satSub16(bottom, rows), area.Width, rows)
	base := inputFieldStyle(look, false)
	for y := box.Y; y < box.Bottom(); y++ {
		tui.PaintLeft(buffer, tui.NewRect(box.X, y, box.Width, 1), tui.StyledLine(strings.Repeat(" ", int(box.Width)), base))
	}
	inset := satSub16(area.Width, composerEditorWidth(area.Width)) / 2
	pad := uint16(0)
	if padded {
		pad = min(satSub16(rows, wanted-composerPadding(padded))/2, composerPadRows)
	}
	editor := tui.NewRect(box.X+inset, box.Y+pad, satSub16(box.Width, inset*2), box.Height-2*pad)
	if editor.IsEmpty() {
		return
	}
	muted, key := inputMutedStyle(look, false), base.WithModifier(tui.ModifierBold)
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
}

// paintComposerInfo is the unfocused info line: the recipient, then the
// mention and checklist keys.
func paintComposerInfo(buffer *tui.Buffer, area tui.Rect, name string, checklist bool, look Look) {
	if area.IsEmpty() || area.Height < 2 {
		return
	}
	line := tui.NewRect(area.X, area.Bottom()-1, area.Width, 1)
	dim := look.role(clistyle.RoleDim)
	left := tui.LineFromSpans(tui.StyledSpan(singleLine(name), dim.WithModifier(tui.ModifierBold)))
	hints := func(words bool, gap string) tui.Line {
		items := [][2]string{{"@", " mention"}}
		if checklist {
			items = append(items, [2]string{"^L", " checklist"})
		}
		var spans []tui.Span
		for index, item := range items {
			if index > 0 {
				spans = append(spans, tui.RawSpan(gap))
			}
			spans = append(spans, tui.StyledSpan(item[0], dim))
			if words {
				spans = append(spans, tui.StyledSpan(item[1], dim))
			}
		}
		return tui.LineFromSpans(spans...)
	}
	right := hints(false, "  ")
	switch width := int(line.Width); {
	case left.Width()+hints(true, "    ").Width()+2 <= width:
		right = hints(true, "    ")
	case left.Width()+hints(true, "  ").Width()+2 <= width:
		right = hints(true, "  ")
	case left.Width()+right.Width()+2 <= width:
	case right.Width()+2 > width:
		right = tui.StyledLine("@", dim)
	}
	rightWidth := uint16(min(right.Width(), int(line.Width)))
	tui.PaintLeft(buffer, tui.NewRect(line.X, line.Y, satSub16(line.Width, rightWidth+2), 1), left)
	tui.PaintLeft(buffer, tui.NewRect(line.Right()-rightWidth, line.Y, rightWidth, 1), right)
}

// paintComposer is final_input for the unfocused composer.
func (a *boardApp) paintComposer(buffer *tui.Buffer, body tui.Rect) {
	projection := a.composerProjection()
	if projection == nil || a.inputBand == nil {
		return
	}
	band := a.inputBand.Intersect(body)
	// A modal hides the unfocused composer; a focused one is Talk's (S5).
	if band.IsEmpty() || a.modalOpen() {
		return
	}
	start := "click"
	if key := a.composerStart(); key != "" {
		start = keyLabel(key)
	}
	checklist := a.conversationChecklistKey() != nil
	padded := composerPadded(a.screen.Height)
	// # completes Colab pages only once work references are known (#7500);
	// the board reads none until the work snapshot is ported.
	paintComposerBox(buffer, band, projection.recipient, false, start, padded, a.look)
	paintComposerInfo(buffer, band, projection.recipient, !a.modalOpen() && a.ctrlLIsChecklist() && checklist, a.look)
}
