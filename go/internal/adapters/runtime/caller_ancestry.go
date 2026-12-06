//go:build darwin || linux

package runtime

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
)

var errCallerAncestry = errors.New("caller process ancestry is unavailable")

// CallerProcessTable holds one bounded observation for related ancestry
// checks in the same operation.
type CallerProcessTable struct {
	rows map[int]processRow
}

func (o Observer) ReadCallerProcessTable(ctx context.Context) (CallerProcessTable, error) {
	got, err := o.queryPS(ctx, ancestryLimit, "-A", "-o", "pid=,ppid=,comm=")
	if err != nil {
		return CallerProcessTable{}, err
	}
	if got.ExitCode != 0 {
		return CallerProcessTable{}, errCallerAncestry
	}
	return CallerProcessTable{rows: parseProcessRows(got.Stdout, false)}, nil
}

// CallerAncestry reads one bounded process table and returns the exact chain
// from the supplied process through the last positive ancestor.
func (o Observer) CallerAncestry(ctx context.Context, processID int) ([]int, error) {
	if !validPID(processID) {
		return nil, errCallerAncestry
	}
	// Native ancestry.rs chain (#6705): a runner that reads links natively
	// proves the chain with no subprocess; only a runner with no native link
	// read uses ps.
	if processID > 1 {
		if link, ok := o.nativeLink(ctx, processID); ok {
			return o.nativeLinkChain(ctx, processID, link)
		}
	}
	table, err := o.ReadCallerProcessTable(ctx)
	if err != nil {
		return nil, err
	}
	return table.Ancestry(processID)
}

func (table CallerProcessTable) Ancestry(processID int) ([]int, error) {
	return table.chain(processID, false)
}

// Commands returns the basename at each hop of the complete native command
// chain. PID 1 is the boundary, not runtime evidence.
func (table CallerProcessTable) Commands(processID int) ([]string, error) {
	chain, err := table.chain(processID, true)
	if err != nil {
		return nil, err
	}
	commands := make([]string, 0, len(chain))
	for _, pid := range chain {
		commands = append(commands, table.rows[pid].command)
	}
	return commands, nil
}

func (table CallerProcessTable) chain(processID int, beforeInit bool) ([]int, error) {
	if !validPID(processID) {
		return nil, errCallerAncestry
	}
	chain := make([]int, 0, 16)
	for pid := processID; len(chain) < 64; {
		if beforeInit && pid <= 1 {
			return chain, nil
		}
		if !validPID(pid) {
			return nil, errCallerAncestry
		}
		row := table.rows[pid]
		if row.command == "" || slices.Contains(chain, pid) {
			return nil, errCallerAncestry
		}
		chain = append(chain, pid)
		if !beforeInit && row.parent == 0 {
			return chain, nil
		}
		pid = row.parent
	}
	return nil, errCallerAncestry
}

// PinnedCallerAncestry reads parent and incarnation together for each link
// before any host probe can decide which pane owns the caller. It ends before
// PID 1, the unread anchor, or PID 0.
func (o Observer) PinnedCallerAncestry(ctx context.Context, pid int) ([]Incarnation, error) {
	chain := make([]Incarnation, 0, 16)
	var childStart time.Time
	for len(chain) < 64 {
		if !validPID(pid) || slices.ContainsFunc(chain, func(link Incarnation) bool { return link.PID == pid }) {
			break
		}
		observed, parent, err := o.observeCallerLink(ctx, pid)
		if err != nil {
			return nil, err
		}
		if ctx.Err() != nil || (observed.State != Alive && observed.State != Suspended) || !observed.Incarnation.Valid() {
			break
		}
		stamp, err := time.Parse("Mon Jan 2 15:04:05 2006", strings.TrimPrefix(observed.Incarnation.Start, "ps-v1:"))
		if err != nil || !childStart.IsZero() && stamp.After(childStart) {
			break
		}
		chain = append(chain, observed.Incarnation)
		// Native ancestry.rs read_pinned_chain (#7368): PID 1 is a fixed anchor. It cannot
		// exit or be reused while its system lives and started before every process, so a
		// link whose parent is 1 ends the chain with no read of it, and PID 1 is never an
		// entry, provider, host or named match.
		if parent == 0 || parent == 1 {
			return chain, nil
		}
		pid, childStart = parent, stamp
	}
	return nil, errCallerAncestry
}

func (o Observer) observeCallerLink(ctx context.Context, pid int) (Observation, int, error) {
	if reader, ok := o.Process.(nativeProcessReader); ok {
		raw, ok := reader.NativeProcessStarts(ctx, []int{pid})
		if ok && len(raw) == 1 {
			return nativeProcessObservation(pid, raw[0], false), raw[0].Parent, nil
		}
	}
	got, err := o.queryPS(ctx, probeLimit, "-p", strconv.Itoa(pid), "-o", "pid=", "-o", "ppid=", "-o", "lstart=", "-o", "stat=")
	if err != nil {
		return Observation{}, 0, err
	}
	line := strings.TrimSpace(string(got.Stdout))
	if got.ExitCode != 0 || strings.ContainsRune(line, '\n') {
		return Observation{}, 0, errCallerAncestry
	}
	rawPID, remainder := splitPSField(line)
	rawParent, start := splitPSField(remainder)
	parent, err := strconv.ParseUint(rawParent, 10, 31)
	if err != nil || rawPID != strconv.Itoa(pid) {
		return Observation{}, 0, errCallerAncestry
	}
	return parse(pid, []byte(start), false), int(parent), nil
}

// callerLink is native process_info.rs link: a live or stopped process's
// parent and precise start.
type callerLink struct {
	parent  int
	seconds uint64
	micros  uint32
	stopped bool
}

func (l callerLink) laterThan(other callerLink) bool {
	return l.seconds > other.seconds || l.seconds == other.seconds && l.micros > other.micros
}

// nativeLink reads one link from kernel evidence, never ps. A zombie, an
// imprecise start or a start outside a four-digit year is no link.
func (o Observer) nativeLink(ctx context.Context, pid int) (callerLink, bool) {
	reader, ok := o.Process.(nativeProcessReader)
	if !ok {
		return callerLink{}, false
	}
	starts, ok := reader.NativeProcessStarts(ctx, []int{pid})
	if !ok || len(starts) != 1 || ctx.Err() != nil {
		return callerLink{}, false
	}
	start := starts[0]
	stopped := false
	switch start.State {
	case 'R', 'S', 'I', 'D', 'U':
	case 'T', 't':
		stopped = true
	default:
		return callerLink{}, false
	}
	year := time.Unix(int64(start.Seconds), 0).UTC().Year()
	if !start.Precise || start.Seconds == 0 || year < 1000 || year > 9999 || start.Parent < 0 {
		return callerLink{}, false
	}
	return callerLink{parent: start.Parent, seconds: start.Seconds, micros: start.Micros, stopped: stopped}, true
}

// nativeLinkChain is native ancestry.rs native_link_chain: each link's pid,
// parent and start from one read, a parent never started after its child (a
// reused pid), and a second read of every link agreeing on all three. A read
// that fails, disagrees or sees a process that is not live fails closed; it
// is never completed with ps. PID 1 ends the chain unread.
func (o Observer) nativeLinkChain(ctx context.Context, first int, firstLink callerLink) ([]int, error) {
	type read struct {
		pid  int
		link callerLink
	}
	links := make([]read, 0, 16)
	pid, link := first, firstLink
	init := false
	for range 64 {
		if pid <= 1 || !validPID(pid) || slices.ContainsFunc(links, func(seen read) bool { return seen.pid == pid }) {
			return nil, errCallerAncestry
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(links) > 0 && link.laterThan(links[len(links)-1].link) {
			return nil, errCallerAncestry
		}
		links = append(links, read{pid, link})
		if link.parent == 0 {
			break
		}
		if link.parent == 1 {
			init = true
			break
		}
		pid = link.parent
		var ok bool
		if link, ok = o.nativeLink(ctx, pid); !ok {
			return nil, errCallerAncestry
		}
	}
	if !init && links[len(links)-1].link.parent != 0 {
		return nil, errCallerAncestry
	}
	chain := make([]int, 0, len(links)+1)
	for _, seen := range links {
		again, ok := o.nativeLink(ctx, seen.pid)
		if !ok || again != seen.link {
			return nil, errCallerAncestry
		}
		chain = append(chain, seen.pid)
	}
	if init {
		chain = append(chain, 1)
	}
	return chain, nil
}
