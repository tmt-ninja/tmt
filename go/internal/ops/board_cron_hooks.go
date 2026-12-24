package ops

import (
	"cmp"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The board's cron feature joins the shared frame through these hooks; the
// shared wiring files call each one at its place and own nothing else of cron.

// clockLookMS is how often an open board looks after Core's clock: a clock that
// crashed changes nothing that the board would read by itself.
const clockLookMS = 60_000

// cronReadJobs are the read-lane jobs cron asks for after a frame.
func (a *boardApp) cronReadJobs() []LaneJob {
	s := &a.cron
	change := s.serviceChange
	if !s.reading && !s.due && s.service.settling(a.nowMS) && a.nowMS >= s.serviceReadMS+1000 {
		s.reading = true
		return []LaneJob{{work: func(core *Core) func(*boardApp) {
			service, err := callClockService(core, "board.service", Obj())
			return func(a *boardApp) { a.cron.reading = false; a.clockRead(change, service, err) }
		}}}
	}
	if !s.reading && !s.due && s.service != nil && !s.noService && a.nowMS >= s.serviceReadMS+clockLookMS {
		s.reading = true
		return []LaneJob{{work: func(core *Core) func(*boardApp) {
			service, err := callClockService(core, "service.ensure", Obj())
			return func(a *boardApp) { a.cron.reading = false; a.clockRead(change, service, err) }
		}}}
	}
	if s.reading || s.writing || a.snapshot() == nil || (!s.due && (s.cron != nil || s.failure != nil)) {
		return nil
	}
	s.reading, s.due = true, false
	first, none := s.service == nil, s.noService
	return []LaneJob{{work: func(core *Core) func(*boardApp) {
		var service *clockService
		var clockErr *SquadError
		switch {
		case none:
		case first:
			service, clockErr = openClockService(core)
		default:
			service, clockErr = callClockService(core, "board.service", Obj())
		}
		old := none || clockUnsupported(clockErr)
		read, failure := readBoardCron(core, int64(nowMS()), old)
		return func(a *boardApp) {
			a.cron.reading = false
			if !none {
				a.clockRead(change, service, clockErr)
			}
			// A write or newer view invalidated the in-flight read.
			if a.cron.writing || a.cron.due {
				return
			}
			a.cron.replace(read, failure)
			a.cron.syncClock()
			a.cron.reconcileList()
		}
	}}}
}

// clockRead drops a read that a Start or Stop overtook.
func (a *boardApp) clockRead(change uint64, service *clockService, err *SquadError) {
	if a.cron.serviceChange == change {
		a.cron.serviceRead(service, err, nowMS())
	}
}

// readBoardCron reads the clock by tick.status only for a Core without a
// background clock; otherwise board.service has it.
func readBoardCron(core *Core, now int64, tickClock bool) (*boardCron, string) {
	jobs, _, err := ListCronJobs(core, nil, now)
	if err != nil {
		return nil, err.Message
	}
	slices.SortStableFunc(jobs, func(a, b JobView) int {
		if c := cmp.Compare(a.Squad, b.Squad); c != 0 {
			return c
		}
		return cmp.Compare(a.Job.number, b.Job.number)
	})
	read := &boardCron{jobs: jobs, readMS: now, zones: make(map[string]*time.Location)}
	for _, job := range jobs {
		name := job.Job.Schedule.s.Zone()
		if _, loaded := read.zones[name]; !loaded {
			read.zones[name], _ = time.LoadLocation(name)
		}
	}
	status := Obj()
	if tickClock {
		status = clockStatus(core)
	}
	switch status.Get("state") {
	case "no clock":
		read.clock.kind = clockNone
	case "running":
		read.clock.kind = clockRunning
		h := &read.clock.holder
		pid, _ := U64(status.Get("pid"))
		h.pid = uint32(pid)
		h.sinceMS, _ = i64Of(status.Get("sinceMs"))
		h.expires, _ = i64Of(status.Get("expiresMs"))
		if pane, ok := Str(status.Get("pane")); ok {
			h.pane = &pane
		}
		if build, ok := Str(status.Get("build")); ok {
			h.build = &build
		}
	}
	read.actor, err = CronActor(core, nil)
	if err != nil {
		read.refusal = err.Message
	}
	return read, ""
}

// cronViewed takes each board view the read lane loads.
func (a *boardApp) cronViewed(view *boardView) { a.cron.due = true }

// cronKey handles a key before the workspace keys; true when it took it.
func (a *boardApp) cronKey(key tui.KeyEvent) bool {
	if d := a.cron.draft; d != nil && d.shown {
		a.cronFormEvent(tui.Event{Kind: tui.EventKey, Key: key})
		return true
	}
	if a.cron.list != nil {
		a.cronListEvent(tui.Event{Kind: tui.EventKey, Key: key})
		return true
	}
	if a.modalOpen() || a.input != nil || a.searching {
		return false
	}
	name, ok := eventName(key)
	if !ok {
		return false
	}
	action := a.bindings()[name]
	if action == nil || !uiIs(action, "Timers", "AllTimers") {
		return false
	}
	a.openCronList(uiIs(action, "AllTimers"))
	return true
}

// cronMouse handles a pointer event before the panels; true when it took it.
func (a *boardApp) cronMouse(event tui.MouseEvent) bool {
	ev := tui.Event{Kind: tui.EventMouse, Mouse: event}
	if d := a.cron.draft; d != nil && d.shown {
		a.cronFormEvent(ev)
		return true
	}
	if a.cron.list != nil {
		a.cronListEvent(ev)
		return true
	}
	if !a.modalOpen() && left(event, tui.MouseDown) {
		for _, hit := range a.hits {
			if hit.kind == hitAllRoomTimers && hit.area.Contains(tui.Position{X: event.Column, Y: event.Row}) {
				a.openCronList(true)
				return true
			}
		}
	}
	return false
}

// cronPaste takes a paste when cron owns the input; true when it took it.
func (a *boardApp) cronPaste(text string) bool {
	if d := a.cron.draft; d != nil && d.shown {
		a.cronFormEvent(tui.Event{Kind: tui.EventPaste, Paste: text})
		return true
	}
	return a.cron.list != nil
}

// paintCronOver paints over the finished frame, before the selection.
func (a *boardApp) paintCronOver(buffer *tui.Buffer) {
	body := a.workspaceBody(buffer.Area)
	if a.cron.list != nil {
		a.paintCronList(buffer, body)
	}
	if d := a.cron.draft; d != nil && d.shown {
		d.paint(buffer, body, a.look)
	}
}
