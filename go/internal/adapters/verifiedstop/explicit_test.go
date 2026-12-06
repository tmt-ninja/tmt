//go:build darwin || linux

package verifiedstop

import (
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
