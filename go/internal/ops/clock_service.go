package ops

import (
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// Core's clock runs in the background (contracts/orchestration-v1.md,
// Background clock). Ops shows its state, offers Start and Stop and tells
// Core whether an idle alert needs it.

// clockService is one `board.service` document.
type clockService struct {
	mode, state string
	scheduled   bool
	// holder is the kind of the clock that holds the lock, empty for none.
	holder             string
	pid                uint32
	build              string
	sinceMS, beatMS    int64
	stoppedMS, errorMS int64
	stopped            bool
	errorCode          string
	errorText          string
	// hangs: the holder's lease ran out, so a start replaces it.
	hangs bool
	// goneMS is since when no clock works, zero when Core has no time; waiting
	// counts the jobs that wait for one.
	goneMS  int64
	waiting *int
}

// gone: work needs a clock, none runs, and nobody asked for that.
func (s *clockService) gone() bool {
	return s.scheduled && !s.stopped && (s.state == "stopped" || s.state == "failed" || s.state == "unconfirmed")
}

// refused: Core tried to replace a clock that hangs and could not. Its answer
// has the next step.
func (s *clockService) refused() bool {
	return s.hangs && s.errorCode == "SERVICE_CLOCK_HUNG"
}

// coreCommand is the command that Core's answer names last.
func (s *clockService) coreCommand() string {
	parts := strings.Split(s.errorText, "`")
	if len(parts) < 3 || len(parts)%2 == 0 {
		return ""
	}
	return oneLine(parts[len(parts)-2], 200)
}

// startable: a start can work. It replaces a clock that hangs.
func (s *clockService) startable() bool {
	if s.state == "unconfirmed" {
		return s.hangs && !s.refused()
	}
	return s.stopped || s.holder == "" && s.state != "starting"
}

// readWaiting counts the jobs that wait for a clock.
func (s *clockService) readWaiting(core *Core) {
	rows, failure := readCronJobRows(core.API)
	if rows != nil && failure == "" && !rows.more {
		s.waiting = ptr(rows.count(cronJobReady))
	}
}

func readClockDocument(value any) (*clockService, *SquadError) {
	s := &clockService{}
	var ok [4]bool
	s.mode, ok[0] = Str(Path(value, "mode"))
	s.state, ok[1] = Str(Path(value, "state"))
	s.scheduled, ok[2] = Path(value, "scheduled").(bool)
	switch s.state {
	case "running", "unconfirmed", "stopped_by_user", "starting", "failed", "stopped":
		ok[3] = Encode(Path(value, "schemaVersion")) == "1"
	}
	if ok != [4]bool{true, true, true, true} {
		return nil, unavailable("board.service returned an unknown clock state.")
	}
	if holder := Path(value, "holder"); holder != nil {
		s.holder, _ = Str(Path(holder, "kind"))
		pid, _ := U64(Path(holder, "pid"))
		s.pid = uint32(pid)
		s.build, _ = Str(Path(holder, "build"))
		s.sinceMS, _ = i64Of(Path(holder, "startedAtMs"))
		s.beatMS, _ = i64Of(Path(holder, "heartbeatAtMs"))
		s.hangs, _ = Path(holder, "leaseExpired").(bool)
	}
	if s.goneMS, _ = i64Of(Path(value, "endedAtMs")); s.hangs {
		s.goneMS = s.beatMS
	}
	s.stoppedMS, s.stopped = i64Of(Path(value, "stoppedAtMs"))
	if fault := Path(value, "lastError"); fault != nil {
		s.errorCode, _ = Str(Path(fault, "code"))
		s.errorText, _ = Str(Path(fault, "message"))
		s.errorMS, _ = i64Of(Path(fault, "atMs"))
	}
	return s, nil
}

// clockUnsupported: this Core has no background clock.
func clockUnsupported(err *SquadError) bool {
	return err != nil && (err.Code == "API_INPUT_INVALID" || err.Code == "SQUAD_CORE_TOO_OLD")
}

func callClockService(core *Core, operation string, input *Object) (*clockService, *SquadError) {
	value, err := core.API(operation, input)
	if err != nil {
		return nil, err
	}
	s, err := readClockDocument(value)
	if err == nil && s.gone() {
		s.readWaiting(core)
	}
	return s, err
}

// idleDuty: some squad's idle alert is on.
func (c *Config) idleDuty() bool { return len(c.IdleAlertSquads()) > 0 }

// setIdleDuty tells Core whether an idle alert is on. Core keeps the answer,
// and tries to start its clock like service.ensure does.
func setIdleDuty(core *Core, active bool) (*clockService, *SquadError) {
	return callClockService(core, "service.duty", Obj("name", "idle-scan", "active", active))
}

// idleDutyNotice follows a saved idle alert; empty when Core knows it or has
// no background clock.
func idleDutyNotice(core *Core, active bool) string {
	if _, err := setIdleDuty(core, active); err != nil && !clockUnsupported(err) {
		return "Saved, but the background clock was not told: " + err.Message + " The next board that opens tells it."
	}
	return ""
}

// tellIdleDuty follows an idle alert saved in the settings overlay.
func (a *boardApp) tellIdleDuty(active bool) {
	a.submit("", func(core *Core) func(*boardApp) {
		notice := idleDutyNotice(core, active)
		return func(a *boardApp) {
			if notice != "" {
				a.say(notice)
			}
		}
	})
}

// openClockService is a board's first read: the duty call also asks Core to
// start its clock when work needs one.
func openClockService(core *Core) (*clockService, *SquadError) {
	var s *clockService
	config, err := LoadBoardConfig(core.BoardAPI())
	if err == nil {
		s, err = setIdleDuty(core, config.idleDuty())
	} else {
		s, err = callClockService(core, "service.ensure", Obj())
	}
	if err == nil || clockUnsupported(err) {
		return s, err
	}
	return callClockService(core, "board.service", Obj())
}

// clockStopWait bounds how long a stop may take: the current call and its
// cleanup. A program that is no board may keep the clock for longer.
const clockStopWait = 30_000

// stopping: a stop is recorded and the clock still holds its lock.
func (s *clockService) stopping(now uint64) bool {
	return s.state == "running" && s.stopped && int64(now) < s.stoppedMS+clockStopWait
}

// settling: the state changes by itself within seconds.
func (s *clockService) settling(now uint64) bool {
	return s != nil && (s.state == "starting" || s.stopping(now))
}

// allowsBoardClock: in manual mode a board may run Core's clock while it is
// open, unless a person stopped it or a background clock has the work.
func (s *clockService) allowsBoardClock() bool {
	return s.mode == "manual" && !s.stopped && s.holder != "background" && s.state != "starting"
}

type clockNotice struct {
	mark, text string
	role       clistyle.Role
}

// goneText is a gone clock in words, with the time when it is known.
func (s *clockService) goneText(now uint64, clock *frameClock) string {
	timed, plain := "no clock for ", "no clock"
	switch s.state {
	case "failed":
		timed, plain = "clock failed, none for ", "clock failed"
	case "unconfirmed":
		timed, plain = "clock silent for ", "clock unconfirmed"
	}
	if s.goneMS <= 0 {
		return plain
	}
	return timed + clock.age(now, uint64(s.goneMS))
}

func waitingJobs(n int) string {
	if n == 1 {
		return "1 job waits"
	}
	return formatUint(uint64(n)) + " jobs wait"
}

// notice is what the header says: only a state that needs attention. A wide
// header also says how many jobs wait, and that a click offers Start.
func (s *clockService) notice(now uint64, clock *frameClock, wide bool) *clockNotice {
	if s.gone() {
		notice := &clockNotice{"◆", s.goneText(now, clock), clistyle.RoleWaiting}
		if s.state == "failed" {
			notice.mark, notice.role = "✕", clistyle.RoleBlocked
		}
		if wide && s.waiting != nil && *s.waiting > 0 {
			notice.text += " · " + waitingJobs(*s.waiting)
		}
		if wide && s.startable() {
			notice.text += " · Start"
		}
		return notice
	}
	switch s.state {
	case "stopped_by_user":
		return &clockNotice{"○", "clock stopped", clistyle.RoleMuted}
	case "unconfirmed":
		return &clockNotice{"◆", "clock unconfirmed", clistyle.RoleWaiting}
	case "starting":
		return &clockNotice{"⠹", "clock starting", clistyle.RoleWorking}
	}
	return nil
}

func clockAge(now uint64, at int64) string {
	return clistyle.RelativeTime(time.Duration(max(0, int64(now)-at)) * time.Millisecond)
}

// text is the clock viewer's one-line state.
func (s *clockService) text() string {
	switch s.state {
	case "stopped_by_user":
		return "stopped by a person"
	case "stopped":
		if s.scheduled {
			return "not running"
		}
		return "not needed now"
	}
	return s.state
}

const clockDuties = "jobs, idle alerts, Digest, workspace snapshots and checks"

// details are the clock viewer's lines and its one action.
func (s *clockService) details(now uint64) (lines []string, start bool) {
	start = s.startable()
	line := "State: " + s.text()
	switch {
	case s.stopping(now):
		line = "State: stopping"
	case s.state == "running" && s.stopped:
		line += ", though a person stopped it " + clockAge(now, s.stoppedMS)
	case s.stopped:
		line += " · " + clockAge(now, s.stoppedMS)
	}
	switch {
	case s.hangs:
		line = "State: hangs · last sign of life " + clockAge(now, s.goneMS)
	case s.gone() && s.goneMS > 0:
		line += " · ended " + clockAge(now, s.goneMS)
	}
	lines = append(lines, line)
	if s.gone() && s.waiting != nil && *s.waiting > 0 {
		lines = append(lines, "Jobs: "+waitingJobs(*s.waiting)+"; a missed one runs once when the clock is back")
	}
	if s.holder != "" {
		beat := " · last beat " + clockAge(now, s.beatMS)
		if s.hangs {
			beat = "" // the state's line has this time
		}
		lines = append(lines, "Process: pid "+formatUint(uint64(s.pid))+" · started "+clockAge(now, s.sinceMS)+beat+" · "+oneLine(s.build, 40))
	}
	if s.errorText != "" && s.state != "running" {
		lines = append(lines, "Last error, "+clockAge(now, s.errorMS)+": "+oneLine(s.errorText, 400))
	}
	mode := "it starts by itself when work needs it"
	switch {
	case s.stopped:
		mode = "but it stays stopped until somebody starts it"
	case s.mode == "manual":
		mode = "nothing starts it by itself; an open board may run it"
	case s.refused():
		mode = "but TMT could not replace this clock"
	case s.hangs:
		mode = "TMT replaces it by itself soon"
	case s.gone() && s.state == "failed":
		mode = "it tries again when tmt is next used"
	case s.gone():
		mode = "it comes back by itself soon"
	}
	lines = append(lines, "Mode: "+s.mode+", "+mode)
	lines = append(lines, "")
	if s.refused() {
		return lines[:len(lines)-1], false
	}
	if s.hangs {
		return append(lines, "Start replaces it with another clock."), true
	}
	if s.holder == "foreground" {
		lines = append(lines, "A program that somebody keeps open runs this clock. Stop ends it only when that program is a board.")
	}
	if start {
		return append(lines, "It runs "+clockDuties+"."), true
	}
	return append(lines, "Stop ends "+clockDuties+", until somebody starts the clock again."), false
}
