//go:build darwin || linux

package verifiedstop

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
)

// Native runtime.rs request_runtime_signal: the exact incarnation is
// re-verified right before the one signal, and anything unverifiable refuses
// with no signal.
func TestExplicitSignalReverifiesTheExactIncarnationFirst(t *testing.T) {
	expected := runtime.Incarnation{PID: 42, Start: "ps-v1:Sat Jan 1 00:00:00 2000"}
	alive := runtime.Observation{State: runtime.Alive, Incarnation: expected}
	reused := runtime.Observation{State: runtime.Alive, Incarnation: runtime.Incarnation{PID: 42, Start: "ps-v1:Sun Jan 2 00:00:00 2000"}}
	suspended := runtime.Observation{State: runtime.Suspended, Incarnation: expected}
	for _, tc := range []struct {
		name   string
		row    runtime.Observation
		sent   bool
		refuse bool
	}{
		{"alive", alive, true, false},
		{"gone", runtime.Observation{State: runtime.Gone}, false, false},
		{"reused", reused, false, false},
		{"suspended", suspended, false, true},
		{"unknown", runtime.Observation{}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := &scriptedObserver{t: t, rows: []runtime.Observation{tc.row}}
			var found int
			sent, err := send(t.Context(), o, expected, Kill, func(pid int) (*os.Process, error) {
				found++
				// The current process stands in for the target: signal 0
				// would be the only safe signal, so the alive case refuses
				// before Signal by using a released handle below.
				process, err := os.FindProcess(os.Getpid())
				if err == nil {
					_ = process.Release()
				}
				return process, err
			})
			if found != 1 || len(o.rows) != 0 {
				t.Fatalf("handles = %d, remaining observations = %d", found, len(o.rows))
			}
			if tc.refuse != errors.Is(err, ErrUnverified) {
				t.Fatalf("send error = %v", err)
			}
			// A released handle refuses to signal, so an alive target reports
			// the failed send instead of signalling this test process.
			if tc.sent && (sent || err == nil) {
				t.Fatalf("alive send through a released handle = %t, %v", sent, err)
			}
			if !tc.sent && sent {
				t.Fatalf("signalled a %s process", tc.name)
			}
		})
	}
}

// Native runtime.rs wait_for_runtime_exit: gone ends the wait, the allowance
// ending is a timeout, and evidence that is neither refuses.
func TestExplicitWaitEndsOnExitTimeoutOrUnverifiedEvidence(t *testing.T) {
	expected := runtime.Incarnation{PID: 42, Start: "ps-v1:Sat Jan 1 00:00:00 2000"}
	alive := runtime.Observation{State: runtime.Alive, Incarnation: expected}
	gone := runtime.Observation{State: runtime.Gone}
	o := &scriptedObserver{t: t, rows: []runtime.Observation{alive, alive, gone}}
	if err := waitExit(t.Context(), o, expected, time.Now().Add(5*time.Second)); err != nil || len(o.rows) != 0 {
		t.Fatalf("wait for exit = %v, remaining %d", err, len(o.rows))
	}
	o = &scriptedObserver{t: t, rows: []runtime.Observation{alive, {}}}
	if err := waitExit(t.Context(), o, expected, time.Now().Add(5*time.Second)); !errors.Is(err, ErrUnverified) {
		t.Fatalf("unverified wait = %v", err)
	}
	o = &scriptedObserver{t: t}
	if err := waitExit(t.Context(), o, expected, time.Now()); !errors.Is(err, ErrTimedOut) {
		t.Fatalf("expired wait = %v", err)
	}
}

// lateObserver answers scripted reads; a late read starts before the read's
// deadline and returns after it (native runtime.rs late_read_tests Script).
type lateObserver struct {
	t     *testing.T
	reads []lateRead
}

type lateRead struct {
	late bool
	row  runtime.Observation
}

func (o *lateObserver) Observe(ctx context.Context, pid int) (runtime.Observation, error) {
	if len(o.reads) == 0 || pid != 42 {
		o.t.Fatalf("unexpected observation of PID %d", pid)
	}
	read := o.reads[0]
	o.reads = o.reads[1:]
	if deadline, ok := ctx.Deadline(); ok && read.late {
		time.Sleep(time.Until(deadline) + 2*time.Millisecond)
	}
	return read.row, nil
}

// Native late_read_tests a_read_that_ends_past_the_wait_deadline_is_a_timeout
// and only_a_measured_late_read_is_a_timeout.
func TestExplicitWaitTimesOutOnlyOnAMeasuredLateRead(t *testing.T) {
	expected := runtime.Incarnation{PID: 42, Start: "ps-v1:Sun Sep 27 10:00:00 2026"}
	alive := runtime.Observation{State: runtime.Alive, Incarnation: expected}
	o := &lateObserver{t: t, reads: []lateRead{{false, alive}, {true, alive}}}
	if err := waitExit(t.Context(), o, expected, time.Now().Add(30*time.Millisecond)); !errors.Is(err, ErrTimedOut) {
		t.Fatalf("late read in the wait = %v", err)
	}
	for _, tc := range []struct {
		row  runtime.Observation
		seen string
	}{
		{runtime.Observation{State: runtime.Suspended, Incarnation: expected}, StoppedProcess},
		{runtime.Observation{}, Unreadable},
	} {
		o := &lateObserver{t: t, reads: []lateRead{{false, tc.row}}}
		var unverified Unverified
		if err := waitExit(t.Context(), o, expected, time.Now().Add(200*time.Millisecond)); !errors.As(err, &unverified) || unverified.Observation != tc.seen {
			t.Fatalf("in-time %s read = %v", tc.seen, err)
		}
	}
	if got := (Unverified{Observation: LateRead}).Error(); got != "The agent's process incarnation could not be verified (observation: late_read)" {
		t.Fatalf("late read text = %q", got)
	}
}

// Native late_read_tests
// after_a_late_read_the_signal_re_verifies_the_exact_incarnation_or_sends_nothing.
func TestExplicitSignalAfterALateReadReverifiesOrSendsNothing(t *testing.T) {
	expected := runtime.Incarnation{PID: 42, Start: "ps-v1:Sun Sep 27 10:00:00 2026"}
	reused := runtime.Observation{State: runtime.Alive, Incarnation: runtime.Incarnation{PID: 42, Start: "ps-v1:Sun Sep 27 10:00:05 2026"}}
	noProcess := func(int) (*os.Process, error) {
		process, err := os.FindProcess(os.Getpid())
		if err == nil {
			_ = process.Release()
		}
		return process, err
	}
	for _, signal := range []Signal{Term, Kill} {
		o := &lateObserver{t: t, reads: []lateRead{{false, reused}}}
		if sent, err := send(t.Context(), o, expected, signal, noProcess); sent || err != nil {
			t.Fatalf("signal to a reused pid = %t, %v", sent, err)
		}
		for _, tc := range []struct {
			read lateRead
			seen string
		}{
			{lateRead{true, runtime.Observation{State: runtime.Alive, Incarnation: expected}}, LateRead},
			{lateRead{false, runtime.Observation{State: runtime.Suspended, Incarnation: expected}}, StoppedProcess},
			{lateRead{false, runtime.Observation{}}, Unreadable},
		} {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			if tc.read.late {
				ctx, cancel = context.WithTimeout(t.Context(), 5*time.Millisecond)
			}
			o := &lateObserver{t: t, reads: []lateRead{tc.read}}
			var unverified Unverified
			sent, err := send(ctx, o, expected, signal, noProcess)
			cancel()
			if sent || !errors.As(err, &unverified) || unverified.Observation != tc.seen {
				t.Fatalf("%s re-verification = %t, %v", tc.seen, sent, err)
			}
		}
	}
}
