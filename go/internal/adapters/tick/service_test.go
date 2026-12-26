package tick

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

var needed = ServiceNeed{Mode: ServiceAuto, Scheduled: true}

func serviceState(t *testing.T, root home.Root, need ServiceNeed, now uint64, want string) ServiceStatus {
	t.Helper()
	status, err := ObserveService(root, need, now)
	if err != nil || status.State != want {
		t.Fatalf("state = %q, %v; want %q (%+v)", status.State, err, want, status)
	}
	return status
}

// awakeAt is a moment of a computer that never slept.
func awakeAt(now uint64) Moment { return Moment{WallMs: now, AwakeMs: now} }

func automaticStart(t *testing.T, root home.Root, need ServiceNeed, now uint64, want bool) {
	t.Helper()
	if begun, err := BeginAutomaticStart(root, need, awakeAt(now)); err != nil || begun != want {
		t.Fatalf("automatic start at %d = %t, %v; want %t", now, begun, err, want)
	}
}

func holdClock(t *testing.T, root home.Root, mode string, now uint64) *Lease {
	t.Helper()
	lease, err := Acquire(root, mode, "test", nil, now)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lease.Close() })
	return lease
}

func TestObservingTheServiceCreatesNothing(t *testing.T) {
	root := home.Root{Dir: filepath.Join(t.TempDir(), "home")}
	serviceState(t, root, needed, 100_000, "stopped")
	automaticStart(t, root, ServiceNeed{Mode: ServiceManual, Scheduled: true}, 100_000, false)
	automaticStart(t, root, ServiceNeed{Mode: ServiceAuto}, 100_000, false)
	if _, err := os.Stat(root.Dir); !os.IsNotExist(err) {
		t.Fatalf("a read or a refused start created state: %v", err)
	}
}

func TestServiceLifetime(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	const now = 1_000_000
	automaticStart(t, root, needed, now, true)
	serviceState(t, root, needed, now+serviceStartWait-1, "starting")
	serviceState(t, root, needed, now+serviceStartWait, "stopped")

	lease := holdClock(t, root, "run", now+1)
	// It holds the lease and has not passed its self-test yet.
	if status := serviceState(t, root, needed, now+2, "starting"); status.Holder != nil {
		t.Fatalf("a starting clock = %+v", status.Holder)
	}
	if status := serviceState(t, root, needed, now+serviceStartWait, "running"); status.Holder.Kind != "foreground" {
		t.Fatalf("a clock that was not adopted = %+v", status.Holder)
	}
	if adopted, err := adoptService(root, lease.holder.Token); err != nil || !adopted {
		t.Fatalf("adopt = %t, %v", adopted, err)
	}
	if status := serviceState(t, root, needed, now+2, "running"); status.Holder.Kind != "background" || status.Holder.Build != "test" {
		t.Fatalf("holder = %+v", status.Holder)
	}
	serviceState(t, root, needed, now+1+leaseMillis, "unconfirmed")
	automaticStart(t, root, needed, now+serviceStartEvery+leaseMillis, false)

	if err := StopService(root, now+3); err != nil {
		t.Fatal(err)
	}
	record, err := ReadService(root)
	if err != nil || !record.asksToEnd(lease.holder.Token) {
		t.Fatalf("a stop did not reach the clock: %+v, %v", record, err)
	}
	if status := serviceState(t, root, needed, now+4, "running"); status.StoppedAtMs == nil {
		t.Fatal("a clock that is finishing hides the stop")
	}
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	serviceState(t, root, needed, now+5, "stopped_by_user")
	automaticStart(t, root, needed, now+10*serviceStartEvery, false)
	if begun, _, err := BeginRequestedStart(root, ServiceAuto, now+6); err != nil || !begun {
		t.Fatalf("requested start = %t, %v", begun, err)
	}
	serviceState(t, root, needed, now+7, "starting")
	if begun, _, err := BeginRequestedStart(root, ServiceAuto, now+7); err != nil || begun {
		t.Fatalf("second start while one is starting = %t, %v", begun, err)
	}
}

func TestStopWinsOverAClockThatIsStarting(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	automaticStart(t, root, needed, 1_000_000, true)
	if err := StopService(root, 1_000_001); err != nil {
		t.Fatal(err)
	}
	if adopted, err := adoptService(root, leaseToken()); err != nil || adopted {
		t.Fatalf("adopt after a stop = %t, %v", adopted, err)
	}
	serviceState(t, root, needed, 1_000_002, "stopped_by_user")
}

func TestUpgradeEndsOnlyTheClockItNamed(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	old, next := leaseToken(), leaseToken()
	for _, step := range []func() error{
		func() error { _, err := adoptService(root, old); return err },
		func() error { return EndBackgroundClock(root) },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	record, err := ReadService(root)
	if err != nil || record.StoppedAtMs != nil || !record.asksToEnd(old) || record.asksToEnd(next) {
		t.Fatalf("record = %+v, %v", record, err)
	}
	automaticStart(t, root, needed, 1_000_000, true)
	if _, err := adoptService(root, next); err != nil {
		t.Fatal(err)
	}
	if record, err = ReadService(root); err != nil || record.asksToEnd(next) {
		t.Fatalf("the new clock inherited the request: %+v, %v", record, err)
	}
}

func TestFailedStartIsShownAndLimited(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	const now = 1_000_000
	automaticStart(t, root, needed, now, true)
	if err := failService(root, ServiceFault{Code: "SERVICE_HOST_UNREACHABLE", Message: "tmux did not answer", AtMs: now + 1}); err != nil {
		t.Fatal(err)
	}
	if status := serviceState(t, root, needed, now+2, "failed"); status.LastError.Code != "SERVICE_HOST_UNREACHABLE" {
		t.Fatalf("fault = %+v", status.LastError)
	}
	serviceState(t, root, ServiceNeed{Mode: ServiceAuto}, now+2, "stopped")
	automaticStart(t, root, needed, now+serviceStartEvery-1, false)
	automaticStart(t, root, needed, now+serviceStartEvery, true)
	serviceState(t, root, needed, now+serviceStartEvery, "starting")
	// The wall clock went back: the last attempt is in the future.
	automaticStart(t, root, needed, now-1, true)
}

func TestSimultaneousStartsClaimOne(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	var begun atomic.Int32
	var wg sync.WaitGroup
	errs := make([]error, 10)
	for i := range errs {
		wg.Go(func() {
			ok, err := BeginAutomaticStart(root, needed, awakeAt(1_000_000))
			if errs[i] = err; ok {
				begun.Add(1)
			}
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil || begun.Load() != 1 {
		t.Fatalf("starts = %d, %v", begun.Load(), err)
	}
}

func TestDamagedRecordIsShownAndObeysThePerson(t *testing.T) {
	damage := func(t *testing.T) home.Root {
		root := home.Root{Dir: t.TempDir()}
		if _, err := ChangeService(root, func(*ServiceRecord) bool { return true }); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root.Dir, dirName, serviceName), []byte("{"), 0600); err != nil {
			t.Fatal(err)
		}
		return root
	}
	root := damage(t)
	if status := serviceState(t, root, needed, 1_000_000, "failed"); status.LastError.Code != "SERVICE_RECORD_DAMAGED" {
		t.Fatalf("fault = %+v", status.LastError)
	}
	if begun, err := BeginAutomaticStart(root, needed, awakeAt(1_000_000)); begun || !errors.Is(err, ErrServiceRecord) {
		t.Fatalf("automatic start = %t, %v", begun, err)
	}
	if err := StopService(root, 1_000_001); err != nil {
		t.Fatal(err)
	}
	serviceState(t, root, needed, 1_000_002, "stopped_by_user")
	if begun, _, err := BeginRequestedStart(damage(t), ServiceAuto, 1_000_000); err != nil || !begun {
		t.Fatalf("requested start = %t, %v", begun, err)
	}
}

// A caller reads the time before it waits for the record. The later of two
// callers can therefore bring the earlier time, which is no second start.
func TestACallerWithAnEarlierTimeStartsNoSecondClock(t *testing.T) {
	const now = 10_000_000
	for _, earlier := range []uint64{1, 5000, serviceStartWait - 1} {
		root := home.Root{Dir: t.TempDir()}
		automaticStart(t, root, needed, now, true)
		automaticStart(t, root, needed, now-earlier, false)
		if begun, _, err := BeginRequestedStart(root, ServiceAuto, now-earlier); err != nil || begun {
			t.Fatalf("requested start %d ms earlier = %t, %v", earlier, begun, err)
		}
	}
	// A wall clock that went back further blocks nothing.
	root := home.Root{Dir: t.TempDir()}
	automaticStart(t, root, needed, now, true)
	automaticStart(t, root, needed, now-serviceStartEvery, true)
}
