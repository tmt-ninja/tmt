package ops

import (
	"fmt"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The board's held cron observation (board/cronboard.rs State, Cron),
// its counts (overview/cron_counts.rs), the bounded Timers preview
// (overview/timers.rs) and timer rows (timer_rows.rs). Paint only reads
// it. The read lane publishes one snapshot at a time.

type clockKind int

const (
	clockUnknown clockKind = iota
	clockRunning
	clockNone
)

type clockHolder struct {
	pane             *string
	pid              uint32
	sinceMS, expires int64
	build            *string
}

type cronClock struct {
	kind   clockKind
	holder clockHolder
}

// boardCron is one successful read; every field is from the same instant.
type boardCron struct {
	zones   map[string]*time.Location
	actor   ManagementActor
	refusal string
	jobs    []JobView
	clock   cronClock
	place   *string
	readMS  int64
}

type cronCount struct{ active, total uint32 }

type cronOwnerKey struct {
	owner string
	room  string // empty for every room
	any   bool
}

// cronSummary counts one acquired snapshot; missing is not zero.
type cronSummary struct {
	known  bool
	all    cronCount
	rooms  map[string]cronCount
	owners map[cronOwnerKey]cronCount
}

type cronCountScope struct {
	owner, room string
	byOwner     bool
	byRoom      bool
}

func (s cronSummary) count(scope cronCountScope) (cronCount, bool) {
	if !s.known {
		return cronCount{}, false
	}
	switch {
	case scope.byOwner:
		return s.owners[cronOwnerKey{scope.owner, scope.room, scope.room == ""}], true
	case scope.byRoom:
		return s.rooms[scope.room], true
	}
	return s.all, true
}

type cronState struct {
	due, reading, writing bool
	// service is the last clock state Core answered with; stale marks a
	// failed read after it and noService a Core without a background clock.
	service          *clockService
	stale, noService bool
	serviceReadMS    uint64
	serviceChange    uint64
	list             *cronList
	draft            *cronDraft
	cron             *boardCron
	failure          *string
	reads            uint32
	counts           cronSummary
}

// replace admits a read; a failed one keeps the previous jobs beside its reason.
func (s *cronState) replace(cron *boardCron, failure string) {
	if cron == nil {
		s.counts, s.failure = cronSummary{}, &failure
		return
	}
	summary := cronSummary{known: true, rooms: map[string]cronCount{}, owners: map[cronOwnerKey]cronCount{}}
	seen := map[JobKey]bool{}
	for i := range cron.jobs {
		view := &cron.jobs[i]
		key := jobKeyOf(&view.Job)
		if seen[key] {
			continue
		}
		seen[key] = true
		active := uint32(0)
		if view.Job.State() == "on" && !view.OwnerMissing && view.Job.OwnerID != nil {
			active = 1
		}
		add := func(count cronCount) cronCount { return cronCount{count.active + active, count.total + 1} }
		summary.all = add(summary.all)
		summary.rooms[view.Job.RoomID] = add(summary.rooms[view.Job.RoomID])
		if owner := view.Job.OwnerID; owner != nil {
			for _, key := range []cronOwnerKey{{*owner, "", true}, {*owner, view.Job.RoomID, false}} {
				summary.owners[key] = add(summary.owners[key])
			}
		}
	}
	s.counts, s.cron, s.failure, s.reads = summary, cron, nil, s.reads+1
}

// serviceRead admits one read or change of Core's background clock.
func (s *cronState) serviceRead(service *clockService, err *SquadError, now uint64) {
	s.serviceReadMS = now
	s.noService = clockUnsupported(err)
	s.stale = err != nil
	if err == nil {
		s.service = service
	}
	s.syncClock()
}

// syncClock is the jobs' view of the same clock.
func (s *cronState) syncClock() {
	if s.cron == nil || s.noService {
		return
	}
	s.cron.clock = cronClock{}
	if s.stale || s.service == nil {
		return
	}
	switch s.service.state {
	case "running":
		s.cron.clock = cronClock{kind: clockRunning, holder: clockHolder{pid: s.service.pid, sinceMS: s.service.sinceMS}}
	case "unconfirmed":
	default:
		s.cron.clock.kind = clockNone
	}
}

// idle: jobs are on, but no clock runs them, so no page calls them ready.
func (s *cronState) idle() bool {
	return s.service != nil && !s.stale && (s.service.gone() || s.service.state == "unconfirmed" || s.service.state == "starting" || s.service.state == "stopped_by_user")
}

// idleText says why, for a page that lists jobs.
func (s *cronState) idleText(now uint64, clock *frameClock) string {
	switch s.service.state {
	case "stopped_by_user":
		return "clock stopped"
	case "starting":
		return "clock starting"
	}
	return s.service.goneText(now, clock)
}

// runsClock: an older Core leaves the clock to open boards. Until the first
// read nothing is known, so nothing starts.
func (s *cronState) runsClock() bool {
	return s.noService || s.service != nil && s.service.allowsBoardClock()
}

func (c *boardCron) jobsIn(room *string) []*JobView {
	var jobs []*JobView
	for i := range c.jobs {
		if room == nil || c.jobs[i].Job.RoomID == *room {
			jobs = append(jobs, &c.jobs[i])
		}
	}
	return jobs
}

// countdown is the time until a job's next slot, relative to the read.
func countdown(nextMS, readMS int64) string {
	remaining := nextMS - readMS
	if remaining <= 0 {
		return "due"
	}
	minutes := remaining / 60_000
	hours, days := minutes/60, minutes/60/24
	switch {
	case minutes == 0:
		return "in <1m"
	case hours == 0:
		return fmt.Sprintf("in %dm", minutes)
	case days == 0:
		return fmt.Sprintf("in %dh", hours)
	case days < 10 && hours%24 != 0:
		return fmt.Sprintf("in %dd%dh", days, hours%24)
	}
	return fmt.Sprintf("in %dd", days)
}

const timerMaxRows = 3

type timerRow struct {
	id, squad, schedule string
	next                *string
	purpose             string
	dim                 bool
}

type timersModel struct {
	rows        []timerRow
	total       int
	title, note string
	empty       string
}

func (m timersModel) height() int { return 1 + max(len(m.rows), 1) + 1 }

func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return strings.TrimSuffix(line, "\r")
}

// projectTimers is the Timers preview of one room, or of every room.
func (a *boardApp) projectTimers(room *string, title, query string) timersModel {
	cron := a.cron.cron
	if cron == nil {
		return timersModel{title: title, note: "unavailable", empty: "Timers unavailable."}
	}
	stale := a.cron.failure != nil
	seen := map[JobKey]bool{}
	var jobs []*JobView
	for _, view := range cron.jobsIn(room) {
		if key := jobKeyOf(&view.Job); !seen[key] {
			seen[key] = true
			jobs = append(jobs, view)
		}
	}
	paused := 0
	for _, view := range jobs {
		if view.OwnerMissing || view.Job.State() == "paused" {
			paused++
		}
	}
	next := func(view *JobView) (int64, bool) {
		if view.OwnerMissing || view.Job.State() != "on" || len(view.NextMS) == 0 {
			return 0, false
		}
		return view.NextMS[0], true
	}
	sortStable(jobs, func(a, b *JobView) bool {
		x, okX := next(a)
		y, okY := next(b)
		return okX && (!okY || x < y)
	})
	total := len(jobs)
	note := "unavailable"
	scope := cronCountScope{}
	if room != nil {
		scope = cronCountScope{room: *room, byRoom: true}
	}
	if stale {
		note = "stale"
	} else if count, ok := a.cron.counts.count(scope); ok {
		on := "on"
		if a.cron.idle() {
			on = "waiting"
		}
		note = fmt.Sprintf("%d %s · %d paused", count.active, on, paused)
		if unassigned := int(count.total) - int(count.active) - paused; unassigned > 0 {
			note += fmt.Sprintf(" · %d no owner", unassigned)
		}
	}
	switch {
	case stale:
	case a.cron.idle():
		note += " · " + a.cron.idleText(a.nowMS, &a.clock)
	default:
		switch cron.clock.kind {
		case clockNone:
			if a.cron.service.settling(a.nowMS) {
				note += " · clock starting"
			} else if a.cron.service == nil && a.cron.reads <= 1 {
				note += " · checking"
			} else {
				note += " · no clock"
			}
		case clockUnknown:
			note += " · clock unknown"
		}
	}
	query = strings.ToLower(query)
	var matching []*JobView
	for _, view := range jobs {
		for _, text := range []string{view.Job.ID(), view.Squad, ScheduleText(view.Job.Schedule), firstLine(view.Job.Message)} {
			if strings.Contains(strings.ToLower(sanitize(text)), query) {
				matching = append(matching, view)
				break
			}
		}
	}
	if query != "" {
		note = fmt.Sprintf("%d of %d timers · %s", len(matching), total, note)
	}
	model := timersModel{total: len(matching), title: title, note: note, empty: "No timers."}
	switch {
	case stale:
		model.empty = "Timers unavailable."
	case query != "":
		model.empty = "No matching timers."
	}
	for _, view := range matching[:min(len(matching), timerMaxRows)] {
		row := timerRow{id: view.Job.ID(), squad: view.Squad, schedule: ScheduleText(view.Job.Schedule),
			purpose: firstLine(view.Job.Message), dim: stale || view.OwnerMissing || view.Job.State() != "on"}
		switch {
		case stale:
		case view.OwnerMissing:
			row.next = ptr("no owner")
		case view.Job.State() != "on":
			row.next = ptr(view.StateLabel())
		case cron.clock.kind != clockRunning:
		default:
			if at, ok := next(view); ok {
				row.next = ptr(countdown(at, cron.readMS))
			}
		}
		model.rows = append(model.rows, row)
	}
	return model
}

// timerRowLine fits a timer row to the approved tracks.
func timerRowLine(row timerRow, width int, look Look) tui.Line {
	if width == 0 {
		return tui.Line{}
	}
	role := clistyle.RoleMuted
	if row.dim {
		role = clistyle.RoleDim
	}
	fitText := func(text string, cells int, align clistyle.Align) string {
		return tui.FitLine(sanitize(text), uint16(cells), tui.TruncateFlow(), align)
	}
	spans := []tui.Span{tui.RawSpan(" ")}
	used := 1
	for _, field := range []struct {
		text  string
		cells int
	}{{row.id, 2}, {row.squad, 10}, {row.schedule, 10}} {
		available := min(max(width-used, 0), field.cells)
		spans = append(spans, tui.StyledSpan(fitText(field.text, available, clistyle.AlignLeft), look.role(role)))
		used += available
		gap := min(max(width-used, 0), 1)
		spans = append(spans, tui.RawSpan(strings.Repeat(" ", gap)))
		used += gap
	}
	nextWidth := min(max(width-used, 0), 8)
	next, nextRole := "—", clistyle.RoleDim
	if row.next != nil {
		next = *row.next
		if !row.dim {
			nextRole = clistyle.RoleText
		}
	}
	spans = append(spans, tui.StyledSpan(fitText(next, nextWidth, clistyle.AlignRight), look.role(nextRole)))
	used += nextWidth
	gap := min(max(width-used, 0), 2)
	spans = append(spans, tui.RawSpan(strings.Repeat(" ", gap)))
	used += gap
	spans = append(spans, tui.StyledSpan(fitText(row.purpose, max(width-used, 0), clistyle.AlignLeft), look.role(role)))
	return tui.LineFromSpans(spans...)
}
