package ops

import (
	"fmt"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The picker owns selection. Never translate a painted index back through a
// newer snapshot: job numbers are unique only inside their original room.
type cronList struct {
	room, owner string
	ui          *pickerState
	expanded    map[string]bool
	markup      string
	template    *tui.SurfaceTemplate[struct{}]
}

func cronRowID(v *JobView) string { return v.Job.RoomID + "/" + v.Job.ID() }

func (s *cronState) visibleJobs() []*JobView {
	var jobs []*JobView
	if s.cron == nil || s.list == nil {
		return nil
	}
	for i := range s.cron.jobs {
		v := &s.cron.jobs[i]
		if s.list.room != "" && v.Job.RoomID != s.list.room {
			continue
		}
		if s.list.owner != "" && (v.Job.OwnerID == nil || *v.Job.OwnerID != s.list.owner) {
			continue
		}
		jobs = append(jobs, v)
	}
	return jobs
}

func (s *cronState) reconcileList() {
	if s.list == nil {
		return
	}
	var rows []tui.ListRow
	for _, v := range s.visibleJobs() {
		rows = append(rows, tui.ListRow{ID: cronRowID(v)})
	}
	s.list.ui.reconcile(rows)
	s.list.ui.frame = nil
}

func (a *boardApp) openCronList(all bool) {
	l := &cronList{ui: newPickerState(nil), expanded: map[string]bool{}}
	if target := a.workspace.Selected; !all && target != nil {
		if target.Kind == TargetSquad || target.HasRoom {
			l.room = target.Room
		}
		if target.Kind == TargetMember {
			l.owner = target.Identity
		}
	}
	a.cron.list = l
	a.cron.reconcileList()
	a.modal = true
}

func (a *boardApp) closeCronList() { a.cron.list = nil; a.modal = false }

func (a *boardApp) cronListEvent(ev tui.Event) {
	l := a.cron.list
	if ev.Kind == tui.EventMouse && left(ev.Mouse, tui.MouseDown) {
		if outer := l.ui.outer(); outer != nil && !outer.Contains(tui.Position{X: ev.Mouse.Column, Y: ev.Mouse.Row}) {
			a.closeCronList()
			return
		}
	}
	id, _ := l.ui.list.Selected()
	var selected *JobView
	for _, v := range a.cron.visibleJobs() {
		if cronRowID(v) == id {
			selected = v
			break
		}
	}
	if ev.Kind == tui.EventKey && ev.Key.Modifiers&(tui.KeyModAlt|tui.KeyModControl) == 0 {
		key := ev.Key.Code
		if key.Kind == tui.KeyEsc || key == tui.CharKey('q') {
			a.closeCronList()
			return
		}
		if key.Kind == tui.KeyChar {
			switch key.Char {
			case 'c':
				a.openClock()
				return
			case 'e', 'v':
				if selected != nil {
					l.expanded[id] = !l.expanded[id]
					l.ui.frame = nil
				}
				return
			case 'n', 'E', 'o', 'd', 'p', 'x':
				if selected != nil || key.Char == 'n' {
					a.cronScopedAction(key.Char, selected, l.room, l.owner)
				}
				return
			case 'j', 'k':
				if key.Char == 'j' {
					ev.Key = plainKey(tui.KeyCode{Kind: tui.KeyDown})
				} else {
					ev.Key = plainKey(tui.KeyCode{Kind: tui.KeyUp})
				}
			}
		}
	}
	in := l.ui.input(ev)
	if in == nil || in.Kind != tui.PickerInputEvent {
		return
	}
	switch in.Event.Kind {
	case tui.PickerCancel:
		a.closeCronList()
	case tui.PickerConfirm:
		for _, v := range a.cron.visibleJobs() {
			if cronRowID(v) != in.Event.Value {
				continue
			}
			for _, row := range a.rows() {
				if row.Target == squadTarget(v.Job.RoomID) {
					a.closeCronList()
					a.tab, a.focus = TabAgents, 0
					a.workspace.Selected = &row.Target
					return
				}
			}
			a.say("This squad is hidden or no longer available.")
		}
	}
}

func (a *boardApp) cronScopeName(room string) string {
	if room == "" {
		return "all squads"
	}
	if snapshot := a.snapshot(); snapshot != nil {
		for _, s := range snapshot.Roster.Squads {
			if s.RoomID == room {
				return s.Name
			}
		}
	}
	return room
}

func (s *cronState) clockText(now uint64, clock *frameClock) string {
	c := s.cron
	if s.idle() {
		return s.idleText(now, clock)
	}
	if s.service != nil && !s.stale && (c.clock.kind != clockRunning || s.service.stopping(now)) {
		if c.clock.kind == clockRunning {
			return "clock: stopping"
		}
		return "clock: " + s.service.text()
	}
	switch c.clock.kind {
	case clockRunning:
		h := c.clock.holder
		place := fmt.Sprintf("pid %d", h.pid)
		if h.pane != nil {
			place = *h.pane
		}
		if c.place != nil {
			place = *c.place
		}
		return "clock: " + firstLine(place) + " · " + clistyle.RelativeTime(time.Duration(max(0, int64(now)-h.sinceMS))*time.Millisecond)
	case clockNone:
		if s.reads < 2 {
			return "clock: checking…"
		}
		return "no clock · tmt ops sq cron run"
	}
	return "clock: unknown"
}

// openClock shows the clock's details with the one change it takes now. The
// confirmation holds the state that was read, so its action is the one shown.
func (a *boardApp) openClock() {
	service := a.cron.service
	if service == nil || a.cron.stale {
		if a.cron.noService {
			a.say("This tmt has no background clock · an open board runs it")
		} else {
			a.say("The clock's state is not known yet")
		}
		return
	}
	// The list steps aside while the details show and comes back after them.
	list := a.cron.list
	if list != nil {
		a.closeCronList()
	}
	back := func(a *boardApp) {
		if list != nil {
			a.cron.list, a.modal = list, true
			a.cron.reconcileList()
		}
	}
	details, start := service.details(a.nowMS)
	var lines []string
	for _, line := range details {
		lines = append(lines, noteWrap(line, 72)...)
	}
	if command := service.coreCommand(); service.refused() {
		if command == "" {
			a.confirmWith("Background clock", lines, "Close", false, back)
		} else {
			a.confirmWith("Background clock", lines, "Copy command", false, func(a *boardApp) { back(a); a.copyJob(command, copyDestination) })
		}
	} else if start {
		a.confirmReviewed("Background clock", lines, "Start clock", func(a *boardApp) { back(a); a.changeClock("service.start") })
	} else {
		a.confirmWith("Background clock", lines, "Stop clock", false, func(a *boardApp) { back(a); a.changeClock("service.stop") })
	}
	a.confirm.cancel = back
}

func (a *boardApp) changeClock(operation string) {
	a.cron.serviceChange++
	change := a.cron.serviceChange
	progress := "⠋ Stopping the clock…"
	if operation == "service.start" {
		progress = "⠋ Starting the clock…"
	}
	a.submit(progress, func(core *Core) func(*boardApp) {
		service, err := callClockService(core, operation, Obj())
		return func(a *boardApp) {
			if a.cron.serviceChange != change {
				return
			}
			// A read that began before this answer must not undo it.
			a.cron.serviceChange++
			if err != nil {
				a.cron.due = true
				a.say(err.Message)
				a.notice.failed = true
				return
			}
			a.cron.serviceRead(service, nil, nowMS())
			text := service.text()
			switch {
			case service.stopped && service.holder == "foreground":
				text = "stopping · close pid " + formatUint(uint64(service.pid)) + " if it goes on"
			case service.stopped && service.holder != "":
				text = "stops after its current call"
			}
			a.say("Clock: " + text)
			a.notice.failed = service.state == "failed"
		}
	})
}

func cronHints(width int, selected, clock bool) []keyHint {
	hints := []keyHint{{"↑↓", "choose"}, {"⏎", "open squad"}, {"n", "new"}, {"e", "expand"}}
	if selected {
		hints = append(hints, keyHint{"E", "edit"})
	}
	hints = append(hints, keyHint{"p", "pause"}, keyHint{"x", "send"}, keyHint{"o", "reassign"}, keyHint{"d", "delete"})
	tail := []keyHint{{"Esc", "close"}}
	if clock {
		tail = append([]keyHint{{"c", "clock"}}, tail...)
	}
	return fitHints(hints, tail, width)
}

func (l *cronList) layout(title string, width, height uint16, preview int) {
	const file = "squad.cron.xml"
	title = strings.NewReplacer("&", "&amp;", "<", "&lt;", "\"", "&quot;").Replace(safe(title))
	what := ""
	if preview >= 12 {
		what = fmt.Sprintf(`<tmt-text id="what" bind="row.what" token="text" class="w-%d shrink-0 truncate"/>`, preview)
	}
	markup := fmt.Sprintf(`<tmt-view version="1"><tmt-modal id="cron-list" title="%s" placement="docked" class="w-%d h-%d"><tmt-scroll id="body"><tmt-list id="choices" bind="$.rows" empty="(no jobs · n new)">
<tmt-row class="flex-col"><tmt-row class="flex-row gap-1 shrink-0"><tmt-row class="flex-row w-6 shrink-0 gap-0"><tmt-text id="mark" bind="row.mark" token-bind="row.mark_role" class="w-1 shrink-0"/><tmt-text id="cursor" bind="row.cursor" token="text" class="w-1 shrink-0"/><tmt-text id="id" bind="row.cid" token="link" class="w-4 shrink-0"/></tmt-row><tmt-text id="squad" bind="row.squad" token="muted" class="w-12 shrink-0 truncate"/><tmt-text id="owner" bind="row.owner" token-bind="row.owner_role" class="w-16 shrink-0 truncate"/>%s<tmt-text id="schedule" bind="row.schedule" token="dim" class="w-22 shrink-0 truncate"/><tmt-text id="next" bind="row.next" token-bind="row.next_role" class="w-15 shrink-0 truncate"/></tmt-row>
<tmt-repeat each="row.detail" as="line"><tmt-row id-bind="line.id" class="h-1 shrink-0"><tmt-text bind="line.label" token="dim"/><tmt-text bind="line.text" token="text" wrap="true"/></tmt-row></tmt-repeat></tmt-row></tmt-list></tmt-scroll><tmt-text slot="status" bind="$.status" token="muted" class="truncate"/><tmt-text slot="footer" bind="$.footer" token="muted"/></tmt-modal></tmt-view>`, title, width, height, what)
	if l.markup == markup {
		return
	}
	schema := pickerSchema([]string{"mark", "cursor", "mark_role", "cid", "squad", "owner", "owner_role", "what", "schedule", "next", "next_role"}, nil)
	schema.Fields["rows"].Item.Fields["detail"] = tui.CollectionSchema(tui.ObjectSchema(map[string]tui.Schema{"id": tui.StableIDSchema(), "label": tui.ScalarSchema(), "text": tui.ScalarSchema()}))
	l.template = compilePicker(file, markup, schema)
	l.ui.scene = nil
	l.markup = markup
}

func (a *boardApp) paintCronList(buffer *tui.Buffer, body tui.Rect) {
	s := &a.cron
	l := s.list
	width := (tui.Modal{Placement: tui.PlacementDocked}).Areas(body, [2]uint16{body.Width, body.Height}, true, true).Outer.Width
	if width < 5 || body.Height < 6 {
		return
	}
	inside := int(width) - 4
	title := "cron · " + a.cronScopeName(l.room)
	jobs := s.visibleJobs()
	if l.owner != "" {
		name := l.owner
		if len(jobs) > 0 && jobs[0].OwnerName != nil {
			name = *jobs[0].OwnerName
		}
		title += " · owner " + firstLine(name)
	}
	selected, ok := l.ui.list.Selected()
	rows := []any{}
	height := 5 + max(1, len(jobs))
	for _, v := range jobs {
		id := cronRowID(v)
		mark, role, owner, ownerRole, next, nextRole, cursor := "✓", "working", "–", "text", "–", "text", ""
		if selected == id {
			cursor = "›"
		}
		if v.OwnerName != nil {
			owner = firstLine(*v.OwnerName)
		}
		switch v.Job.State() {
		case "paused":
			mark, role, next, nextRole = "○", "dim", "paused", "dim"
		case "no owner":
			mark, role, ownerRole, next, nextRole = "✕", "blocked", "blocked", "no owner", "blocked"
		case "on":
			if s.idle() {
				mark, role, next, nextRole = "○", "waiting", "waits", "waiting"
			} else if len(v.NextMS) > 0 {
				if zone := a.cron.cron.zones[v.Job.Schedule.s.Zone()]; zone != nil {
					next = a.clock.timeIn(uint64(v.NextMS[0]), a.nowMS, zone)
				}
			}
		}
		if v.OwnerMissing {
			next, nextRole = v.StateLabel(), "blocked"
		}
		detail := []any{}
		if l.expanded[id] {
			for _, field := range [][2]string{{"when", ScheduleText(v.Job.Schedule) + " · tz " + v.Job.Schedule.s.Zone()}, {"next", next}, {"target", owner}, {"prompt", v.Job.Message}} {
				for _, line := range strings.Split(sanitize(field[1]), "\n") {
					detail = append(detail, map[string]any{"id": fmt.Sprintf("%s#detail-%d", id, len(detail)), "label": "  " + field[0] + "  ", "text": line})
					if len(detail) == 7 {
						break
					}
				}
				if len(detail) == 7 {
					break
				}
			}
			height += len(detail)
		}
		rows = append(rows, map[string]any{"id": id, "disabled": false, "cursor": cursor, "mark": mark, "mark_role": role, "cid": v.Job.ID(), "squad": firstLine(v.Squad), "owner": owner, "owner_role": ownerRole, "schedule": ScheduleText(v.Job.Schedule), "what": firstLine(v.Job.Message), "next": next, "next_role": nextRole, "detail": detail})
	}
	l.layout(title, width, uint16(min(int(body.Height), height)), inside-76)
	status := "no jobs read"
	if s.cron != nil {
		status = fmt.Sprintf("%d jobs · %s", len(jobs), s.clockText(a.nowMS, &a.clock))
		if s.idle() {
			if n := s.service.waiting; n != nil && *n > 0 {
				status += " · " + waitingJobs(*n)
			}
			if s.service.startable() {
				status += " · c starts the clock"
			}
		}
	}
	if s.failure != nil {
		status += " · ! " + firstLine(*s.failure)
	}
	l.ui.render("squad.cron.xml", l.template, map[string]any{"rows": rows, "query": "", "status": status, "footer": hintText(cronHints(inside, ok, s.service != nil)), "notes": []any{}}, buffer, a.look, body)
	if frame := l.ui.frame; frame != nil {
		tui.PaintLeft(buffer, frame.Areas.Footer, paintHints(cronHints(int(frame.Areas.Footer.Width), ok, s.service != nil), a.look, clistyle.RoleMuted))
	}
}
