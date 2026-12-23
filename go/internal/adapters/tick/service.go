package tick

import (
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

const (
	// serviceStartWait is how long a start may stay unreported.
	serviceStartWait = 15_000
	// serviceStartEvery is the shortest time between two automatic starts.
	serviceStartEvery = 60_000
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
	LastError     *ServiceFault  `json:"lastError"`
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
	status := ServiceStatus{
		SchemaVersion: 1, ObservedAtMs: now, Mode: need.Mode, Scheduled: need.Scheduled,
		StoppedAtMs: record.StoppedAtMs, LastError: record.LastError,
	}
	path, err := ReadClockPath(root)
	if status.PathRecorded = path != ""; err != nil {
		status.PathError = err.Error()
	}
	held := clock.State == "running" || clock.State == "unconfirmed"
	if held && clock.Holder != nil && record.starting(now) && clock.Holder.StartedAtMs >= *record.AttemptAtMs {
		// The new clock holds the lease but has not passed its self-test.
		held = false
	}
	if held && clock.Holder != nil {
		status.Holder = record.holder(*clock.Holder)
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

// attempted reports an attempt less than within ago. An attempt in the future
// is a wall clock that went back; it must not block starts.
func (r ServiceRecord) attempted(now, within uint64) bool {
	return r.AttemptAtMs != nil && now >= *r.AttemptAtMs && now-*r.AttemptAtMs < within
}

// starting is an attempt whose clock has reported neither success nor failure.
func (r ServiceRecord) starting(now uint64) bool {
	return r.attempted(now, serviceStartWait) && r.Background == "" && r.LastError == nil
}

// BeginAutomaticStart claims the one start that is allowed now. The caller
// spawns a clock only when it returns true.
func BeginAutomaticStart(root home.Root, need ServiceNeed, now uint64) (bool, error) {
	if need.Mode != ServiceAuto || !need.Scheduled {
		return false, nil
	}
	return beginStart(root, now, ChangeService, func(r *ServiceRecord) bool {
		return r.StoppedAtMs == nil && !r.attempted(now, serviceStartEvery)
	})
}

// BeginRequestedStart is a person's start: it ends a stop, needs no schedule
// and may begin again from a damaged record.
func BeginRequestedStart(root home.Root, now uint64) (bool, error) {
	if _, err := ReplaceService(root, func(r *ServiceRecord) bool {
		changed := r.StoppedAtMs != nil
		r.StoppedAtMs = nil
		return changed
	}); err != nil {
		return false, err
	}
	return beginStart(root, now, ReplaceService, func(r *ServiceRecord) bool { return !r.starting(now) })
}

func beginStart(root home.Root, now uint64, change func(home.Root, func(*ServiceRecord) bool) (ServiceRecord, error), allowed func(*ServiceRecord) bool) (bool, error) {
	clock, err := Status(root, now)
	if err != nil {
		return false, err
	}
	if clock.State == "running" || clock.State == "unconfirmed" {
		return false, nil
	}
	begun := false
	_, err = change(root, func(r *ServiceRecord) bool {
		if begun = allowed(r); begun {
			r.AttemptAtMs, r.Background, r.EndToken, r.LastError = &now, "", "", nil
		}
		return begun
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
		r.StoppedAtMs = &now
		return true
	})
	return err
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
