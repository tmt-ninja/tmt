package ops

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func activityTracks(width int) [7]int {
	tracks := [7]int{19, 11, 7, 0, 7, 5, 0}
	if width >= 64 {
		tracks[3] = 8
	}
	if width >= 84 {
		tracks[3] = 16
	}
	if width >= 54 {
		tracks[6] = 8
	}
	used := -1
	for _, w := range tracks {
		if w > 0 {
			used += w + 1
		}
	}
	tracks[0] = max(0, 19-max(0, used-width))
	return tracks
}

func (a *boardApp) paintActivityAgents(b *tui.Buffer, area tui.Rect) {
	if area.IsEmpty() {
		return
	}
	muted := a.role(clistyle.RoleMuted)
	focused := a.orch.section == sectionAgents
	heading := takeTop(&area, 1)
	paintSectionRule(b, heading, "Agents by TOK", tui.RawLine("/ Search"), false, a.look)
	if focused {
		a.markFocusedRule(b, &heading, nil)
	}
	if area.Height == 0 || area.Width < 5 {
		return
	}
	if area.Height > 2 {
		area.Height--
	}
	area.X += 2
	area.Width -= 4
	tracks := activityTracks(int(area.Width))
	columns := func(y uint16, paint func(int, tui.Rect)) {
		x := area.X
		for i, w := range tracks {
			if w == 0 {
				continue
			}
			if int(x)+w > int(area.Right()) {
				break
			}
			paint(i, tui.NewRect(x, y, uint16(w), 1))
			x += uint16(w + 1)
		}
	}
	header := takeTop(&area, 1)
	b.SetString(header.X, header.Y, strings.Repeat(" ", int(header.Width)), a.role(clistyle.RoleText))
	columns(header.Y, func(i int, r tui.Rect) {
		b.SetString(r.X, r.Y, fit([...]string{"AGENT", "STATE", "TOK", "", "SAVED", "HELD", ""}[i], int(r.Width)), muted)
	})
	if area.Height == 0 {
		return
	}
	rows := a.rows()
	visible := a.activityVisibleRows()
	selected := a.selectedIndex()
	if at := slices.Index(visible, selected); at >= 0 && a.follow {
		a.revealTableRange(PaneRows, at, at+1, area)
	}
	var ids []string
	var total *uint64
	for _, row := range rows {
		if row.Target.Kind == TargetMember {
			ids = append(ids, row.Target.Identity)
			if row.Usage != nil {
				total = ptr(valueOrZero(total) + *row.Usage)
			}
		}
	}
	a.showTable(b, PaneRows, area, len(visible), func(body tui.Rect, offset int) {
		for y := body.Y; y < body.Bottom() && offset < len(visible); y++ {
			index := visible[offset]
			offset++
			row := rows[index]
			target := row.Target
			stripe := tui.NewRect(body.X, y, body.Width, 1)
			active := index == selected && a.workspace.Selected != nil && target == *a.workspace.Selected
			if active {
				fill := a.role(clistyle.RoleSelection)
				if !fill.HasBg {
					fill = fill.WithModifier(tui.ModifierReversed)
				}
				b.SetString(body.X, y, strings.Repeat(" ", int(body.Width)), fill)
			}
			who := []string{target.Identity}
			if target.Kind == TargetDigestAll {
				who = ids
				row.Usage = total
			}
			value := activityTokens(row.Usage)
			state := "—"
			if row.Activity != nil {
				label := row.Activity.label(a.activityStale(), a.nowMS)
				state = stateGlyph(&label.state, a.glyphs()) + " " + label.state
			}
			saved, _, _ := savingsValue(a.digestSavings(who), a.savingsUnit())
			amount := "—"
			if saved != nil {
				amount = *saved
			}
			held, mode := "", ""
			if m, ok := a.heldStatus(target); ok {
				held = strconv.FormatUint(*m.heldCount, 10)
				mode = [...]string{"Auto", "Timed", "Off"}[m.mode]
			}
			fields := [7]string{row.Title, state, value, "", amount, held, mode}
			columns(y, func(i int, r tui.Rect) {
				style := a.role(clistyle.RoleText)
				switch i {
				case 3:
					style = a.role(clistyle.RoleDim)
					fields[i] = a.activitySpark(who, int(r.Width))
				case 4:
					style = a.role(clistyle.RoleWorking)
				case 5:
					style = a.role(clistyle.RoleWaiting)
					a.paintHeldCell(b, stripe, []fieldSlot{{field: FieldHeld, rect: r}}, &row)
				}
				if active {
					if a.look.selection().HasBg {
						style = a.look.selection()
					} else {
						style = style.WithModifier(tui.ModifierReversed)
					}
					if i == 3 {
						style = a.look.selection().Patch(muted)
						a.ink = append(a.ink, r)
					}
				}
				text := fit(fields[i], int(r.Width))
				if i == 1 && row.Activity != nil {
					text = strings.TrimRight(text, " ")
				}
				b.SetString(r.X, y, text, style)
			})
			a.hits = append(a.hits, boardHit{area: stripe, kind: hitRow, row: index, target: target})
		}
	})
	if area.Height > 1 && len(visible) <= tableViewport(area) {
		note := fmt.Sprintf("%d rows", len(visible))
		if tracks[3] == 0 && a.screen.Width < activityTwoColumns {
			note += " · Widen to 79 columns for activity."
		}
		b.SetString(area.X, area.Bottom()-1, fit(note, int(area.Width)), muted.WithoutModifier(tui.ModifierDim))
	}
}

func (a *boardApp) activitySpark(ids []string, width int) string {
	cells := make([]*uint64, width)
	var peak uint64
	for _, id := range ids {
		points := a.activityData.rows[id]
		for i, p := range points {
			if !p.complete && p.coveredMS == 0 && p.inputTokens+p.outputTokens == 0 {
				continue
			}
			at := i * width / len(points)
			cells[at] = ptr(valueOrZero(cells[at]) + p.inputTokens + p.outputTokens)
			peak = max(peak, *cells[at])
		}
	}
	var out strings.Builder
	for _, v := range cells {
		out.WriteString(sparkGlyph(v, max(peak, 1)))
	}
	return out.String()
}
