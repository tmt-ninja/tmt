package ops

import (
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
	"github.com/tmt-ninja/tmt/go/internal/tuicomponents"
)

// Measure column parts: stat tiles (stat_tiles.rs), the Timers band
// (overview/composition/lower.rs) and its footer (timer_rows.rs footer).

const statTileRows = 3

type statTile struct {
	label         string
	value, detail tui.Line
}

// statTracks is the one track owner for tile fitting and paint.
func statTracks(area tui.Rect, count int) []tui.Rect {
	if area.IsEmpty() || count == 0 {
		return nil
	}
	count = min(count, 4, int((area.Width+2)/3))
	usable := satSub16(area.Width, uint16(max(count-1, 0)))
	width := usable / uint16(count)
	x := area.X
	tracks := make([]tui.Rect, 0, count)
	for index := range count {
		w := width
		if index+1 == count {
			w = satSub16(area.Right(), x)
		}
		rect := tui.NewRect(x, area.Y, w, min(area.Height, statTileRows))
		if index+1 < count {
			x = satAdd16(rect.Right(), 1)
		}
		tracks = append(tracks, rect)
	}
	return tracks
}

func paintStatTiles(buffer *tui.Buffer, area tui.Rect, tiles []statTile, look Look) []tui.Rect {
	drawn := statTracks(area, len(tiles))
	for index, rect := range drawn {
		tile := tiles[index]
		text := tui.NewRect(rect.X+min(rect.Width, 1), rect.Y, satSub16(rect.Width, 2), rect.Height)
		lines := []tui.Line{tui.StyledLine(tile.label, look.role(clistyle.RoleMuted)), tile.value, tile.detail}
		for row, line := range lines[:min(len(lines), int(rect.Height))] {
			if line.Width() > int(text.Width) && len(line.Spans) > 0 {
				prefix := 0
				for _, span := range line.Spans[:len(line.Spans)-1] {
					prefix += span.Width()
				}
				last := &line.Spans[len(line.Spans)-1]
				last.Content = fit(last.Content, max(int(text.Width)-prefix, 0))
			}
			tui.PaintLeft(buffer, tui.NewRect(text.X, text.Y+uint16(row), text.Width, 1), line)
		}
		if index+1 < len(drawn) {
			for y := rect.Y; y < rect.Bottom(); y++ {
				tui.PaintLeft(buffer, tui.NewRect(rect.Right(), y, 1, 1), tui.StyledLine("│", look.role(clistyle.RoleDim)))
			}
		}
	}
	return drawn
}

// keyHintsLine paints already fitted effective-binding hints.
func keyHintsLine(hints [][2]string, look Look, keyStyle tui.Style, separator string) tui.Line {
	var spans []tui.Span
	for index, hint := range hints {
		if index > 0 {
			spans = append(spans, tui.StyledSpan(separator, look.role(clistyle.RoleMuted)))
		}
		spans = append(spans, tui.StyledSpan(hint[0], keyStyle.WithModifier(tui.ModifierBold)),
			tui.StyledSpan(" "+hint[1], look.role(clistyle.RoleMuted)))
	}
	return tui.LineFromSpans(spans...)
}

// timerFooter offers the rest of the timers: whole hints only.
func timerFooter(more int, key string, width int, look Look) tui.Line {
	available := max(width-2, 0)
	moreText := ""
	if more > 0 {
		moreText = tuicomponents.MoreHint{}.Label(uint64(more), tuicomponents.MoreDirectionTruncated, false)
	}
	spans := []tui.Span{tui.RawSpan(" ")}
	shortcut := ""
	if key != "" {
		shortcut = keyLabel(key) + " timers"
	}
	hint := func() []tui.Span {
		return keyHintsLine([][2]string{{keyLabel(key), "timers"}}, look, look.role(clistyle.RoleText), " · ").Spans
	}
	switch {
	case moreText != "" && shortcut != "" && clistyle.DisplayWidth(moreText)+3+clistyle.DisplayWidth(shortcut) <= available:
		spans = append(spans, tui.StyledSpan(moreText, look.role(clistyle.RoleMuted)), tui.StyledSpan(" · ", look.role(clistyle.RoleDim)))
		spans = append(spans, hint()...)
	case shortcut != "" && clistyle.DisplayWidth(shortcut) <= available:
		spans = append(spans, hint()...)
	case moreText != "" && clistyle.DisplayWidth(moreText) <= available:
		spans = append(spans, tui.StyledSpan(moreText, look.role(clistyle.RoleMuted)))
	case moreText == "" && shortcut == "" && available >= 11:
		spans = append(spans, tui.StyledSpan("Open timers", look.role(clistyle.RoleMuted)))
	default:
		return tui.Line{}
	}
	return tui.LineFromSpans(spans...)
}

// timersTitle is "Timers", or "Timers · global" while visibility narrows the tree.
func (a *boardApp) timersTitle() string {
	snapshot := a.snapshot()
	if len(a.workspace.Visibility.Scope) == 0 && (a.workspace.Visibility.RevealHidden || snapshot == nil || snapshot.HiddenCount == 0) {
		return "Timers"
	}
	return "Timers · global"
}

// paintTimersBand paints one row of the Timers band.
func (a *boardApp) paintTimersBand(buffer *tui.Buffer, model timersModel, slot tui.Rect, row int) {
	look := a.look
	switch {
	case row == 0:
		paintSectionRule(buffer, slot, model.title, neutralLine(model.note, look), a.focused() == PaneRows, look)
	case row <= max(len(model.rows), 1):
		if row-1 < len(model.rows) {
			tui.PaintLeft(buffer, slot, highlightLine(timerRowLine(model.rows[row-1], int(slot.Width), look), a.workspace.Query))
		} else {
			paintEmptyState(buffer, tui.NewRect(satAdd16(slot.X, 1), slot.Y, satSub16(slot.Width, 1), 1), model.empty, nil, look)
		}
	case row == model.height()-1:
		key := ""
		if a.input == nil && !a.modalOpen() && !a.loading {
			bindings := a.bindings()
			if action := bindings["c"]; action != nil && uiIs(action, "AllTimers") {
				key = "c"
			} else {
				for _, event := range sortedEvents(bindings) {
					if uiIs(bindings[event], "AllTimers") {
						key = event
						break
					}
				}
			}
		}
		footer := timerFooter(model.total-len(model.rows), key, int(slot.Width), look)
		tui.PaintLeft(buffer, slot, footer)
		if width := min(footer.Width(), int(slot.Width)); width > 1 && a.cron.cron != nil && !a.modalOpen() && !a.loading {
			a.addHit(tui.NewRect(slot.X+1, slot.Y, uint16(width-1), 1), hitAllRoomTimers, 0)
		}
	}
}
