package ops

import (
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Status is a local observation. Only host templates supply launch commands.
type hostStatus struct {
	name, title, state, version          string
	known, installed, running, truncated bool
	sessions                             []string
}
type hostStatuses []hostStatus

func (rows hostStatuses) find(name string) *hostStatus {
	for i := range rows {
		if rows[i].name == name {
			return &rows[i]
		}
	}
	return nil
}

func readHostStatuses(core *Core) hostStatuses {
	doc, err := core.JSONWithin([]string{"host", "ls"}, 3*time.Second)
	if err != nil {
		return nil
	}
	return decodeHostStatuses(doc)
}

func decodeHostStatuses(doc any) hostStatuses {
	if Encode(Path(doc, "version")) != "1" {
		return nil
	}
	rows, _ := Arr(Path(doc, "hosts"))
	var out hostStatuses
	for _, row := range rows {
		name, _ := Str(Path(row, "host"))
		if !validHost(name) || out.find(name) != nil {
			return nil
		}
		title, _ := Str(Path(row, "title"))
		if title == "" || strings.IndexFunc(title, isControl) >= 0 {
			title = name
		}
		state, _ := Str(Path(row, "state"))
		h := hostStatus{name: name, title: title, state: state}
		status := Path(row, "status")
		installed, ok := Path(status, "installed").(bool)
		running, reported := Path(status, "running").(bool)
		if Path(row, "error") == nil && ok && reported && (!running || installed) {
			h.known, h.installed, h.running = true, installed, running
			h.version, _ = Str(Path(status, "version"))
			h.truncated, _ = Path(status, "truncated").(bool)
			sessions, _ := Arr(Path(status, "sessions"))
			for _, session := range sessions {
				label, _ := Str(Path(session, "name"))
				if running && label != "" && plainWord(label) && !contains(h.sessions, label) {
					h.sessions = append(h.sessions, label)
				}
			}
		}
		out = append(out, h)
	}
	return out
}

func (h hostStatus) approval() string {
	switch h.state {
	case "builtin":
		return "comes with TMT"
	case "ok":
		return "driver approved"
	case "changed", "unapproved", "missing":
		return "not approved"
	}
	return "approval not known"
}

func (h hostStatus) summary() (string, clistyle.Role) {
	switch {
	case h.state == "changed":
		return "◆ Driver changed", clistyle.RoleWaiting
	case !h.known:
		return "Not known", clistyle.RoleMuted
	case !h.installed:
		return "○ Not installed", clistyle.RoleMuted
	case !h.running:
		return "○ Not running", clistyle.RoleMuted
	case h.name == builtInHost:
		return "✓ Ready", clistyle.RoleWorking
	default:
		return "✓ Running", clistyle.RoleWorking
	}
}

func (h hostStatus) nextStep() string {
	switch {
	case h.state == "unapproved":
		return "Run tmt driver install " + h.name + " in your own terminal."
	case h.state == "changed":
		return "Review the " + h.title + " driver with tmt approve in your own terminal."
	case h.state == "missing":
		return "Check the missing driver with tmt driver ls."
	case !h.known:
		return "Status not known. Press r to check again or run tmt host ls."
	case !h.installed:
		return "Install " + h.title + " to use it, then press r."
	case !h.running:
		return "Open " + h.title + " to use it, then press r."
	default:
		return "Choose " + h.title + " in New member → More → Host."
	}
}

func requiresRunningHost(name string) bool {
	return name != tmuxHost && name != builtInHost
}

func (rows hostStatuses) refusal(name string) string {
	h := rows.find(name)
	if h == nil {
		return ""
	}
	// tmux can start its own server. External hosts must already be running.
	switch {
	case h.state == "changed" || h.state == "unapproved" || h.state == "missing":
		return h.nextStep()
	case h.known && !h.installed:
		return "Install " + h.title + " before creating a member."
	case h.known && requiresRunningHost(name) && !h.running:
		return "Open " + h.title + " before creating a member."
	}
	return ""
}

type hostsPanel struct {
	rows              hostStatuses
	pending, expanded bool
	list              tui.ListState
	frame             tui.ListFrame
	dialog            tui.DialogState
	hits              tui.DialogHits
}

const absentHosts = "fold:absent"

func (p *hostsPanel) reconcile() {
	var visible, absent []tui.ListRow
	for _, h := range p.rows {
		row := tui.ListRow{ID: h.name}
		if h.known && !h.installed {
			absent = append(absent, row)
		} else {
			visible = append(visible, row)
		}
	}
	if len(absent) > 0 {
		visible = append(visible, tui.ListRow{ID: absentHosts})
		if p.expanded {
			visible = append(visible, absent...)
		}
	}
	if err := p.list.Reconcile(visible); err != nil {
		panic(err)
	}
	p.frame = tui.ListFrame{}
}

func (a *boardApp) readHosts(p *hostsPanel) {
	if p.pending {
		return
	}
	p.pending = true
	a.submit("", func(core *Core) func(*boardApp) {
		rows := readHostStatuses(core)
		return func(a *boardApp) {
			if a.help == nil || a.help.hosts != p {
				return
			}
			first := p.rows == nil
			p.pending = false
			p.rows = rows
			p.reconcile()
			if first {
				p.list.Select(a.driver)
			}
		}
	})
}

func (a *boardApp) hostsEvent(p *hostsPanel, event tui.Event) {
	var input tui.DialogInput
	switch event.Kind {
	case tui.EventMouse:
		input = p.dialog.Mouse(event.Mouse, p.hits, nil)
	case tui.EventKey:
		input = p.dialog.Key(tui.DialogList, event.Key, nil, nil)
		if input.Kind == tui.DialogInputContent && input.Key.Code == tui.CharKey('r') {
			a.readHosts(p)
			return
		}
		if input.Kind != tui.DialogInputContent && input.Kind != tui.DialogInputCancel {
			return
		}
	default:
		return
	}
	if input.Kind == tui.DialogInputCancel {
		a.help.hosts = nil
		return
	}
	action := p.list.Input(event, p.frame)
	selected, _ := p.list.Selected()
	if selected != absentHosts {
		return
	}
	toggle := action != nil && action.Kind == tui.ListConfirm
	if event.Kind == tui.EventMouse && left(event.Mouse, tui.MouseDown) {
		for _, row := range p.frame.Geometry {
			if row.ID == absentHosts && row.Visible.Contains(tui.Position{X: event.Mouse.Column, Y: event.Mouse.Row}) {
				toggle = true
			}
		}
	}
	if toggle {
		p.expanded = !p.expanded
		p.reconcile()
	}
}

func (a *boardApp) renderHosts(b *tui.Buffer, body tui.Rect, p *hostsPanel) {
	d := tui.Dialog{Title: "Hosts", Kind: tui.DialogList, Placement: tui.PlacementCenter}
	areas := d.Areas(body, [2]uint16{84, 17}, true)
	p.hits = d.Paint(areas, &p.dialog, b, tui.DialogLook{Theme: a.look.Theme, Depth: a.look.Depth, Active: true})
	infoRow := areas.Position
	areas.Position = tui.Rect{}
	a.frameDialogCard(b, areas, false)
	box := areas.Content
	p.frame = tui.ListFrame{}
	if box.Height < 4 || box.Width < 30 {
		tui.PaintLeft(b, box, tui.StyledLine("Enlarge to see hosts", a.role(clistyle.RoleMuted)))
		return
	}
	line := func(y uint16) tui.Rect { return tui.NewRect(box.X, y, box.Width, 1) }
	selected, _ := p.list.Selected()
	hints := "↑↓ move · r check again · Esc back"
	if selected == absentHosts {
		hints = "↑↓ move · Enter toggle · r check again · Esc back"
	}
	tui.PaintLeft(b, areas.Status, tui.StyledLine(tui.FitFooter(hints, " · ", int(box.Width)), a.role(clistyle.RoleMuted)))
	heading := "On this computer"
	if p.pending {
		heading = "Checking hosts…"
	} else if len(p.rows) == 0 {
		heading = "Host status not known. Press r to check again."
	}
	tui.PaintLeft(b, line(box.Y), tui.StyledLine(heading, a.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold)))
	if len(p.rows) == 0 {
		return
	}
	rows := p.list.Rows()
	view := tui.NewRect(box.X, box.Y+1, box.Width, box.Height-3)
	var reveal tui.LineRange
	for i, r := range rows {
		if r.ID == selected {
			reveal = tui.LineRange{Start: i, End: i + 1}
		}
	}
	p.list.Scroll.Update(view, len(rows), &reveal)
	p.frame = tui.ListFrame{Rows: rows, Viewport: view, Offset: p.list.Scroll.Offset()}
	for i, r := range rows {
		y := i - p.frame.Offset
		if y < 0 || y >= int(view.Height) {
			continue
		}
		rect := line(view.Y + uint16(y))
		p.frame.Geometry = append(p.frame.Geometry, tui.RowGeometry{ID: r.ID, Lines: tui.LineRange{Start: i, End: i + 1}, Visible: rect})
		if r.ID == absentHosts {
			var names []string
			for _, h := range p.rows {
				if h.known && !h.installed {
					names = append(names, h.title)
				}
			}
			label := "▸ Not installed · " + strings.Join(names, ", ")
			if p.expanded {
				label = "▾ Not installed"
			}
			tui.PaintLeft(b, rect, tui.StyledLine(label, a.role(clistyle.RoleMuted)))
		} else {
			h := p.rows.find(r.ID)
			status, role := h.summary()
			version := h.version
			if version == "" {
				version = "—"
			}
			put := func(x, w uint16, text string, role clistyle.Role) {
				tui.PaintLeft(b, tui.NewRect(rect.X+x, rect.Y, w, 1), tui.StyledLine(tui.FitLine(singleLine(text), w, tui.TruncateFlow(), clistyle.AlignLeft), a.role(role)))
			}
			name := min(uint16(26), box.Width/3)
			if box.Width < 60 {
				// The compact row has only a name and a status.
				name = min(uint16(26), box.Width-17)
			}
			put(2, name-3, h.title, clistyle.RoleText)
			put(name, min(uint16(17), box.Width-name), status, role)
			if box.Width >= 60 {
				at := box.Width - 18
				put(name+18, at-name-19, version, clistyle.RoleMuted)
				put(at, 18, h.approval(), clistyle.RoleMuted)
			}
			if selected == r.ID {
				tui.PaintLeft(b, rect, tui.StyledLine("›", a.role(clistyle.RoleText)))
				b.SetStyle(tui.NewRect(rect.X+2, rect.Y, name-3, 1), tui.NewStyle().WithModifier(tui.ModifierBold))
			}
		}
		if r.ID == selected {
			b.SetStyle(rect, a.look.selection())
		}
	}
	detail := "Enter shows or hides the hosts that are not installed."
	info := ""
	if h := p.rows.find(selected); h != nil {
		detail = h.nextStep()
		if h.name == a.driver {
			info = "This board is in " + h.title + "."
		}
		if box.Width < 60 {
			info = h.approval()
			if h.version != "" {
				info = singleLine(h.version) + " · " + info
			}
		}
	}
	tui.PaintLeft(b, line(view.Bottom()), tui.StyledLine(strings.Repeat("─", int(box.Width)), a.role(clistyle.RoleDim)))
	tui.PaintLeft(b, line(view.Bottom()+1), tui.StyledLine(detail, a.role(clistyle.RoleText)))
	tui.PaintLeft(b, infoRow, tui.StyledLine(info, a.role(clistyle.RoleMuted)))
}
