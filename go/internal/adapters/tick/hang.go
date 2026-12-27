//go:build darwin || linux

package tick

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// hangConfirm is how long an expired heartbeat must stay the same, while the
// computer is awake, before an automatic start replaces its clock. A computer
// that wakes finds every lease expired, and a sound clock beats again at once.
const hangConfirm = 30_000

// hangEnd is how long a hung clock gets after each signal.
var hangEnd = [2]time.Duration{3 * time.Second, 2 * time.Second}

// ClockProcess is the exact process of a clock: its number alone could belong
// to another program by now.
type ClockProcess struct {
	Token string `json:"token"`
	PID   uint32 `json:"pid"`
	// Start is empty when the process could not read its own start.
	Start string `json:"start,omitempty"`
}

// HangSight is a heartbeat that an automatic start found expired.
type HangSight struct {
	Token         string `json:"token"`
	HeartbeatAtMs uint64 `json:"heartbeatAtMs"`
	// SeenAwakeMs counts only time in which the computer was awake.
	SeenAwakeMs uint64 `json:"seenAwakeMs"`
}

func ownClockProcess(ctx context.Context, token string) *ClockProcess {
	own := &ClockProcess{Token: token, PID: uint32(os.Getpid())}
	if seen, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, os.Getpid()); err == nil && seen.Incarnation.Valid() {
		own.Start = seen.Incarnation.Start
	}
	return own
}

// hung is the holder of a held lock whose lease ran out, or nil.
func (s ClockStatus) hung(now uint64) *Holder {
	if s.State == "unconfirmed" && s.Holder != nil && now >= s.Holder.ExpiresAtMs {
		return s.Holder
	}
	return nil
}

// sighted reports whether this same heartbeat was seen before, and for how long
// the computer was awake since. After its restart that time begins again.
func (r ServiceRecord) sighted(hung *Holder, awake uint64) (since uint64, seen bool) {
	if r.Hang == nil || r.Hang.Token != hung.Token || r.Hang.HeartbeatAtMs != hung.HeartbeatAtMs || awake < r.Hang.SeenAwakeMs {
		return 0, false
	}
	return awake - r.Hang.SeenAwakeMs, true
}

// ServiceClockHung is the code of a HungError.
const ServiceClockHung = "SERVICE_CLOCK_HUNG"

// HungError leaves a hung clock in place and says what a person can do.
type HungError struct {
	pid    uint32
	proven bool
}

func (e *HungError) Error() string {
	reason := "TMT could not prove that process %d is still that clock"
	if e.proven {
		reason = "process %d did not end"
	}
	return fmt.Sprintf("No new clock was started, because the old one hangs and still holds the lock, and "+reason+
		". End that process yourself, then run `"+flavor.Binary+" service start`.", e.pid)
}

// endHungClock ends the clock that this start replaces.
func endHungClock(ctx context.Context, root home.Root) error {
	record, err := ReadService(root)
	if err != nil || record.Replaces == "" {
		return nil // the lease decides
	}
	return endHung(ctx, root, record.Replaces)
}

// endHung ends the hung clock with token. It signals only the exact recorded
// process, and never one that beats again. It needs no lock: the clock can hang
// while it holds the one of the record. Two starts can do this at once.
func endHung(ctx context.Context, root home.Root, token string) error {
	held := func() (*Holder, error) {
		now := uint64(time.Now().UnixMilli())
		clock, err := Status(root, now)
		if err != nil {
			return nil, err
		}
		if clock.State == "running" {
			return nil, &BusyError{Status: clock}
		}
		if hung := clock.hung(now); hung != nil && hung.Token == token {
			return hung, nil
		}
		return nil, nil
	}
	hung, err := held()
	if err != nil || hung == nil {
		return err
	}
	record, err := ReadService(root)
	if err != nil {
		return &HungError{pid: hung.PID}
	}
	expected := record.Clock
	if expected == nil || expected.Token != hung.Token || expected.PID != hung.PID || expected.Start == "" || int(hung.PID) == os.Getpid() {
		return &HungError{pid: hung.PID}
	}
	// On Linux the handle pins the process before the last look at it.
	old, err := os.FindProcess(int(hung.PID))
	if err != nil {
		return &HungError{pid: hung.PID}
	}
	defer func() { _ = old.Release() }()
	observer := runtime.Observer{Process: process.Runner{}}
	want := runtime.Incarnation{PID: int(expected.PID), Start: expected.Start}
	for i, signal := range []func() error{func() error { return sys.TerminateProcess(old) }, old.Kill} {
		seen, err := observer.Observe(ctx, want.PID)
		if err != nil || seen.State != runtime.Alive && seen.State != runtime.Suspended || !seen.Incarnation.Same(want) {
			// Another start can have ended it since the last look.
			if left, err := held(); err != nil || left == nil {
				return err
			}
			return &HungError{pid: hung.PID, proven: i > 0}
		}
		if err := signal(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			return &HungError{pid: hung.PID, proven: true}
		}
		for deadline := time.Now().Add(hangEnd[i]); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if left, err := held(); err != nil || left == nil {
				return err
			}
		}
	}
	return &HungError{pid: hung.PID, proven: true}
}
