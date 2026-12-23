package ops

import (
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
	errorText          string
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
	}
	s.stoppedMS, s.stopped = i64Of(Path(value, "stoppedAtMs"))
	if fault := Path(value, "lastError"); fault != nil {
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
	return readClockDocument(value)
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

// notice is what the header says: only a state that needs attention.
func (s *clockService) notice() *clockNotice {
	switch s.state {
	case "stopped_by_user":
		return &clockNotice{"○", "clock stopped", clistyle.RoleMuted}
	case "failed":
		return &clockNotice{"✕", "clock failed", clistyle.RoleBlocked}
	case "unconfirmed":
		return &clockNotice{"◆", "clock unconfirmed", clistyle.RoleWaiting}
	case "starting":
		return &clockNotice{"⠹", "clock starting", clistyle.RoleWorking}
	case "stopped":
		if s.scheduled {
			return &clockNotice{"◆", "no clock", clistyle.RoleWaiting}
		}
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
	start = s.stopped || s.holder == "" && s.state != "starting" && s.state != "unconfirmed"
	line := "State: " + s.text()
	switch {
	case s.stopping(now):
		line = "State: stopping"
	case s.state == "running" && s.stopped:
		line += ", though a person stopped it " + clockAge(now, s.stoppedMS)
	case s.stopped:
		line += " · " + clockAge(now, s.stoppedMS)
	}
	lines = append(lines, line)
	if s.holder != "" {
		lines = append(lines, "Process: pid "+formatUint(uint64(s.pid))+" · started "+clockAge(now, s.sinceMS)+" · last beat "+clockAge(now, s.beatMS)+" · "+oneLine(s.build, 40))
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
	case s.state == "failed":
		mode = "it tries again when tmt is next used"
	}
	lines = append(lines, "Mode: "+s.mode+", "+mode)
	lines = append(lines, "")
	if s.holder == "foreground" {
		lines = append(lines, "A program that somebody keeps open runs this clock. Stop ends it only when that program is a board.")
	}
	if start {
		return append(lines, "It runs "+clockDuties+"."), true
	}
	return append(lines, "Stop ends "+clockDuties+", until somebody starts the clock again."), false
}
