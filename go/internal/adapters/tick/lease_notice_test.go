package tick

import (
	"bytes"
	"errors"
	"testing"
)

// Native's clock opens storage after it holds the lease (tick/clock.rs
// :73-79). When the open fails the lease is dropped unreleased, and a release
// that then fails is told on stderr with the error's code and nothing else
// (tick/lease.rs :191-198; codes in tick.rs :26-39); the command still
// reports the open's own error.
func TestFailedOpenTellsAnUnconfirmedLeaseCleanupAsNative(t *testing.T) {
	var out bytes.Buffer
	previous := leaseDiagnostics
	leaseDiagnostics = &out
	defer func() { leaseDiagnostics = previous }()
	work := errors.Join(errClockStorage, errors.New("open"))
	for _, row := range []struct {
		release error
		want    string
	}{
		{nil, ""},
		{ErrLeaseLost, "Tick lease cleanup unconfirmed: TICK_LEASE_LOST\n"},
		{errors.New("unlink"), "Tick lease cleanup unconfirmed: TICK_IO\n"},
		{ErrInvalid, "Tick lease cleanup unconfirmed: TICK_INPUT_INVALID\n"},
	} {
		out.Reset()
		got := finishClock(work, nil, func() error { return row.release })
		if got != work || out.String() != row.want {
			t.Errorf("release %v: error %v, stderr %q, want %q", row.release, got, out.String(), row.want)
		}
	}
}
