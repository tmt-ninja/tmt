//go:build darwin || linux

package channel

import (
	"context"
	"errors"
	"os"
	"testing"
)

// The launcher's teardown of its supervisor says native Supervisor::stop's
// texts (drivers/codex/supervisor.rs :208-232) on the lines native prints
// them on (:187, :272, :279).
func TestCodexSupervisorTeardownSaysNativeLines(t *testing.T) {
	const failed, unconfirmed = "Codex supervisor failed; enrollment evidence is retained unless cleanup was confirmed",
		"Codex supervisor cleanup unconfirmed; enrollment retained"
	// A real failed write, as the withdrawal request's would be: the other
	// end is closed.
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	_, request := writer.Write([]byte{'W'})
	if request == nil {
		t.Fatal("the fixture's write to a closed pipe succeeded")
	}
	for _, row := range []struct {
		name            string
		status          int
		wait, request   error
		want            string
		cleanupRetained bool
	}{
		{"ended well", 0, nil, nil, "", false},
		{"ended unsuccessfully", 1, nil, nil, failed, true},
		{"killed by a signal", -1, nil, nil, failed, true},
		{"ended unsuccessfully after a failed request", 1, nil, request, failed, true},
		{"did not end in the wait", 0, context.DeadlineExceeded, nil, unconfirmed, true},
		{"wait failed", 0, errors.New("wait failed"), request, unconfirmed, true},
		{"only the withdrawal request failed", 0, nil, request, "Broken pipe (os error 32)", false},
	} {
		err := codexSupervisorStopError(row.status, row.wait, row.request)
		if row.want == "" {
			if err != nil || CodexSupervisorLine(err, false) != "" {
				t.Errorf("%s: %v, want no error and no line", row.name, err)
			}
			continue
		}
		if err == nil || err.Error() != row.want || errors.Is(err, errCodexCleanup) != row.cleanupRetained {
			t.Errorf("%s: %v (cleanup retained %t), want %q", row.name, err, errors.Is(err, errCodexCleanup), row.want)
		}
		if got := CodexSupervisorLine(err, false); got != "Codex supervisor: "+row.want {
			t.Errorf("%s: line %q", row.name, got)
		}
		// The enrollment path joins it behind the enrollment's own error.
		if got := CodexSupervisorLine(errors.Join(ErrEnrollment, err), true); got != "Codex supervisor startup cleanup: "+row.want {
			t.Errorf("%s: startup line %q", row.name, got)
		}
	}
	if got := CodexSupervisorLine(ErrEnrollment, true); got != "" {
		t.Errorf("an enrollment failure with no teardown error gave the line %q", got)
	}
}
