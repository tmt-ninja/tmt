package ops

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func activityTracks(width int, live bool) [7]int {
	tracks := [7]int{19, 11, 7, 0, 7, 5, 0}
	// The two-column layout leaves 44–63 cells at common terminal sizes.
	if live && width >= 44 && width < 64 {
		tracks[1], tracks[3], tracks[4], tracks[5] = 9, 6, 5, 4
	}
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
	paintSectionRule(b, heading, "Agents by TOK  /  "+a.liveWindowLabel(), tui.RawLine("Saved · "+a.digestWindow.label()), false, a.look)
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
	tracks := activityTracks(int(area.Width), a.liveBoard())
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
	projection := &a.activityData.projection
	ids, total := projection.ids, projection.total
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
			partial := projection.partial
			if target.Kind != TargetDigestAll && row.Usage != nil {
				_, partial = activityUsage(a.activityData.rows[target.Identity])
			}
			if row.Usage != nil && partial {
				value = "≥" + value
			}
			state := "—"
			if row.Activity != nil {
				label := row.Activity.label(a.activityStale(), a.nowMS)
				primary, task, todo := a.activityProjection(&row, label, tracks[1])
				state = ""
				for _, part := range primary {
					state += part.Content
				}
				for _, extra := range []*tui.Span{task, todo} {
					if extra != nil {
						state += extra.Content
					}
				}
			}
			amount := activitySaved(a.activitySavings(who), a.activityUnit())
			fields := [7]string{row.Title, state, value, "", amount, a.activityHeld(who), a.orch.deliveryTag(target.Identity)}
			columns(y, func(i int, r tui.Rect) {
				style := a.role(clistyle.RoleText)
				switch i {
				case 3:
					style = a.role(clistyle.RoleDim)
					width := int(r.Width)
					if target.Kind == TargetDigestAll {
						if projection.sparkWidth != width {
							projection.spark = a.activitySpark(ids, width)
							projection.sparkWidth = width
						}
						fields[i] = projection.spark
					} else {
						fields[i] = a.activitySpark(who, width)
					}
				case 4:
					style = a.role(clistyle.RoleWorking)
				case 5:
					style = a.role(clistyle.RoleWaiting)
					if target.Kind == TargetMember && fields[i] != "" {
						a.digest.painting = append(a.digest.painting, heldCell{r, stripe, target, singleLine(row.Title)})
					}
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
				if i == 3 && target.Kind == TargetMember {
					a.memberBar(b, r, target.Identity, active)
				} else if i == 3 && a.liveBoard() {
					a.addSweep(b, r, a.activityAt(who...))
				}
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

func activitySaved(s savingsSummary, unit SavingsUnit) string {
	bound := func(amount string, included int) string {
		if included < s.total {
			return "≥" + amount
		}
		return amount
	}
	switch unit {
	case SavingsCost:
		if s.cost.value != nil {
			return bound(usdCompact(*s.cost.value), s.cost.included)
		}
	case SavingsPercent:
		if s.percent.value != nil {
			return percentText(uint16(*s.percent.value))
		}
	default:
		if s.tokens != nil {
			return bound(sourceTokens(*s.tokens), s.included)
		}
	}
	return "—"
}

func (a *boardApp) activityHeld(ids []string) string {
	var total uint64
	for _, id := range ids {
		m, ok := a.heldStatus(OpsTarget{Kind: TargetMember, Identity: id})
		if !ok || total+*m.heldCount < total {
			return ""
		}
		total += *m.heldCount
	}
	if total == 0 {
		return ""
	}
	return strconv.FormatUint(total, 10)
}

// Only focus and plan overrides belong beside the member's held count.
func (s *orchState) deliveryTag(id string) string {
	snapshot := s.snapshot()
	if snapshot == nil || id == "" {
		return ""
	}
	for _, m := range snapshot.document.members {
		if m.identityID != id {
			continue
		}
		r := m.effective.receiving
		switch {
		case m.effective.state.source.kind == "focus" || r.source.kind == "focus":
			return "focus"
		case r.source.kind != "plan":
			return ""
		case r.value == nil:
			return "—"
		case r.value.mode == receivingBatch && r.value.intervalMS%60_000 == 0:
			return fmt.Sprintf("◷ %dm", r.value.intervalMS/60_000)
		default:
			return r.value.label()
		}
	}
	return ""
}

func (a *boardApp) activitySpark(ids []string, width int) string {
	if a.activityData.window != a.digestWindow {
		return strings.Repeat("·", width)
	}
	cells := make([]*uint64, width)
	var peak uint64
	for _, id := range ids {
		points := a.activityData.rows[id]
		for i, p := range points {
			if !p.complete && p.inputTokens+p.outputTokens == 0 {
				continue
			}
			at := i * width / len(points)
			addBucket(&cells[at], p.inputTokens+p.outputTokens)
			peak = max(peak, *cells[at])
		}
	}
	var out strings.Builder
	for _, v := range cells {
		out.WriteString(sparkGlyph(v, max(peak, 1)))
	}
	return out.String()
}
