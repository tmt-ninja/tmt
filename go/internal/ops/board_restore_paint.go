package ops

import (
	"fmt"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func (p *teamPlan) counts() (int, int, int) {
	var start, stay int
	for _, m := range p.members {
		switch m.outcome {
		case "starts", "started":
			start++
		case "stays", "stayed":
			stay++
		}
	}
	return start, stay, len(p.members) - start - stay
}

func teamCount(n int) string { return fmt.Sprintf("%d %s", n, plural(n, "member", "members")) }

func (r *teamRestore) buttons() []tui.Button {
	if r.readError != "" {
		return []tui.Button{tui.PrimaryButton("Try again"), tui.SecondaryButton("Back")}
	}
	if r.plan == nil || r.stage == teamResults {
		return []tui.Button{tui.PrimaryButton("Back")}
	}
	if r.stage == teamWhere {
		return []tui.Button{tui.PrimaryButton("Next"), tui.SecondaryButton("Cancel")}
	}
	start, _, _ := r.plan.counts()
	label := "Restore " + teamCount(start)
	if start == 0 && r.plan.windows == 0 {
		label = "Nothing to open"
	} else if start == 0 {
		label = "Restore windows"
	}
	return []tui.Button{tui.PrimaryButton(label).WithEnabled(start > 0 || r.plan.windows > 0), tui.SecondaryButton("Back")}
}

type restoreLine struct {
	text string
	role clistyle.Role
}

func (r *teamRestore) report(width uint16) []restoreLine {
	var lines []restoreLine
	add := func(text string, role clistyle.Role) {
		for _, line := range tui.TextLines(text, width, tui.WrapFlow()) {
			lines = append(lines, restoreLine{line, role})
		}
	}
	if r.notice != "" {
		add(r.notice, clistyle.RoleWaiting)
	}
	if r.readError != "" {
		add(r.readError, clistyle.RoleWaiting)
	}
	p := r.plan
	if p == nil {
		return lines
	}
	start, stay, missing := p.counts()
	summary := fmt.Sprintf("%s · ↻ %d to start · ● %d running · ◆ %d missing", teamCount(len(p.members)), start, stay, missing)
	heading := "Open in place"
	if r.host != "" {
		heading = "Open in " + teamHostName(r.host)
	}
	actions := [3]string{"↻ starts", "● stays", "◆ missing"}
	if r.stage == teamResults {
		summary = fmt.Sprintf("%s · ✓ %d started · ● %d stayed · ◆ %d failed", teamCount(len(p.members)), start, stay, missing)
		heading = "Started"
		actions = [3]string{"✓ started", "● stayed", "◆ failed"}
	}
	add(summary, clistyle.RoleText)
	if p.windows > 0 {
		n := int(p.windows)
		verb := plural(n, "opens too", "open too")
		if r.stage == teamResults {
			verb = plural(n, "was in the plan", "were in the plan")
		}
		add(fmt.Sprintf("%d %s without a member %s", n, plural(n, "window", "windows"), verb), clistyle.RoleMuted)
	}
	if p.partial {
		add("Restore incomplete. Check the report and your windows.", clistyle.RoleWaiting)
	}
	for group, title := range []string{heading, "Left alone", "Needs you"} {
		first := true
		for _, m := range p.members {
			index := 2
			switch m.outcome {
			case "starts", "started":
				index = 0
			case "stays", "stayed":
				index = 1
			}
			if group != index {
				continue
			}
			if first {
				add(title, clistyle.RoleAccent)
				first = false
			}
			detail := m.from
			if group == 1 {
				detail = m.to
			} else if m.to != "" && m.to != m.from {
				if detail != "" {
					detail += " → "
				}
				detail += m.to
			}
			if group == 2 {
				detail = m.reason
				if m.next != "" {
					detail += " · " + m.next
				} else {
					detail += " · Check this member in Agents."
				}
			}
			text := fmt.Sprintf("  %-16s %s", m.name, actions[group])
			if detail != "" {
				text += " · " + detail
			}
			add(text, []clistyle.Role{clistyle.RoleWorking, clistyle.RoleText, clistyle.RoleWaiting}[group])
		}
	}
	if start == 0 && p.windows == 0 && r.stage == teamPreview {
		add("Nothing to open.", clistyle.RoleMuted)
	}
	return lines
}

func (a *boardApp) renderTeamRestore(b *tui.Buffer, body tui.Rect, c *recoveryController) {
	r := c.team
	title := "Restore team"
	if r.host != "" {
		title += " → " + teamHostName(r.host)
	}
	height := uint16(25)
	hints := "↑↓ scroll · ←→ choose · Enter select · Esc back"
	if r.stage == teamWhere {
		height = 17
		hints = "↑↓ choose · Enter next · Esc cancel"
	}
	if r.stage == teamResults {
		title = "Restore team · Results"
		hints = "↑↓ scroll · Enter snapshots · Esc close"
	}
	buttons := r.buttons()
	if r.plan == nil && r.readError == "" {
		hints = "↑↓ scroll · Enter back"
	}
	if c.task != nil {
		buttons = nil
		hints = "Esc close"
	}
	d := tui.Dialog{Title: title, Kind: tui.DialogList, Placement: tui.PlacementCenter, Buttons: buttons, Hints: hints}
	areas := d.Areas(body, [2]uint16{90, height}, true)
	r.hits = d.Paint(areas, &r.dialog, b, tui.DialogLook{Theme: a.look.Theme, Depth: a.look.Depth, Active: true})
	a.frameDialogCard(b, areas, false)
	box := areas.Content
	paint := func(rect tui.Rect, text string, role clistyle.Role) {
		tui.PaintLeft(b, rect, tui.StyledLine(text, a.role(role)))
	}
	c.readable = false
	if box.Height < 4 || box.Width < 34 {
		paint(box, "Enlarge to review restore", clistyle.RoleMuted)
		return
	}
	if c.task != nil {
		text := "Reading the restore plan…"
		if c.writing() {
			text = "Restoring… started " + r.started + ". You can close this; the result will be here."
		}
		for i, line := range tui.TextLines(text, box.Width, tui.WrapFlow()) {
			if i >= int(box.Height) {
				break
			}
			paint(tui.NewRect(box.X, box.Y+uint16(i), box.Width, 1), line, clistyle.RoleAccent)
		}
		paint(areas.Status, r.notice, clistyle.RoleWaiting)
		return
	}
	c.readable = len(r.hits.Buttons) == len(buttons)
	for _, hit := range r.hits.Buttons {
		if hit == nil {
			c.readable = false
		}
	}
	if r.plan != nil && r.stage == teamWhere {
		a.paintTeamHosts(b, r, box)
		paint(areas.Status, "Nothing starts yet. The next page shows who opens where.", clistyle.RoleMuted)
		return
	}
	lines := r.report(box.Width)
	r.scroll.Update(box, len(lines), nil)
	for i, line := range lines[r.scroll.Offset():] {
		if i >= int(box.Height) {
			break
		}
		paint(tui.NewRect(box.X, box.Y+uint16(i), box.Width, 1), line.text, line.role)
	}
	if position, ok := r.scroll.OverflowPosition(); ok {
		paint(areas.Status, position, clistyle.RoleMuted)
	}
}

func (a *boardApp) paintTeamHosts(b *tui.Buffer, r *teamRestore, box tui.Rect) {
	row := func(y uint16) tui.Rect { return tui.NewRect(box.X, y, box.Width, 1) }
	tui.PaintLeft(b, row(box.Y), tui.StyledLine("Where should they open?", a.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold)))
	tui.PaintLeft(b, row(box.Y+1), tui.StyledLine(teamCount(len(r.plan.members)), a.role(clistyle.RoleMuted)))
	view := tui.NewRect(box.X, box.Y+2, box.Width, box.Height-3)
	hosts := append([]teamHost{{inPlace, "Where they were", "Everybody goes back in place.", true}}, r.plan.hosts...)
	var rows []tui.ListRow
	var lines []restoreLine
	var geometry []tui.RowGeometry
	for _, h := range hosts {
		rows = append(rows, tui.ListRow{ID: h.id, Disabled: !h.available})
		start := len(lines)
		detail := h.reason
		role := clistyle.RoleText
		if !h.available {
			role = clistyle.RoleMuted
		} else if h.id != inPlace {
			detail = "Start members in " + h.title + "."
			switch h.id {
			case "pty":
				detail = "Open a built-in terminal for each member."
			case "tmux":
				detail = "Open the team in tmux panes."
			case "rex":
				detail = "Open the team in Rex panes."
			}
		}
		for _, line := range tui.TextLines(fmt.Sprintf("%-20s %s", h.title, detail), view.Width-2, tui.WrapFlow()) {
			lines = append(lines, restoreLine{line, role})
		}
		geometry = append(geometry, tui.RowGeometry{ID: h.id, Lines: tui.LineRange{Start: start, End: len(lines)}})
	}
	if err := r.list.Reconcile(rows); err != nil {
		return
	}
	selected, _ := r.list.Selected()
	var focus *tui.LineRange
	for i, g := range geometry {
		if g.ID == selected && r.frame.Viewport != view {
			focus = &geometry[i].Lines
		}
	}
	r.list.Scroll.Update(view, len(lines), focus)
	offset := r.list.Scroll.Offset()
	r.frame = tui.ListFrame{Rows: rows, Viewport: view, Offset: offset}
	for _, g := range geometry {
		start, end := max(g.Lines.Start, offset), min(g.Lines.End, offset+int(view.Height))
		if start >= end {
			continue
		}
		g.Visible = tui.NewRect(view.X, view.Y+uint16(start-offset), view.Width, uint16(end-start))
		r.frame.Geometry = append(r.frame.Geometry, g)
		for i := start; i < end; i++ {
			prefix := "  "
			if selected == g.ID && i == start {
				prefix = "› "
			}
			rect := row(view.Y + uint16(i-offset))
			tui.PaintLeft(b, rect, tui.StyledLine(prefix+lines[i].text, a.role(lines[i].role)))
			if selected == g.ID {
				b.SetStyle(rect, a.look.selection())
			}
		}
	}
	note := "Herdr members go back to Herdr. Opening others there is not tested yet."
	if position, ok := r.list.Scroll.OverflowPosition(); ok {
		note = strings.Join([]string{position, note}, " · ")
	}
	tui.PaintLeft(b, row(view.Bottom()), tui.StyledLine(note, a.role(clistyle.RoleMuted)))
}
