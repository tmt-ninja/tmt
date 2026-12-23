package tick

import (
	"context"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const (
	// watchEvery is how often a long-lived process looks after the clock. A look
	// within a minute of the last start asks for nothing, so two fit in a minute.
	watchEvery = 30 * time.Second
	// watchAgain follows a look that asked for a start: a hang needs a second.
	watchAgain = (hangConfirm + 1000) * time.Millisecond
	watchCall  = 15 * time.Second
)

const ensureRequest = `{"version":1,"operation":"service.ensure","input":{}}`

// mayReturn reports whether a clock that worked before is gone or hangs, though
// nobody asked it to stop. It reads two small files and opens no store.
func mayReturn(root home.Root, now uint64) bool {
	record, err := ReadService(root)
	if err != nil || record.AtRest || !MayStart(root, now) {
		return false
	}
	clock, err := Status(root, now)
	return err == nil && (record.EndedAtMs != nil || clock.Holder != nil)
}

// Watch looks after the clock until ctx ends: a long-lived process of the user
// calls it, so that a clock that crashed or hangs comes back while every agent
// is idle. The installed program decides and starts, so a process that is older
// than an upgrade starts the current build. The lease lets one of many win.
func (s Starter) Watch(ctx context.Context, root home.Root, runner ports.Process) {
	s.watch(ctx, root, runner, watchEvery, watchAgain)
}

func (s Starter) watch(ctx context.Context, root home.Root, runner ports.Process, every, again time.Duration) {
	timer := time.NewTimer(every)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		next := every
		if mayReturn(root, uint64(time.Now().UnixMilli())) {
			_, _ = runner.Run(ctx, ports.ProcessSpec{Path: s.Executable, Args: []string{"api"}, Env: s.environment(root, ""),
				Stdin: []byte(ensureRequest), Timeout: watchCall, MaxOut: 64 << 10, MaxStderr: 8192})
			next = again
		}
		timer.Reset(next)
	}
}
