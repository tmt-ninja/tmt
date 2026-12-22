//go:build darwin || linux

package runtime

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

var errCallerAncestry = errors.New("caller process ancestry is unavailable")

// CallerProcessTable holds one bounded observation for related ancestry
// checks in the same operation.
type CallerProcessTable struct {
	rows map[int]processRow
	// native reads each walked chain from verified native links and names
	// (#7366, #7368) instead of one ps table; it fills rows as it walks.
	native *nativeChains
}

type nativeChains struct {
	observer Observer
	// ctx is the bounded operation the table belongs to: native names and
	// links are read lazily, per walked chain, within it.
	ctx context.Context //nolint:containedctx // one table serves one bounded operation
}

// nativeCallerTable is native command_chain's choice (ancestry.rs): a runner
// that reads links and names natively walks with no subprocess.
func (o Observer) nativeCallerTable(ctx context.Context) (CallerProcessTable, bool) {
	if _, links := o.Process.(nativeProcessReader); !links {
		return CallerProcessTable{}, false
	}
	if _, names := o.Process.(nativeTextReader); !names {
		return CallerProcessTable{}, false
	}
	return CallerProcessTable{rows: map[int]processRow{}, native: &nativeChains{observer: o, ctx: ctx}}, true
}

func (o Observer) ReadCallerProcessTable(ctx context.Context) (CallerProcessTable, error) {
	if table, native := o.nativeCallerTable(ctx); native {
		return table, nil
	}
	return o.readCallerPSTable(ctx)
}

func (o Observer) readCallerPSTable(ctx context.Context) (CallerProcessTable, error) {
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
	if table.native != nil {
		if err := table.native.walk(table.rows, processID); err != nil {
			return nil, err
		}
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
		if row.command == "" && !row.opaque || slices.Contains(chain, pid) {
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
	var child callerLink
	for len(chain) < 64 {
		if !validPID(pid) || slices.ContainsFunc(chain, func(link Incarnation) bool { return link.PID == pid }) {
			break
		}
		observed, link, err := o.observeCallerLink(ctx, pid)
		if err != nil {
			return nil, err
		}
		parent := link.parent
		if ctx.Err() != nil || (observed.State != Alive && observed.State != Suspended) || !observed.Incarnation.Valid() {
			break
		}
		if !link.precise {
			stamp, err := time.Parse("Mon Jan 2 15:04:05 2006", strings.TrimPrefix(observed.Incarnation.Start, "ps-v1:"))
			if err != nil || stamp.Unix() < 0 {
				break
			}
			link.seconds = uint64(stamp.Unix())
		}
		if len(chain) > 0 && link.laterThan(child) {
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
		pid, child = parent, link
	}
	return nil, errCallerAncestry
}

// observeCallerLink reads one link of the pinned chain with its start
// order: precise from the native read, whole seconds (filled by the caller
// from the parsed row) from ps.
func (o Observer) observeCallerLink(ctx context.Context, pid int) (Observation, callerLink, error) {
	if reader, ok := o.Process.(nativeProcessReader); ok {
		raw, ok := reader.NativeProcessStarts(ctx, []int{pid})
		if ok && len(raw) == 1 {
			return nativeProcessObservation(pid, raw[0], false),
				callerLink{
					parent:   raw[0].Parent,
					seconds:  raw[0].Seconds,
					micros:   raw[0].Micros,
					ticks:    raw[0].StartTicks,
					hasTicks: raw[0].HasTicks,
					precise:  raw[0].Precise,
				}, nil
		}
	}
	got, err := o.queryPS(ctx, probeLimit, "-p", strconv.Itoa(pid), "-o", "pid=", "-o", "ppid=", "-o", "lstart=", "-o", "stat=")
	if err != nil {
		return Observation{}, callerLink{}, err
	}
	line := strings.TrimSpace(string(got.Stdout))
	if got.ExitCode != 0 || strings.ContainsRune(line, '\n') {
		return Observation{}, callerLink{}, errCallerAncestry
	}
	rawPID, remainder := splitPSField(line)
	rawParent, start := splitPSField(remainder)
	parent, err := strconv.ParseUint(rawParent, 10, 31)
	if err != nil || rawPID != strconv.Itoa(pid) {
		return Observation{}, callerLink{}, errCallerAncestry
	}
	return parse(pid, []byte(start), false), callerLink{parent: int(parent)}, nil
}

// callerLink is native process_info.rs link: a live or stopped process's
// parent and precise start.
type callerLink struct {
	parent   int
	seconds  uint64
	micros   uint32
	ticks    uint64
	hasTicks bool
	stopped  bool
	// precise is a start read natively, with its fraction; a ps start has
	// whole seconds only.
	precise bool
}

// sameStart reports whether two reads observed the same process start. When
// both carry Linux kernel start ticks, the comparison uses ticks alone so a
// wall-clock (btime) step never makes a live process look reused.
func (l callerLink) sameStart(other callerLink) bool {
	if l.hasTicks && other.hasTicks {
		return l.ticks == other.ticks
	}
	if l.hasTicks != other.hasTicks {
		return false
	}
	return l.seconds == other.seconds && l.micros == other.micros && l.precise == other.precise
}

func (l callerLink) same(other callerLink) bool {
	return l.parent == other.parent && l.stopped == other.stopped && l.sameStart(other)
}

// laterThan is native StartOrder::later_than (process/ancestry.rs
// :603-611): two Linux reads compare kernel start ticks; two other precise
// starts compare by seconds and then micros; when either has lost its fraction
// they compare at whole seconds.
func (l callerLink) laterThan(other callerLink) bool {
	if l.hasTicks && other.hasTicks {
		return l.ticks > other.ticks
	}
	if l.precise && other.precise {
		return l.seconds > other.seconds || l.seconds == other.seconds && l.micros > other.micros
	}
	return l.seconds > other.seconds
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
	return callerLink{
		parent:   start.Parent,
		seconds:  start.Seconds,
		micros:   start.Micros,
		ticks:    start.StartTicks,
		hasTicks: start.HasTicks,
		stopped:  stopped,
		precise:  true,
	}, true
}

// nativeLinkChain is native ancestry.rs native_link_chain: the unnamed walk.
// PID 1 ends the chain unread.
func (o Observer) nativeLinkChain(ctx context.Context, first int, firstLink callerLink) ([]int, error) {
	walked, init, err := o.nativeWalk(ctx, first, firstLink, nil)
	if err != nil {
		return nil, err
	}
	chain := make([]int, 0, len(walked)+1)
	for _, seen := range walked {
		chain = append(chain, seen.pid)
	}
	if init {
		chain = append(chain, 1)
	}
	return chain, nil
}

// walkedLink is one link of a verified native walk; name is set only for a
// named walk, and opaque marks a Denied name.
type walkedLink struct {
	pid    int
	link   callerLink
	name   string
	opaque bool
}

func (w walkedLink) same(other walkedLink) bool {
	return w.pid == other.pid && w.name == other.name && w.opaque == other.opaque && w.link.same(other.link)
}

// nativeWalk is native ancestry.rs verified_native_walk: each link's pid,
// parent and start (and, when firstName is set, its command name) from one
// read; a parent never started after its child (a reused pid); and a second
// read of every link agreeing on all of them. A read that fails, disagrees or
// sees a process that is not live fails closed; it is never completed with
// ps. It returns the links nearest first, and whether PID 1 (unread) ends it.
func (o Observer) nativeWalk(ctx context.Context, first int, firstLink callerLink, firstName *walkedLink) ([]walkedLink, bool, error) {
	named := firstName != nil
	read := func(pid int) (walkedLink, bool) {
		link, ok := o.nativeLink(ctx, pid)
		if !ok {
			return walkedLink{}, false
		}
		seen := walkedLink{pid: pid, link: link}
		if named {
			if seen.name, seen.opaque, ok = o.nativeName(ctx, pid); !ok {
				return walkedLink{}, false
			}
		}
		return seen, true
	}
	walked := make([]walkedLink, 0, 16)
	current := walkedLink{pid: first, link: firstLink}
	if named {
		current.name, current.opaque = firstName.name, firstName.opaque
	}
	init := false
	for range 64 {
		pid := current.pid
		if pid <= 1 || !validPID(pid) || slices.ContainsFunc(walked, func(seen walkedLink) bool { return seen.pid == pid }) {
			return nil, false, errCallerAncestry
		}
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		if len(walked) > 0 && current.link.laterThan(walked[len(walked)-1].link) {
			return nil, false, errCallerAncestry
		}
		walked = append(walked, current)
		if current.link.parent == 0 {
			break
		}
		if current.link.parent == 1 {
			init = true
			break
		}
		var ok bool
		if current, ok = read(current.link.parent); !ok {
			return nil, false, errCallerAncestry
		}
	}
	if !init && walked[len(walked)-1].link.parent != 0 {
		return nil, false, errCallerAncestry
	}
	for _, seen := range walked {
		again, ok := read(seen.pid)
		if !ok || !again.same(seen) {
			return nil, false, errCallerAncestry
		}
	}
	return walked, init, nil
}

// nativeName is native ancestry.rs native_name: another user's process is
// named by nothing (opaque), so it never matches an executable; an unreadable
// name fails the walk closed.
func (o Observer) nativeName(ctx context.Context, pid int) (string, bool, bool) {
	reader, ok := o.Process.(nativeTextReader)
	if !ok {
		return "", false, false
	}
	switch name, status := reader.NativeProcessName(ctx, pid); {
	case status == sys.ArgsRead && name != "":
		return name, false, true
	case status == sys.ArgsDenied:
		return "", true, true
	default:
		return "", false, false
	}
}

// walk fills rows with the verified native named chain from first (native
// command_chain). A first process with no native link keeps the ps table, as
// native's does; any later failure fails closed.
func (n *nativeChains) walk(rows map[int]processRow, first int) error {
	if _, walked := rows[first]; walked {
		return nil
	}
	o, ctx := n.observer, n.ctx
	link, ok := o.nativeLink(ctx, first)
	if !ok {
		table, err := o.readCallerPSTable(ctx)
		if err != nil {
			return err
		}
		maps.Copy(rows, table.rows)
		return nil
	}
	name, opaque, ok := o.nativeName(ctx, first)
	if !ok {
		return errCallerAncestry
	}
	walked, init, err := o.nativeWalk(ctx, first, link, &walkedLink{name: name, opaque: opaque})
	if err != nil {
		return err
	}
	for _, seen := range walked {
		row := processRow{parent: seen.link.parent, opaque: seen.opaque}
		if !seen.opaque {
			row.command, row.rawCommand = filepath.Base(seen.name), seen.name
		}
		rows[seen.pid] = row
	}
	if init {
		rows[1] = processRow{parent: 0, opaque: true}
	}
	return nil
}

// psField is the `ps -o` field a processText read stands in for.
type psField string

const (
	psComm psField = "comm="
	psArgs psField = "args="
)

// processText is native ancestry.rs process_text: one process's comm= or
// args= text. A runner that reads it natively never spawns ps for it: the
// process's link is read before and after and must agree, so an exit or a
// reused pid mid-read refuses, and a denied or unreadable process refuses
// too. Only a runner with no native read keeps the bounded ps read.
func (o Observer) processText(ctx context.Context, pid int, field psField, limit int) (string, error) {
	return o.processTextWith(ctx, pid, field, limit, []string{"-o", string(field), "-p", strconv.Itoa(pid)})
}

// processTextWith keeps a call site's own ps argument order for its fallback.
func (o Observer) processTextWith(ctx context.Context, pid int, field psField, limit int, fallback []string) (string, error) {
	if reader, ok := o.Process.(nativeTextReader); ok {
		before, linked := o.nativeLink(ctx, pid)
		var text string
		var status sys.ArgsStatus
		if field == psComm {
			text, status = reader.NativeProcessName(ctx, pid)
		} else {
			var argv []string
			argv, status = reader.NativeProcessArgv(ctx, pid)
			text = strings.Join(argv, " ")
		}
		after, again := o.nativeLink(ctx, pid)
		if status != sys.ArgsRead || !linked || !again || !before.same(after) {
			return "", errCallerAncestry
		}
		return text, nil
	}
	got, err := o.queryPS(ctx, limit, fallback...)
	if err != nil {
		return "", err
	}
	if got.ExitCode != 0 || !utf8.Valid(got.Stdout) {
		return "", errCallerAncestry
	}
	return string(got.Stdout), nil
}
