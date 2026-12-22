package workspace

import (
	"context"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// processLink is one native parent and start read, as native
// process_info.rs link returns it.
type processLink struct {
	parent  int
	seconds uint64
	micros  uint32
	// ticks is the Linux kernel start; zero on macOS.
	ticks uint64
}

type readProcessLink func(ctx context.Context, pid int) (processLink, bool)

// captureAncestry is native tmux/workspace.rs native_contains: one capture
// owns the link cache, every link is read in-process, and missing native
// evidence never starts a ps process.
type captureAncestry struct {
	read  readProcessLink
	links map[int]*processLink
}

func newCaptureAncestry(read readProcessLink) *captureAncestry {
	return &captureAncestry{read: read, links: make(map[int]*processLink)}
}

// contains is native_path: at most 64 links, refusing a cycle, PID 0, an
// unreadable or non-running link, a parent that started after its child (a
// reused PID) and the deadline.
func (a *captureAncestry) contains(ctx context.Context, first, ancestor int) bool {
	var chain []int
	pid := first
	var child *processLink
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
		if link == nil || child != nil && link.laterThan(*child) {
			return false
		}
		chain = append(chain, pid)
		if pid == ancestor {
			return ctx.Err() == nil
		}
		if link.parent == 0 {
			return false
		}
		child = link
		pid = link.parent
	}
	return false
}

// laterThan orders starts by kernel ticks where both have them, so a
// wall-clock step between two link reads cannot reorder them.
func (l processLink) laterThan(other processLink) bool {
	if l.ticks != 0 && other.ticks != 0 {
		return l.ticks > other.ticks
	}
	return l.seconds > other.seconds || l.seconds == other.seconds && l.micros > other.micros
}

// readNativeProcessLink is native process_info.rs link over sys starts: a
// running or stopped process with a precise start in a four-digit year.
func readNativeProcessLink(ctx context.Context, pid int) (processLink, bool) {
	return nativeProcessLink(ctx, sys.ReadProcessStarts, pid)
}

func nativeProcessLink(ctx context.Context, read func(context.Context, []int) ([]sys.ProcessStart, bool),
	pid int,
) (processLink, bool) {
	starts, ok := read(ctx, []int{pid})
	if !ok || len(starts) != 1 || ctx.Err() != nil {
		return processLink{}, false
	}
	start := starts[0]
	switch start.State {
	case 'R', 'S', 'I', 'D', 'U', 'T', 't':
	default:
		return processLink{}, false
	}
	year := time.Unix(int64(start.Seconds), 0).UTC().Year()
	if !start.Precise || start.Seconds == 0 || year < 1000 || year > 9999 || start.Parent < 0 {
		return processLink{}, false
	}
	return processLink{parent: start.Parent, seconds: start.Seconds, micros: start.Micros, ticks: start.Ticks}, true
}
