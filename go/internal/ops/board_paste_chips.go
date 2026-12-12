package ops

import (
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Paste chips (composer/paste.rs): folded pastes paint as chips over the
// composer's editor, the editor staying the only source of sent bytes.
// File facts and quote chips join with their owners.

// pasteHit is one painted chip and its remove mark.
type pasteHit struct {
	area, remove tui.Rect
	key          draftKey
	id           uint64
	source       tui.ByteRange
	label        string
}

// chipDisplay keeps the editor's admitted cell width (paste.rs display).
func chipDisplay(label string, width int, ascii bool) (string, int) {
	if width == 0 {
		return "", 0
	}
	content := strings.TrimSuffix(label, " ×")
	if ascii {
		content = strings.ReplaceAll(strings.TrimPrefix(content, "⧉ "), " · ", " ")
	}
	return fitChip(content, width, ascii)
}

// fitChip is the chip's cells: the remove mark at the end, `[… x]` in ASCII.
func fitChip(content string, width int, ascii bool) (string, int) {
	suffix := " ×"
	if ascii {
		content, suffix = "["+content, " x]"
	}
	if width < clistyle.DisplayWidth(suffix) {
		mark := "×"
		if ascii {
			mark = "x"
		}
		return mark + strings.Repeat(" ", width-1), 0
	}
	visible := content + suffix
	if clistyle.DisplayWidth(visible) > width {
		visible = fit(content, width-clistyle.DisplayWidth(suffix)) + suffix
	}
	remove := clistyle.DisplayWidth(visible) - 1
	if ascii {
		remove = clistyle.DisplayWidth(visible) - 2
		visible = strings.ReplaceAll(visible, "…", ".")
	}
	if pad := width - clistyle.DisplayWidth(visible); pad > 0 {
		visible += strings.Repeat(" ", pad)
	}
	return visible, remove
}

// paintPasteChips paints each folded paste over its editor cells.
func (a *boardApp) paintPasteChips(buffer *tui.Buffer, projection *composerProjection, area tui.Rect, skip int) {
	if projection.text == nil || projection.key == nil || area.IsEmpty() || len(projection.text.Folds()) == 0 {
		return
	}
	text := projection.text
	layout := text.Layout(area.Width)
	ascii := a.look.Depth == clistyle.NoColor || a.asciiGlyphs
	base := a.look.role(clistyle.RoleAttachmentInk).Patch(a.look.role(clistyle.RoleAttachment))
	selected := text.Selection()
	lines := *layout.Lines
	for row := skip; row < len(lines) && row-skip < int(area.Height); row++ {
		for _, cell := range lines[row].Cells {
			var fold *tui.Fold
			for index := range text.Folds() {
				if each := &text.Folds()[index]; !each.Expanded && each.Source == cell.Source {
					fold = each
					break
				}
			}
			if fold == nil {
				continue
			}
			rect := tui.NewRect(area.X+uint16(cell.Column), area.Y+uint16(row-skip), uint16(cell.Width), 1).Intersect(area)
			if rect.IsEmpty() {
				continue
			}
			label, remove := chipDisplay(fold.Label, int(rect.Width), ascii)
			if _, quote := projection.quotes[fold.ID]; !quote && !strings.HasPrefix(fold.Label, "⧉") {
				if path, ok := filePathOf(text.String()[fold.Source.Start:fold.Source.End]); ok {
					if info := a.composer.files.files[path]; info != nil {
						label, remove = fitChip(fileContent(path, info, ascii), int(rect.Width), ascii)
					}
				}
			}
			style := base
			if fold.Source.Start < selected.End && fold.Source.End > selected.Start {
				style = base.WithModifier(tui.ModifierReversed)
			}
			tui.PaintLeft(buffer, rect, tui.StyledLine(label, style))
			a.composer.pasteHits = append(a.composer.pasteHits, pasteHit{area: rect, remove: tui.NewRect(rect.X+uint16(remove), rect.Y, 1, 1),
				key: *projection.key, id: fold.ID, source: fold.Source, label: fold.Label})
		}
	}
}

// focusComposer opens the composer as its start key would (composer.rs
// focus_composer).
func (a *boardApp) focusComposer() {
	name := "talk"
	if a.tab == TabAgents {
		if key := a.composerStart(); key != "" && a.bindings()[key] != nil {
			a.perform(a.bindings()[key])
			return
		}
		name = "reply"
	}
	a.perform(mustParseAction(name))
}

// currentPasteHit: the chip still shows that fold in the projected draft.
func (a *boardApp) currentPasteHit(hit pasteHit) bool {
	projection := a.composerProjection()
	if projection == nil || projection.key == nil || *projection.key != hit.key || projection.text == nil {
		return false
	}
	for _, fold := range projection.text.Folds() {
		if fold.ID == hit.id && fold.Source == hit.source && fold.Label == hit.label && !fold.Expanded {
			return true
		}
	}
	return false
}

// pasteChipMouse: a press on a chip's mark removes its paste; elsewhere on
// the chip opens its preview.
func (a *boardApp) pasteChipMouse(event tui.MouseEvent) bool {
	if !left(event, tui.MouseDown) {
		return false
	}
	at := tui.Position{X: event.Column, Y: event.Row}
	var hit *pasteHit
	for index := range a.composer.pasteHits {
		if a.composer.pasteHits[index].area.Contains(at) {
			hit = &a.composer.pasteHits[index]
			break
		}
	}
	if hit == nil {
		return false
	}
	if !a.currentPasteHit(*hit) {
		return true
	}
	if !hit.remove.Contains(at) {
		a.openPastePreview(*hit)
		return true
	}
	if a.input == nil {
		a.focusComposer()
	}
	if input := a.input; input != nil && input.draftKey != nil && *input.draftKey == hit.key {
		input.removeFold(hit.id, hit.source)
		a.rememberDraft()
		a.updateMentions()
	}
	return true
}
