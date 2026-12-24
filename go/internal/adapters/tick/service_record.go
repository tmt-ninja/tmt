package tick

import (
	json "encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const (
	serviceName     = "service.json"
	serviceLockName = "service.lock"
	serviceLimit    = 64 << 10
	serviceTextMax  = 512
	serviceLockWait = 2 * time.Second
)

// ErrServiceRecord is a retained service record that cannot be trusted. It
// never permits a start.
var ErrServiceRecord = errors.New("The background clock does not start, because its record is damaged. Run `" + flavor.Binary + " service start` to replace the record and start the clock.")

var errServiceBusy = errors.New("Nothing was changed, because another process kept the background clock's record busy for two seconds. Run the command again.")

// ServiceFault is the last start or run that failed.
type ServiceFault struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	AtMs    uint64 `json:"atMs"`
}

// ServiceRecord is what the background clock and those who start or stop it
// remember between processes. It stays beside the lease and outside the
// store: a hook reads it without opening SQLite, and an older build ignores it.
type ServiceRecord struct {
	SchemaVersion uint8 `json:"schemaVersion"`
	// StoppedAtMs is set while a person's stop is in force.
	StoppedAtMs *uint64 `json:"stoppedAtMs,omitempty"`
	// Background is the lease token of the clock that was started by itself.
	Background string `json:"background,omitempty"`
	// EndToken names the one clock that was asked to end. A clock with another
	// token never obeys an old request.
	EndToken    string        `json:"endToken,omitempty"`
	AttemptAtMs *uint64       `json:"attemptAtMs,omitempty"`
	LastError   *ServiceFault `json:"lastError,omitempty"`
	// Clock is the clock that last began to work.
	Clock *ClockProcess `json:"clock,omitempty"`
	// EndedAtMs is when the last clock that worked ended. After a crash it is
	// the last heartbeat, once the next clock has taken the lease.
	EndedAtMs *uint64 `json:"endedAtMs,omitempty"`
	// AtRest means that the last clock ended, or was not needed again, because
	// nothing was scheduled. Nobody has to bring it back.
	AtRest bool `json:"atRest,omitempty"`
	// Kept is a person's start in manual mode; it stays in force until a stop.
	Kept bool `json:"kept,omitempty"`
	// JobsFromMs is when a person ended a stop. Times before it are not missed.
	JobsFromMs *uint64 `json:"jobsFromMs,omitempty"`
	// Hang is an expired heartbeat that waits for a second look, and Replaces
	// the token of the hung clock that the current start may end.
	Hang     *HangSight `json:"hang,omitempty"`
	Replaces string     `json:"replaces,omitempty"`
	// Duties are the extension duties that need a clock.
	Duties []string `json:"duties,omitempty"`
}

func validServiceTime(value *uint64) bool {
	return value == nil || *value != 0 && core.ValidJSSafeInteger(*value)
}

func (r ServiceRecord) valid() bool {
	fault := r.LastError
	clock, hang := r.Clock, r.Hang
	return r.SchemaVersion == 1 && validServiceTime(r.StoppedAtMs) && validServiceTime(r.AttemptAtMs) &&
		validServiceTime(r.EndedAtMs) && validServiceTime(r.JobsFromMs) && (r.Replaces == "" || core.ValidUUID(r.Replaces)) &&
		(clock == nil || core.ValidUUID(clock.Token) && clock.PID != 0 && safeText(clock.Start, 64)) &&
		(hang == nil || core.ValidUUID(hang.Token) && validServiceTime(&hang.HeartbeatAtMs) && core.ValidJSSafeInteger(hang.SeenAwakeMs)) &&
		(r.Background == "" || core.ValidUUID(r.Background)) && (r.EndToken == "" || core.ValidUUID(r.EndToken)) &&
		(fault == nil || fault.Code != "" && safeText(fault.Code, 64) && safeText(fault.Message, serviceTextMax) && validServiceTime(&fault.AtMs)) &&
		len(r.Duties) <= 16 && !slices.ContainsFunc(r.Duties, func(duty string) bool { return duty == "" || !safeText(duty, 64) })
}

// ReadService returns the retained record, or an empty one when none exists.
func ReadService(root home.Root) (ServiceRecord, error) {
	dir, err := openDirectory(root, false)
	if errors.Is(err, fs.ErrNotExist) {
		return ServiceRecord{SchemaVersion: 1}, nil
	}
	if err != nil {
		return ServiceRecord{}, err
	}
	defer dir.Close()
	return dir.readService()
}

func (d *directory) readService() (ServiceRecord, error) {
	file, err := d.open(serviceName, os.O_RDONLY)
	if errors.Is(err, fs.ErrNotExist) {
		return ServiceRecord{SchemaVersion: 1}, nil
	}
	if err != nil {
		return ServiceRecord{}, err
	}
	defer file.Close()
	body, err := io.ReadAll(io.LimitReader(file, serviceLimit+1))
	if err != nil {
		return ServiceRecord{}, err
	}
	var record ServiceRecord
	if len(body) > serviceLimit || json.Unmarshal(body, &record) != nil || !record.valid() {
		return ServiceRecord{}, ErrServiceRecord
	}
	return record, nil
}

// ChangeService applies change to the current record under its own lock and
// replaces the file. The lease lock is not needed: a running clock holds that
// one for its whole life. change reports whether to write.
func ChangeService(root home.Root, change func(*ServiceRecord) bool) (ServiceRecord, error) {
	return changeService(root, false, change)
}

// ReplaceService is ChangeService for a person's start or stop, which may begin
// again from a damaged record.
func ReplaceService(root home.Root, change func(*ServiceRecord) bool) (ServiceRecord, error) {
	return changeService(root, true, change)
}

// lockService waits only as long as other writers need for one small file.
func lockService(lock *os.File) error {
	deadline := time.Now().Add(serviceLockWait)
	for {
		locked, err := sys.TryLockExclusive(lock)
		if err != nil || locked {
			return err
		}
		if time.Now().After(deadline) {
			return errServiceBusy
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func changeService(root home.Root, replaceDamaged bool, change func(*ServiceRecord) bool) (ServiceRecord, error) {
	dir, err := openDirectory(root, true)
	if err != nil {
		return ServiceRecord{}, err
	}
	defer dir.Close()
	return dir.changeService(replaceDamaged, change)
}

func (d *directory) changeService(replaceDamaged bool, change func(*ServiceRecord) bool) (ServiceRecord, error) {
	lock, err := d.open(serviceLockName, os.O_CREATE|os.O_RDWR)
	if err != nil {
		return ServiceRecord{}, err
	}
	defer lock.Close()
	if err := lockService(lock); err != nil {
		return ServiceRecord{}, err
	}
	record, err := d.readService()
	if replaceDamaged && errors.Is(err, ErrServiceRecord) {
		record, err = ServiceRecord{SchemaVersion: 1}, nil
	}
	if err != nil {
		return ServiceRecord{}, err
	}
	if !change(&record) {
		return record, nil
	}
	if !record.valid() {
		return ServiceRecord{}, ErrInvalid
	}
	body, err := json.Marshal(record)
	if err != nil {
		return ServiceRecord{}, err
	}
	return record, d.Replace(serviceName, body)
}
