package ops

import (
	"fmt"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The Measure column of the Agents tab (overview/composition/measure.rs):
// Overview's lower modules for the selected squad or member. Each section
// paints only when it fits whole.

const (
	measureDigestRows    = 5
	measureExchangeMin   = 4
	measureExchangeLimit = 6
)

func (a *boardApp) renderMeasure(buffer *tui.Buffer, area tui.Rect) {
	snapshot := a.snapshot()
	if snapshot == nil {
		return
	}
	look := a.look
	summary := a.overviewSummary()
	selected := a.workspace.Selected
	var selectedSquad *OpsSquad
	if selected != nil && selected.Kind == TargetSquad {
		for i := range snapshot.Roster.Squads {
			if snapshot.Roster.Squads[i].RoomID == selected.Room {
				selectedSquad = &snapshot.Roster.Squads[i]
			}
		}
	}
	y, bottom := area.Y, area.Bottom()
	focused := a.focused() == PaneReplies
	if area.Height >= 2 {
		top := a.paintTalkMeasure(buffer, tui.NewRect(area.X, y, area.Width, 1), selected, 0)
		title := "All agents"
		switch {
		case selected != nil && selected.Kind == TargetMember:
			title = "Measure"
			if name, ok := Str(snapshot.Rows[*selected].Get("name")); snapshot.Rows[*selected] != nil && ok {
				title = name
			}
		case selected != nil && selected.Kind == TargetSquad:
			title = "Measure"
			if selectedSquad != nil {
				title = selectedSquad.Name
			}
		}
		paintSectionRule(buffer, top, safe(title), tui.Line{}, focused, look)
		y++
	}
	if selected != nil && selected.Kind == TargetMember && satSub16(bottom, y) >= 2 {
		row := tui.ButtonRow{Theme: look.Theme, Depth: look.Depth, Align: clistyle.AlignLeft, Active: !a.modal && !a.searching}
		row.Paint(buffer, tui.NewRect(area.X, y, area.Width, 1), []tui.Button{tui.SecondaryButton("Observed values")})
		y += 2
	}
	rule := func(at uint16, title string, note tui.Line) {
		paintSectionRule(buffer, tui.NewRect(area.X, at, area.Width, 1), title, note, focused, look)
	}
	timers := a.projectTimers(nil, a.timersTitle(), a.workspace.Query)
	var member *OpsTarget
	var memberRow *Object
	if selected != nil && selected.Kind == TargetMember {
		if row := snapshot.Rows[*selected]; row != nil {
			member, memberRow = selected, row
		}
	}
	if member != nil && satSub16(bottom, y) >= statTileRows && area.Width >= 40 {
		var squad *OpsSquad
		if member.HasRoom {
			for i := range snapshot.Roster.Squads {
				if snapshot.Roster.Squads[i].RoomID == member.Room {
					squad = &snapshot.Roster.Squads[i]
				}
			}
		}
		a.renderMemberTiles(buffer, tui.NewRect(area.X, y, area.Width, bottom-y), &y, memberRow, *member, squad)
		y++
	} else if satSub16(bottom, y) >= statTileRows && area.Width >= 40 {
		tokens := "—"
		if selectedSquad != nil {
			if total, partial, known := a.overviewSquadUsage(selectedSquad); known {
				tokens = map[bool]string{true: "~", false: ""}[partial] + sourceTokens(total)
			}
		} else {
			sum, exact, known := uint64(0), true, true
			for i := range snapshot.Roster.Squads {
				squad := &snapshot.Roster.Squads[i]
				if !a.workspace.Visibility.shows(squad.RoomID, snapshot.Preferences) {
					continue
				}
				total, partial, ok := a.overviewSquadUsage(squad)
				if !ok {
					known = false
					break
				}
				sum, exact = sum+total, exact && !partial
			}
			if known {
				tokens = map[bool]string{true: "", false: "~"}[exact] + sourceTokens(sum)
			}
		}
		text := func(value string) tui.Line { return tui.StyledLine(value, look.role(clistyle.RoleText)) }
		digest := a.digestRows(summary)[2]
		if !a.digestMatches() {
			digest.key = savingsRangeHint(int(statTracks(area, 4)[2].Width) - 2)
		}
		paintStatTiles(buffer, tui.NewRect(area.X, y, area.Width, statTileRows), []statTile{
			{label: a.tokRange().Caption(), value: text(tokens)},
			{label: "STATE", value: text(fmt.Sprintf("%d working · %d unknown", summary.working, summary.unknownActivity))},
			{label: "DIGEST", value: text(digest.amountText()), detail: tui.StyledLine(digest.key, look.role(clistyle.RoleMuted))},
			{label: "TIMERS", value: text(fmt.Sprintf("%d jobs", timers.total))},
		}, look)
		y += statTileRows + 1
	}
	if satSub16(bottom, y) >= measureExchangeMin && area.Width >= 40 {
		y += a.renderExchanges(buffer, tui.NewRect(area.X, y, area.Width, bottom-y), selectedSquad)
	}
	if height := timers.height(); int(satSub16(bottom, y)) >= height {
		for row := range height {
			a.paintTimersBand(buffer, timers, tui.NewRect(area.X, y+uint16(row), area.Width, 1), row)
		}
		y += uint16(height) + 1
	}
	if a.overviewPanels().Shown(OverviewDigest) && satSub16(bottom, y) > measureDigestRows {
		rule(y, "Digest", tui.Line{})
		for row, metric := range a.digestRows(summary) {
			metric.paint(buffer, tui.NewRect(area.X, y+1+uint16(row), area.Width, 1), look)
		}
		y += measureDigestRows + 2
	}
	if satSub16(bottom, y) >= 8 {
		height := satSub16(bottom, y+1)
		matrix := a.projectDigestMatrix(height)
		note := "widen pane"
		if paintDigestMatrix(buffer, tui.NewRect(area.X, y+1, area.Width, height), matrix.rows, look) {
			note = matrix.note
		}
		rule(y, "Digest by agent", neutralLine(note, look))
	}
}

// The overview projection already tracks roster, scope and hidden rooms.
// Only a different room or traffic sample changes the ranking inside it.
type exchangeRanking struct {
	room    string
	traffic *exchangeTraffic
	ranked  []exchangeParticipant
}

func (a *boardApp) rankedExchanges(squad *OpsSquad, traffic *exchangeTraffic) []exchangeParticipant {
	room := ""
	if squad != nil {
		room = squad.RoomID
	}
	if p := a.overview.exchanges; p != nil && p.room == room && p.traffic == traffic {
		return p.ranked
	}
	snapshot := a.snapshot()
	var ids []string
	if squad != nil {
		ids = squad.Members
	} else {
		for _, each := range snapshot.Roster.Squads {
			if a.workspace.Visibility.shows(each.RoomID, snapshot.Preferences) {
				ids = append(ids, each.Members...)
			}
		}
	}
	seen := map[string]bool{}
	var participants []exchangeParticipant
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		if member := snapshot.Roster.Members[id]; member != nil {
			participants = append(participants, exchangeParticipant{id, member.Name})
		}
	}
	ranked := byTraffic(participants, traffic)
	a.overview.exchanges = &exchangeRanking{room, traffic, ranked}
	return ranked
}

// renderExchanges is the "Exchanges · <range>" section; it returns the
// rows it took, with one blank row after.
func (a *boardApp) renderExchanges(buffer *tui.Buffer, area tui.Rect, squad *OpsSquad) uint16 {
	look := a.look
	traffic := a.flow.traffic
	if report := a.reportFor(a.tokRange()); traffic == nil && report != nil {
		traffic = report.exchange
	}
	ranked := a.rankedExchanges(squad, traffic)
	var selected *string
	if target := a.workspace.Selected; target != nil && target.Kind == TargetMember {
		selected = &target.Identity
	}
	paintSectionRule(buffer, tui.NewRect(area.X, area.Y, area.Width, 1), "Exchanges · "+a.flowLabel(), tui.Line{}, a.focused() == PaneReplies, look)
	body := tui.NewRect(area.X+1, area.Y+1, satSub16(area.Width, 1), min(satSub16(area.Height, 1), measureExchangeLimit+1))
	if len(ranked) == 0 {
		paintEmptyState(buffer, body, "No agents observed.", nil, look)
		return 3
	}
	paintExchangeMatrix(buffer, body, ranked, selected, traffic, look, exchangeOptions{limit: measureExchangeLimit, sum: true})
	return 1 + min(body.Height, 1+uint16(min(len(ranked), measureExchangeLimit))) + 1
}

// safe is render::safe: sanitized, then table-escaped.
func safe(text string) string { return clistyle.Escape(sanitize(text)) }
