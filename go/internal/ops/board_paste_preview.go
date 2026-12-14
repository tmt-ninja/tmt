package ops

import (
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The paste preview (composer/paste.rs Preview): a popup over a chip shows
// its fold's source, scrolls, and closes with Esc or q, or when the fold
// changes. File chips' popups join with dropped files.

type pastePreview struct {
	key    draftKey
	id     uint64
	text   tui.Editor
	source string
	// file: a dropped file's popup is built from its facts.
	file   bool
	quote  bool
	scroll tui.ScrollState
}

// pastePreviewArea is the popup over or under anchor inside bounds.
func pastePreviewArea(bounds, anchor tui.Rect, lines int) *tui.Rect {
	width := min(satSub16(bounds.Right(), anchor.X), 64)
	if width < 5 || bounds.Height < 4 || !bounds.Contains(tui.Position{X: anchor.X, Y: anchor.Y}) {
		return nil
	}
	wanted := min(uint16(min(lines+3, 0xffff)), max(bounds.Height/2, 4))
	above := satSub16(anchor.Y, bounds.Y)
	below := satSub16(bounds.Bottom(), anchor.Bottom())
	var y, height uint16
	switch {
	case above >= wanted:
		y, height = anchor.Y-wanted, wanted
	case below >= 4:
		y, height = anchor.Bottom(), min(wanted, below)
	case above >= 4:
		y, height = bounds.Y, min(wanted, above)
	default:
		return nil
	}
	area := tui.NewRect(anchor.X, y, width, height)
	return &area
}

// currentPastePreview is the preview while its fold still holds its source.
func (a *boardApp) currentPastePreview() *pastePreview {
	preview := a.composer.pastePreview
	if preview == nil {
		return nil
	}
	projection := a.composerProjection()
	if projection == nil || projection.key == nil || *projection.key != preview.key || projection.text == nil {
		return nil
	}
	text := projection.text.String()
	for _, fold := range projection.text.Folds() {
		if fold.ID == preview.id && fold.Source.End <= len(text) && text[fold.Source.Start:fold.Source.End] == preview.source {
			return preview
		}
	}
	return nil
}

func (a *boardApp) pastePreviewShown() bool { return a.currentPastePreview() != nil }

func (a *boardApp) openPastePreview(hit pasteHit) {
	if !a.currentPasteHit(hit) {
		return
	}
	if a.conversation.pane == nil || pastePreviewArea(*a.conversation.pane, hit.area, 1) == nil {
		a.say("Not enough room for paste preview; enlarge the conversation pane.")
		return
	}
	if a.input == nil {
		a.focusComposer()
	}
	a.requestPastePreview(hit.key, hit.id, hit.source)
}

func (a *boardApp) requestPastePreview(key draftKey, id uint64, source tui.ByteRange) {
	input := a.input
	if input == nil || input.draftKey == nil || *input.draftKey != key || source.End > input.text.Len() {
		return
	}
	text := input.text.String()[source.Start:source.End]
	_, quote := input.inlineQuotes[id]
	file := false
	if path, ok := filePathOf(text); ok && !quote && !strings.Contains(text, "\n") {
		file = a.composer.files.files[path] != nil
	}
	a.composer.pastePreview = &pastePreview{key: key, id: id, text: tui.NewEditor(text), source: text, file: file, quote: quote}
}

// previewPasteAtCursor opens the preview of the fold at the caret.
func (a *boardApp) previewPasteAtCursor() {
	input := a.input
	if input == nil || input.draftKey == nil {
		return
	}
	cursor := input.text.Cursor()
	folds := input.text.Folds()
	var fold *tui.Fold
	for index := len(folds) - 1; index >= 0; index-- {
		if each := folds[index]; !each.Expanded && (each.Source.Start <= cursor && cursor < each.Source.End || each.Source.End == cursor) {
			fold = &folds[index]
			break
		}
	}
	if fold == nil {
		return
	}
	for _, hit := range a.composer.pasteHits {
		if hit.key == *input.draftKey && hit.id == fold.ID {
			a.openPastePreview(hit)
			return
		}
	}
	// Keyboard selection belongs to the editor, even between paints.
	if pane := a.conversation.pane; pane == nil || pane.Width < 5 || pane.Height < 5 {
		a.say("Not enough room for paste preview; enlarge the conversation pane.")
		return
	}
	a.requestPastePreview(*input.draftKey, fold.ID, fold.Source)
}

// pastePreviewEvent: Esc or q closes; scroll keys and the wheel scroll.
func (a *boardApp) pastePreviewEvent(event tui.Event) {
	if event.Kind == tui.EventKey && event.Key.Kind != tui.KeyRelease &&
		(event.Key.Code.Kind == tui.KeyEsc || event.Key.Code == tui.CharKey('q')) {
		a.composer.pastePreview = nil
		return
	}
	if preview := a.currentPastePreview(); preview != nil {
		preview.scroll.Input(event)
	}
}

// renderPastePreview paints the popup over its chip.
func (a *boardApp) renderPastePreview(buffer *tui.Buffer, body tui.Rect) {
	preview := a.currentPastePreview()
	if preview == nil {
		return
	}
	var anchor *tui.Rect
	for _, hit := range a.composer.pasteHits {
		if hit.key == preview.key && hit.id == preview.id {
			area := hit.area
			anchor = &area
			break
		}
	}
	if anchor == nil {
		a.composer.pastePreview = nil
		return
	}
	bounds := body
	if a.conversation.pane != nil {
		bounds = a.conversation.pane.Intersect(body)
	}
	width := satSub16(min(satSub16(bounds.Right(), anchor.X), 64), 4)
	text := preview.text.String()
	var editor tui.Editor
	var title string
	if path, ok := filePathOf(preview.source); ok && preview.file && a.composer.files.files[path] != nil {
		editor, title = tui.NewEditor(filePopup(path, a.composer.files.files[path])), "File · "+fileName(path)
	} else {
		editor, title = pasteSourcePreview(text, preview.quote)
	}
	layout := editor.Layout(width)
	outer := pastePreviewArea(bounds, *anchor, len(*layout.Lines))
	if outer == nil {
		a.composer.pastePreview = nil
		return
	}
	modal := tui.Modal{Placement: tui.PlacementBody}
	areas := modal.Areas(*outer, [2]uint16{outer.Width, outer.Height}, false, false)
	look := a.look
	base := look.role(clistyle.RoleText).Patch(look.role(clistyle.RoleAttachment))
	border := look.role(clistyle.RoleAttachmentInk).Patch(look.role(clistyle.RoleAttachment))
	modal.Paint(areas, buffer, look.Theme, look.Depth)
	buffer.SetStyle(*outer, base)
	tui.Outline{Title: tui.RawLine(" " + title + " "), Border: border, TitleStyle: border}.Paint(*outer, buffer)
	preview.scroll.Update(areas.Content, len(*layout.Lines), nil)
	layout.Paint(buffer, areas.Content, preview.scroll.Offset(), tui.ByteRange{}, base, base)
	detailed := preview.scroll.Position() + " · ↑↓ scroll · Esc close"
	hint := "Esc close"
	switch {
	case clistyle.DisplayWidth(detailed) <= int(areas.Position.Width):
		hint = detailed
	case areas.Position.Width >= 23:
		hint = "↑↓ scroll · Esc close"
	}
	tui.PaintLeft(buffer, areas.Position, tui.StyledLine(hint, border))
}

// pasteSourcePreview is a paste's or quote's shown text and title.
func pasteSourcePreview(text string, quote bool) (tui.Editor, string) {
	var chars, lines int
	if quote {
		// Admission already removed the terminal break; a final empty line
		// is quoted content.
		chars, lines = utf8.RuneCountInString(text), strings.Count(text, "\n")+1
	} else {
		chars, lines = pasteCounts(text)
	}
	unit := "lines"
	if lines == 1 {
		unit = "line"
	}
	shown := text
	if !quote {
		// A terminal break ends the last line; further blank lines stay.
		for _, end := range []string{"\r\n", "\n", "\r"} {
			if trimmed, ok := strings.CutSuffix(text, end); ok {
				shown = trimmed
				break
			}
		}
	}
	kind := "Pasted"
	if quote {
		kind = "Quote"
	}
	return tui.NewEditor(shown), kind + " · " + groupedNumber(chars) + " chars · " + groupedNumber(lines) + " " + unit
}
