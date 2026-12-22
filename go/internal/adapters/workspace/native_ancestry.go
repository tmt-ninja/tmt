package workspace

import (
	"context"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

type readProcessLink func(ctx context.Context, pid int) (sys.ProcessStart, bool)

// captureAncestry is native tmux/workspace.rs native_contains: one capture
// owns the link cache, every link is read in-process, and missing native
// evidence never starts a ps process.
type captureAncestry struct {
	read  readProcessLink
	links map[int]*sys.ProcessStart
}

func newCaptureAncestry(read readProcessLink) *captureAncestry {
	return &captureAncestry{read: read, links: make(map[int]*sys.ProcessStart)}
}

// contains is native_path: at most 64 links, refusing a cycle, PID 0, an
// unreadable or non-running link, a parent that started after its child (a
// reused PID) and the deadline.
func (a *captureAncestry) contains(ctx context.Context, first, ancestor int) bool {
	var chain []int
	pid := first
	var child *sys.ProcessStart
	for range 64 {
		if pid == 0 || slices.Contains(chain, pid) || ctx.Err() != nil {
			return false
		}
		link, cached := a.links[pid]
		if !cached {
			if read, ok := a.read(ctx, pid); ok {
				link = &read
			}
			a.links[pid] = link
		}
		if link == nil || child != nil && link.StartedAfter(*child) {
			return false
		}
		chain = append(chain, pid)
		if pid == ancestor {
			return ctx.Err() == nil
		}
		if link.Parent == 0 {
			return false
		}
		child = link
		pid = link.Parent
	}
	return false
}

// readNativeProcessLink is native process_info.rs link over sys starts: a
// running or stopped process with a precise start in a four-digit year.
func readNativeProcessLink(ctx context.Context, pid int) (sys.ProcessStart, bool) {
	return nativeProcessLink(ctx, pid, sys.ReadProcessStarts)
}

func nativeProcessLink(ctx context.Context, pid int, read func(context.Context, []int) ([]sys.ProcessStart, bool)) (sys.ProcessStart, bool) {
	starts, ok := read(ctx, []int{pid})
	if !ok || len(starts) != 1 || ctx.Err() != nil {
		return sys.ProcessStart{}, false
	}
	start := starts[0]
	switch start.State {
	case 'R', 'S', 'I', 'D', 'U', 'T', 't':
	default:
		return sys.ProcessStart{}, false
	}
	year := time.Unix(int64(start.Seconds), 0).UTC().Year()
	if !start.Precise || start.Seconds == 0 || year < 1000 || year > 9999 || start.Parent < 0 {
		return sys.ProcessStart{}, false
	}
	return start, true
}
