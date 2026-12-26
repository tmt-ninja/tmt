package tick

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const (
	// serviceStartWait is how long a start may stay unreported.
	serviceStartWait = 15_000
	// serviceStartEvery is the shortest time between two automatic starts.
	serviceStartEvery = 60_000
	// serviceCleanupWait is the shortest time after a clock ended because it
	// could not confirm the end of a child: the computer is overloaded then.
	serviceCleanupWait = 600_000
)

const (
	ServiceAuto   = "auto"
	ServiceManual = "manual"
)

// ServiceNeed is what the caller read from settings and the store.
type ServiceNeed struct {
	Mode      string
	Scheduled bool
}

// ServiceHolder is the clock that holds the lease, by the way it was started.
type ServiceHolder struct {
	Kind          string `json:"kind"`
	PID           uint32 `json:"pid"`
	Build         string `json:"build"`
	StartedAtMs   uint64 `json:"startedAtMs"`
	HeartbeatAtMs uint64 `json:"heartbeatAtMs"`
	// LeaseExpired means that the clock hangs: a start replaces it.
	LeaseExpired bool `json:"leaseExpired"`
}

// ServiceStatus is the one document that the board and the CLI show.
type ServiceStatus struct {
	SchemaVersion uint8          `json:"schemaVersion"`
	ObservedAtMs  uint64         `json:"observedAtMs"`
	Mode          string         `json:"mode"`
	State         string         `json:"state"`
	Scheduled     bool           `json:"scheduled"`
	Holder        *ServiceHolder `json:"holder"`
	StoppedAtMs   *uint64        `json:"stoppedAtMs"`
	// EndedAtMs is when the last clock ended, for any reason; nil while one runs.
	EndedAtMs *uint64       `json:"endedAtMs"`
	LastError *ServiceFault `json:"lastError"`
	// PathRecorded reports a PATH of a person's terminal for the clock. Without
	// one it has the standard folders only; PathError says why a record is unused.
	PathRecorded bool   `json:"pathRecorded"`
	PathError    string `json:"pathError,omitempty"`
	// Hint tells an agent that reads this answer what it may do about the state.
	Hint string `json:"hint,omitempty"`
}

const stoppedHint = "A person stopped this clock. If you are an agent, do not start it. Tell the person that `" + flavor.Binary + " service start` starts it again."

// ObserveService reads the lease and the record; it writes nothing.
func ObserveService(root home.Root, need ServiceNeed, now uint64) (ServiceStatus, error) {
	clock, err := Status(root, now)
	if err != nil {
		return ServiceStatus{}, err
	}
	record, err := ReadService(root)
	if errors.Is(err, ErrServiceRecord) {
		record = ServiceRecord{LastError: &ServiceFault{Code: "SERVICE_RECORD_DAMAGED", Message: err.Error(), AtMs: now}}
	} else if err != nil {
		return ServiceStatus{}, err
	}
	if clock.Damaged && record.LastError == nil {
		record.LastError = &ServiceFault{Code: "SERVICE_LEASE_DAMAGED", Message: "The file that names the running clock cannot be read. The clock that runs replaces it; without one, the next clock does.", AtMs: now}
	}
	status := ServiceStatus{
		SchemaVersion: 1, ObservedAtMs: now, Mode: need.Mode, Scheduled: need.Scheduled,
		StoppedAtMs: record.StoppedAtMs, LastError: record.LastError,
	}
	path, err := ReadClockPath(root)
	if status.PathRecorded = path != ""; err != nil {
		status.PathError = err.Error()
	}
	held := clock.State == "running" || clock.State == "unconfirmed"
	if held && clock.Holder != nil && record.starting(now) &&
		(clock.Holder.StartedAtMs >= *record.AttemptAtMs || clock.Holder.Token == record.Replaces) {
		// The new clock has not passed its self-test, or ends a hung one first.
		held = false
	}
	if held && clock.Holder != nil {
		status.Holder = record.holder(*clock.Holder)
		status.Holder.LeaseExpired = clock.hung(now) != nil
	}
	if !held {
		status.EndedAtMs = record.ended(clock.Holder)
	}
	switch {
	case held:
		status.State = clock.State
	case record.StoppedAtMs != nil:
		status.State, status.Hint = "stopped_by_user", stoppedHint
	case record.starting(now):
		status.State = "starting"
	case record.LastError != nil && need.Scheduled:
		status.State = "failed"
	default:
		status.State = "stopped"
	}
	return status, nil
}

// ended is when the last clock that worked ended. A crash leaves its holder
// behind, and the last heartbeat is the last sign of life.
func (r ServiceRecord) ended(left *Holder) *uint64 {
	if left == nil || r.Clock != nil && r.Clock.Token != left.Token || r.EndedAtMs != nil && *r.EndedAtMs >= left.HeartbeatAtMs {
		return r.EndedAtMs
	}
	return &left.HeartbeatAtMs
}

// missedFrom is where the search for missed jobs begins, or 0 for none. It goes
// one minute further back than the end: the last pass over the jobs may not have
// finished. A time that already ran does not run again. Times during a person's
// stop are not missed.
func (r ServiceRecord) missedFrom(now uint64) uint64 {
	if r.StoppedAtMs != nil || r.EndedAtMs == nil || *r.EndedAtMs >= now || *r.EndedAtMs <= uint64(minuteMillis) {
		return 0
	}
	from := *r.EndedAtMs - uint64(minuteMillis)
	if r.JobsFromMs != nil {
		from = max(from, *r.JobsFromMs)
	}
	return from
}

func (r ServiceRecord) holder(clock Holder) *ServiceHolder {
	kind := "foreground"
	switch {
	case clock.Mode == "once":
		kind = "once"
	case clock.Token == r.Background:
		kind = "background"
	}
	return &ServiceHolder{Kind: kind, PID: clock.PID, Build: clock.Build, StartedAtMs: clock.StartedAtMs, HeartbeatAtMs: clock.HeartbeatAtMs}
}

// attempted reports an attempt less than within away from now. It can lie a
// little after now: a caller reads the time before it waits for the record, and
// another one was faster. An attempt further in the future is a wall clock that
// went back; it must not block starts.
func (r ServiceRecord) attempted(now, within uint64) bool {
	return r.AttemptAtMs != nil && max(now, *r.AttemptAtMs)-min(now, *r.AttemptAtMs) < within
}

// tooSoon keeps automatic starts apart.
func (r ServiceRecord) tooSoon(now uint64) bool {
	fault := r.LastError
	return r.attempted(now, serviceStartEvery) || fault != nil && fault.Code == componentUnconfirmed && fault.AtMs <= now && now-fault.AtMs < serviceCleanupWait
}

// starting is an attempt whose clock has reported neither success nor failure.
func (r ServiceRecord) starting(now uint64) bool {
	return r.attempted(now, serviceStartWait) && r.Background == "" && r.LastError == nil
}

// Moment is one reading of the two clocks that a start needs.
type Moment struct {
	WallMs uint64
	// AwakeMs does not advance while the computer sleeps.
	AwakeMs uint64
}

func Now() Moment {
	return Moment{WallMs: uint64(time.Now().UnixMilli()), AwakeMs: sys.AwakeMs()}
}

// BeginAutomaticStart claims the one start that is allowed now. The caller
// spawns a clock only when it returns true. In manual mode a person must have
// started the clock before. A hung clock needs a second look.
func BeginAutomaticStart(root home.Root, need ServiceNeed, at Moment) (bool, error) {
	now := at.WallMs
	if !need.Scheduled {
		return false, rest(root)
	}
	if need.Mode != ServiceAuto {
		if record, err := ReadService(root); err != nil || !record.Kept {
			return false, err
		}
	}
	clock, err := Status(root, now)
	if err != nil || clock.occupied(now) {
		return false, err
	}
	return beginStart(root, clock, now, ChangeService, func(r *ServiceRecord, hung *Holder) (start, changed bool) {
		if r.StoppedAtMs != nil || need.Mode != ServiceAuto && !r.Kept || r.tooSoon(now) {
			return false, false
		}
		if hung == nil {
			return true, true
		}
		since, seen := r.sighted(hung, at.AwakeMs)
		if !seen {
			r.AtRest, r.Hang = false, &HangSight{Token: hung.Token, HeartbeatAtMs: hung.HeartbeatAtMs, SeenAwakeMs: at.AwakeMs}
		}
		start = seen && since >= hangConfirm
		return start, start || !seen
	})
}

// rest records that a clock which ended is not needed, so nobody brings it back.
func rest(root home.Root) error {
	if record, err := ReadService(root); err != nil || record.AtRest || record.Clock == nil {
		return err
	}
	_, err := ChangeService(root, func(r *ServiceRecord) bool {
		changed := !r.AtRest
		r.AtRest = true
		return changed
	})
	return err
}

// BeginRequestedStart is a person's start: it ends a stop, needs no schedule,
// replaces a hung clock at once and may begin again from a damaged record.
// Without a start, wait reports whether the caller has to ask again.
func BeginRequestedStart(root home.Root, mode string, now uint64) (begun, wait bool, err error) {
	if _, err := ReplaceService(root, func(r *ServiceRecord) bool {
		changed := r.StoppedAtMs != nil || mode == ServiceManual && !r.Kept
		if r.StoppedAtMs != nil {
			r.StoppedAtMs, r.JobsFromMs = nil, &now
		}
		r.Kept = r.Kept || mode == ServiceManual
		return changed
	}); err != nil {
		return false, false, err
	}
	clock, err := Status(root, now)
	if err != nil {
		return false, false, err
	}
	return claimRequestedStart(root, clock, now)
}

// claimRequestedStart decides on one reading of the clock. A second one could
// find that the clock which prevented this start is gone, and nobody would
// start another. The caller waits for a clock that was asked to end, one
// between its record and the lock, and one that is starting.
func claimRequestedStart(root home.Root, clock ClockStatus, now uint64) (begun, wait bool, err error) {
	if clock.occupied(now) {
		record, err := ReadService(root)
		if err != nil || record.StoppedAtMs != nil {
			return false, false, err
		}
		// A clock takes its record away just before it gives up the lock.
		return false, record.starting(now) || clock.Holder == nil || clock.Holder.Token == record.EndToken, nil
	}
	begun, err = beginStart(root, clock, now, ReplaceService, func(r *ServiceRecord, _ *Holder) (bool, bool) {
		start := !r.starting(now)
		wait = !start && r.StoppedAtMs == nil
		return start, start
	})
	return begun, wait && err == nil, err
}

// declineStart takes back the attempt of a clock that a stop overtook, so a
// start right after the stop need not wait for it.
func declineStart(root home.Root) error {
	_, err := ChangeService(root, func(r *ServiceRecord) bool {
		if r.Background != "" || r.AttemptAtMs == nil {
			return false
		}
		r.AttemptAtMs = nil
		return true
	})
	return err
}

// WantClock follows a change that may need a clock. A clock that is about to
// end without work would else record that nobody has to bring it back.
func WantClock(root home.Root) error {
	if record, err := ReadService(root); err != nil || record.Clock == nil {
		return err
	}
	// The lock of the record orders this against the end of that clock.
	_, err := ChangeService(root, func(r *ServiceRecord) bool {
		changed := r.AtRest
		r.AtRest = false
		return changed
	})
	return err
}

// occupied reports a clock that no start may replace.
func (s ClockStatus) occupied(now uint64) bool {
	return s.State == "running" || s.State == "unconfirmed" && s.hung(now) == nil
}

// beginStart lets decide claim a start, or only change the record. The caller
// has seen that clock is not occupied.
func beginStart(root home.Root, clock ClockStatus, now uint64, change func(home.Root, func(*ServiceRecord) bool) (ServiceRecord, error), decide func(*ServiceRecord, *Holder) (start, changed bool)) (bool, error) {
	hung := clock.hung(now)
	begun := false
	_, err := change(root, func(r *ServiceRecord) bool {
		start, changed := decide(r, hung)
		if begun = start; begun {
			// Until the new clock works, somebody has to go on asking for it.
			r.AtRest = false
			r.AttemptAtMs, r.Background, r.EndToken, r.LastError, r.Hang, r.Replaces = &now, "", "", nil, nil, ""
			if hung != nil {
				r.Replaces = hung.Token
			}
		}
		return changed
	})
	return begun && err == nil, err
}

// StopService records a person's stop. It stays in force until a requested
// start; the background clock reads it and ends by itself.
func StopService(root home.Root, now uint64) error {
	_, err := ReplaceService(root, func(r *ServiceRecord) bool {
		if r.StoppedAtMs != nil {
			return false
		}
		r.StoppedAtMs, r.Kept = &now, false
		return true
	})
	return err
}

// beginClock records the clock that begins to work, and answers from where on
// it looks for missed jobs. A record that cannot be changed costs only that.
func beginClock(root home.Root, clock *ClockProcess, now uint64) (missedFrom uint64) {
	if _, err := ChangeService(root, func(r *ServiceRecord) bool {
		missedFrom = r.missedFrom(now)
		r.Clock, r.AtRest, r.Hang, r.Replaces = clock, false, nil, ""
		return true
	}); err != nil {
		return 0
	}
	return missedFrom
}

// endClock records the orderly end of the clock with token. It must not bring
// back a home that was removed. A clock that is being replaced stood still since
// its last heartbeat. unneeded runs under the lock of the record, so a change
// that needs a clock comes either before it or before WantClock.
func endClock(root home.Root, token string, now, heartbeat uint64, unneeded func() bool) {
	if _, gone := os.Stat(filepath.Join(root.Dir, dirName)); gone != nil {
		return
	}
	_, _ = ChangeService(root, func(r *ServiceRecord) bool {
		if r.Clock == nil || r.Clock.Token != token {
			return false
		}
		if r.Replaces == token {
			now = min(now, heartbeat)
		}
		r.EndedAtMs, r.AtRest = &now, unneeded != nil && unneeded()
		return true
	})
}

// EndBackgroundClock asks the running background clock to end without a
// person's stop, so the next use starts the current build.
func EndBackgroundClock(root home.Root) error {
	// Without a record there is nothing to end, and nothing to create.
	if record, err := ReadService(root); err != nil || record.Background == "" {
		return err
	}
	_, err := ChangeService(root, func(r *ServiceRecord) bool {
		if r.Background == "" || r.EndToken == r.Background {
			return false
		}
		r.EndToken = r.Background
		return true
	})
	return err
}

// adoptService makes the lease's clock the background clock. A stop that came
// first wins.
func adoptService(root home.Root, token string) (bool, error) {
	record, err := ChangeService(root, func(r *ServiceRecord) bool {
		if r.StoppedAtMs != nil {
			return false
		}
		r.Background, r.EndToken, r.LastError = token, "", nil
		return true
	})
	return err == nil && record.Background == token, err
}

// asksToEnd reports whether the clock with token must end.
func (r ServiceRecord) asksToEnd(token string) bool {
	return r.StoppedAtMs != nil || r.EndToken == token
}

// failService keeps the reason why a background clock did not start or go on.
func failService(root home.Root, fault ServiceFault) error {
	_, err := ChangeService(root, func(r *ServiceRecord) bool {
		r.LastError = &fault
		return true
	})
	return err
}
