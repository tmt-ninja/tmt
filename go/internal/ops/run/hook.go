package run

import (
	"os"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ops"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

func hook(args []string, streams ops.Streams) int {
	if len(args) != 2 || args[0] != "1" {
		return 2
	}
	switch args[1] {
	case "capabilities":
		if _, err := streams.Stdout.WriteString("TMT-HOOKS/1\ncontext_v1\n"); err != nil {
			return 1
		}
		return 0
	case "context":
		// Only Core's isolated hook group may be signalled. A direct
		// invocation in another process's group must leave it alone.
		if !sys.OwnsProcessGroup() {
			return 0
		}
		deadline := time.Now().Add(300 * time.Millisecond)
		// Cover blocking input, cache access and output as well as Core.
		done := make(chan struct{})
		timer := time.AfterFunc(time.Until(deadline), func() {
			defer close(done)
			_ = sys.KillChildGroup(os.Getpid())
		})
		defer func() {
			if !time.Now().Before(deadline) || !timer.Stop() {
				<-done
			}
		}()
		return ops.ReminderContext(streams.Stdin, streams.Stdout, streams.Stderr, deadline)
	default:
		return 2
	}
}
