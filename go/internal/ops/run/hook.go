package run

import (
	"io"
	"os"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ops"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

func hook(args []string, in io.Reader, out, diagnostics io.Writer) int {
	if len(args) != 2 || args[0] != "1" {
		return 2
	}
	switch args[1] {
	case "capabilities":
		if _, err := io.WriteString(out, "TMT-HOOKS/1\nlifecycle_observations_v1\ncontext_v1\n"); err != nil {
			return 1
		}
		return 0
	case "observe":
		return ops.ObserveLifecycle(in)
	case "context":
		// Only Core's isolated hook group may be signalled. A direct
		// invocation in another process's group must leave it alone.
		if !sys.OwnsProcessGroup() {
			return ops.ReminderContext(in, out, diagnostics, time.Time{}, nil)
		}
		deadline := time.Now().Add(300 * time.Millisecond)
		// Cover blocking input, cache access and output as well as Core.
		done := make(chan struct{})
		timer := time.AfterFunc(time.Until(deadline), func() {
			defer close(done)
			_ = sys.KillChildGroup(os.Getpid())
		})
		// Disarming is asked for only after Core's session has stopped, so
		// no child of this group is left unsupervised.
		disarmed := false
		disarm := func() bool {
			disarmed = timer.Stop()
			return disarmed
		}
		defer func() {
			if !disarmed && (!time.Now().Before(deadline) || !timer.Stop()) {
				<-done
			}
		}()
		return ops.ReminderContext(in, out, diagnostics, deadline, disarm)
	default:
		return 2
	}
}
