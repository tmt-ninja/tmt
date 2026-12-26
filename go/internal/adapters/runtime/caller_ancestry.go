//go:build darwin || linux

package runtime

import (
	"context"
	"errors"
	"fmt"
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

// refusedLink names the process whose link refused a native walk, and why. It
// carries no process name, argument or path, so it may reach public output.
type refusedLink struct {
	pid    int
	reason string
}

func (e *refusedLink) Error() string { return fmt.Sprintf("Process %d %s.", e.pid, e.reason) }

func (e *refusedLink) Unwrap() error { return errCallerAncestry }

func refuseLink(pid int, format string, args ...any) error {
	return &refusedLink{pid: pid, reason: fmt.Sprintf(format, args...)}
}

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
	return o.CallerAncestryTo(ctx, processID, 0)
}

// CallerAncestryTo is CallerAncestry that ends at the process last when the
// chain holds it, and leaves its ancestors unread. The supervisor of a built-in
// member outlives the launcher above it, which exits while the member's first
// hook asks for its caller (#8844); that exit says nothing about the member.
func (o Observer) CallerAncestryTo(ctx context.Context, processID, last int) ([]int, error) {
	if !validPID(processID) {
		return nil, errCallerAncestry
	}
	// Native ancestry.rs chain (#6705): a runner that reads links natively
	// proves the chain with no subprocess; only a runner with no native link
	// read uses ps.
	if processID > 1 {
		if link, ok := o.nativeLink(ctx, processID); ok {
			return o.nativeLinkChain(ctx, processID, link, last)
		}
	}
	table, err := o.ReadCallerProcessTable(ctx)
	if err != nil {
		return nil, err
	}
	return table.chain(processID, false, last)
}

// HasChildren reports whether any process has pid as its parent.
func (o Observer) HasChildren(ctx context.Context, pid int) (bool, error) {
	return o.HasChildrenBeside(ctx, pid, 0)
}

// HasChildrenBeside is HasChildren without the child except.
func (o Observer) HasChildrenBeside(ctx context.Context, pid, except int) (bool, error) {
	table, err := o.readCallerPSTable(ctx)
	if err != nil {
		return false, err
	}
	for child, row := range table.rows {
		if row.parent == pid && child != except {
			return true, nil
		}
	}
	return false, nil
}

// OtherInTerminal names a process, with its command, that runs in the terminal
// of pid or below pid and is not harmless; pid itself counts too. It answers ""
// when there is none. An agent whose launcher was killed keeps the terminal, but
// no longer the parent. A pid that is gone or has no terminal is an error.
func (o Observer) OtherInTerminal(ctx context.Context, pid int, harmless func(command string) bool) (string, error) {
	if !validPID(pid) {
		return "", errCallerAncestry
	}
	got, err := o.queryPS(ctx, ancestryLimit, "-A", "-o", "pid=,ppid=,tty=,stat=,comm=")
	if err != nil {
		return "", err
	}
	if got.ExitCode != 0 {
		return "", errCallerAncestry
	}
	root, terminal := strconv.Itoa(pid), ""
	var rows [][]string
	for line := range strings.Lines(string(got.Stdout)) {
		fields := strings.Fields(line)
		if len(fields) < 5 || strings.HasPrefix(fields[3], "Z") {
			continue
		}
		rows = append(rows, fields)
		if fields[0] == root && !strings.HasPrefix(fields[2], "?") && fields[2] != "-" {
			terminal = fields[2]
		}
	}
	if terminal == "" {
		return "", errCallerAncestry
	}
	for _, fields := range rows {
		command := filepath.Base(strings.Join(fields[4:], " "))
		if (fields[1] == root || fields[2] == terminal) && !harmless(command) {
			return fmt.Sprintf("%s (process %s)", command, fields[0]), nil
		}
	}
	return "", nil
}

func (table CallerProcessTable) Ancestry(processID int) ([]int, error) {
	return table.chain(processID, false, 0)
}

// Commands returns the basename at each hop of the complete native command
// chain. PID 1 is the boundary, not runtime evidence.
func (table CallerProcessTable) Commands(processID int) ([]string, error) {
	chain, err := table.chain(processID, true, 0)
	if err != nil {
		return nil, err
	}
	commands := make([]string, 0, len(chain))
	for _, pid := range chain {
		commands = append(commands, table.rows[pid].command)
	}
	return commands, nil
}

// chain ends at the process last when it holds it (see CallerAncestryTo).
func (table CallerProcessTable) chain(processID int, beforeInit bool, last int) ([]int, error) {
	if !validPID(processID) {
		return nil, errCallerAncestry
	}
	if table.native != nil {
		if err := table.native.walk(table.rows, processID, last); err != nil {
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
		if pid == last || !beforeInit && row.parent == 0 {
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
	chain, _, err := o.pinnedCallerLinks(ctx, pid)
	return chain, err
}

// CallerOnPaneTerminal reports whether pid runs in the pane whose main process
// is pane, with no other terminal in between: the pane is on pid's pinned
// ancestry, and no process up to it has another controlling terminal. A
// terminal host inside the pane gives its own panes a terminal of their own, so
// true excludes a nearer host without asking one. A hook may run detached, with
// no terminal, below its agent. False decides nothing.
func (o Observer) CallerOnPaneTerminal(ctx context.Context, pid int, pane Incarnation) bool {
	chain, terminals, err := o.pinnedCallerLinks(ctx, pid)
	depth := slices.IndexFunc(chain, pane.Same)
	if err != nil || depth < 0 || terminals[depth] == 0 {
		return false
	}
	below := terminals[:depth]
	for len(below) > 0 && below[0] == 0 {
		below = below[1:]
	}
	return !slices.ContainsFunc(below, func(terminal uint64) bool { return terminal != terminals[depth] })
}

func (o Observer) pinnedCallerLinks(ctx context.Context, pid int) ([]Incarnation, []uint64, error) {
	chain, terminals := make([]Incarnation, 0, 16), make([]uint64, 0, 16)
	var child sys.ProcessStart
	for range 2 * callerAncestorLimit {
		if len(chain) == callerAncestorLimit || !validPID(pid) || slices.ContainsFunc(chain, func(link Incarnation) bool { return link.PID == pid }) {
			break
		}
		incarnation, link, err := o.pinnedLink(ctx, pid)
		if err == nil && len(chain) == 0 && link.Exiting {
			break // only an ancestor may be exiting
		}
		if err == nil && len(chain) > 0 && link.StartedAfter(child) {
			break
		}
		if err != nil {
			// The parent exited before it was read: its child now has another one,
			// from which the chain goes on, as in nativeWalk (#8694).
			if len(chain) == 0 {
				return nil, nil, err
			}
			moved, ok := o.reparentedLink(ctx, chain[len(chain)-1].PID, child)
			if !ok {
				return nil, nil, err
			}
			link = moved
		} else {
			chain, terminals = append(chain, incarnation), append(terminals, link.Terminal)
		}
		// Native ancestry.rs read_pinned_chain (#7368): PID 1 is a fixed anchor. It cannot
		// exit or be reused while its system lives and started before every process, so a
		// link whose parent is 1 ends the chain with no read of it, and PID 1 is never an
		// entry, provider, host or named match.
		if link.Parent == 0 || link.Parent == 1 {
			return chain, terminals, nil
		}
		pid, child = link.Parent, link
	}
	return nil, nil, errCallerAncestry
}

// pinnedLink reads one live process with its start order.
func (o Observer) pinnedLink(ctx context.Context, pid int) (Incarnation, sys.ProcessStart, error) {
	observed, link, err := o.observeCallerLink(ctx, pid)
	if err != nil {
		return Incarnation{}, sys.ProcessStart{}, err
	}
	if ctx.Err() != nil || (observed.State != Alive && observed.State != Suspended) || !observed.Incarnation.Valid() {
		return Incarnation{}, sys.ProcessStart{}, errCallerAncestry
	}
	if !link.Precise {
		stamp, err := time.Parse("Mon Jan 2 15:04:05 2006", strings.TrimPrefix(observed.Incarnation.Start, "ps-v1:"))
		if err != nil || stamp.Unix() < 0 {
			return Incarnation{}, sys.ProcessStart{}, errCallerAncestry
		}
		link.Seconds = uint64(stamp.Unix())
	}
	return observed.Incarnation, link, nil
}

// observeCallerLink reads one link of the pinned chain with its start
// order: precise from the native read, whole seconds (filled by the caller
// from the parsed row) from ps.
func (o Observer) observeCallerLink(ctx context.Context, pid int) (Observation, sys.ProcessStart, error) {
	if reader, ok := o.Process.(nativeProcessReader); ok {
		raw, ok := reader.NativeProcessStarts(ctx, []int{pid})
		if ok && len(raw) == 1 {
			link := raw[0]
			if link.Exiting {
				link.State = 'S' // still its child's parent, as in ancestorLink
			}
			return nativeProcessObservation(pid, link, false), link, nil
		}
	}
	got, err := o.queryPS(ctx, probeLimit, "-p", strconv.Itoa(pid), "-o", "pid=", "-o", "ppid=", "-o", "lstart=", "-o", "stat=")
	if err != nil {
		return Observation{}, sys.ProcessStart{}, err
	}
	line := strings.TrimSpace(string(got.Stdout))
	if got.ExitCode != 0 || strings.ContainsRune(line, '\n') {
		return Observation{}, sys.ProcessStart{}, errCallerAncestry
	}
	rawPID, remainder := splitPSField(line)
	rawParent, start := splitPSField(remainder)
	parent, err := strconv.ParseUint(rawParent, 10, 31)
	if err != nil || rawPID != strconv.Itoa(pid) {
		return Observation{}, sys.ProcessStart{}, errCallerAncestry
	}
	return parse(pid, []byte(start), false), sys.ProcessStart{Parent: int(parent)}, nil
}

// sameRun reports whether two link reads of one PID saw the same process,
// still running or still stopped.
func sameRun(first, again sys.ProcessStart) bool {
	return first.SameStart(again) && linkStopped(first) == linkStopped(again)
}

func linkStopped(link sys.ProcessStart) bool { return link.State == 'T' || link.State == 't' }

// nativeLink is a link of a process that runs or is stopped.
func (o Observer) nativeLink(ctx context.Context, pid int) (sys.ProcessStart, bool) {
	link, ok := o.ancestorLink(ctx, pid)
	return link, ok && !link.Exiting
}

// ancestorLink reads one link from kernel evidence, never ps. A process that is
// still exiting is the parent that the kernel names (#8694). A zombie, an
// imprecise start or a start outside a four-digit year is no link.
func (o Observer) ancestorLink(ctx context.Context, pid int) (sys.ProcessStart, bool) {
	reader, ok := o.Process.(nativeProcessReader)
	if !ok {
		return sys.ProcessStart{}, false
	}
	starts, ok := reader.NativeProcessStarts(ctx, []int{pid})
	if !ok || len(starts) != 1 || ctx.Err() != nil {
		return sys.ProcessStart{}, false
	}
	start := starts[0]
	switch start.State {
	case 'R', 'S', 'I', 'D', 'U', 'T', 't':
	case 'Z':
		if !start.Exiting {
			return sys.ProcessStart{}, false
		}
	default:
		return sys.ProcessStart{}, false
	}
	year := time.Unix(int64(start.Seconds), 0).UTC().Year()
	if !start.Precise || start.Seconds == 0 || year < 1000 || year > 9999 || start.Parent < 0 {
		return sys.ProcessStart{}, false
	}
	return start, true
}

// nativeLinkChain is native ancestry.rs native_link_chain: the unnamed walk.
// PID 1 ends the chain unread, and so does the parent of last.
func (o Observer) nativeLinkChain(ctx context.Context, first int, firstLink sys.ProcessStart, last int) ([]int, error) {
	walked, init, err := o.nativeWalk(ctx, first, firstLink, nil, last)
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
	link   sys.ProcessStart
	name   string
	opaque bool
}

// callerAncestorLimit bounds a verified chain.
const callerAncestorLimit = 64

// nativeWalk reads each link's pid, parent and start (and, when firstName is
// set, its command name) twice, and both reads must agree. A parent never
// started after its child (a reused pid). When an ancestor exits during the
// walk, the kernel gives its child another parent: the exited process and
// those only it led to are no ancestors any more, and the chain goes on from
// the parent the child has now (#8694). Any other read that fails, disagrees
// or sees a process that is not live fails closed; it is never completed with
// ps. It returns the links nearest first, and whether PID 1 (unread) ends it.
// The walk ends at last, whose own parent is no part of it and may change.
func (o Observer) nativeWalk(ctx context.Context, first int, firstLink sys.ProcessStart, firstName *walkedLink, last int) ([]walkedLink, bool, error) {
	named := firstName != nil
	read := func(pid int) (walkedLink, bool) {
		link, ok := o.ancestorLink(ctx, pid)
		if !ok || pid == first && link.Exiting { // only an ancestor may be exiting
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
	if first <= 1 || !validPID(first) {
		return nil, false, refuseLink(first, "cannot be a caller")
	}
	walked := append(make([]walkedLink, 0, 16), walkedLink{pid: first, link: firstLink})
	if named {
		walked[0].name, walked[0].opaque = firstName.name, firstName.opaque
	}
	agreed := 0 // the links whose second read agreed
	// reparented cuts the chain at its i-th link when that process now has
	// another parent; every link that is left is then read again.
	reparented := func(i int) bool {
		if i < 0 {
			return false
		}
		link, moved := o.reparentedLink(ctx, walked[i].pid, walked[i].link)
		if moved {
			walked[i].link, walked, agreed = link, walked[:i+1], 0
		}
		return moved
	}
	// Each step reads a link; a chain that loses ancestors cannot run on.
	for range 4 * callerAncestorLimit {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		end := len(walked) - 1
		child := walked[end]
		if parent := child.link.Parent; parent > 1 && child.pid != last {
			if len(walked) == callerAncestorLimit {
				return nil, false, refuseLink(first, "has too many ancestors")
			}
			if !validPID(parent) || slices.ContainsFunc(walked, func(seen walkedLink) bool { return seen.pid == parent }) {
				return nil, false, refuseLink(parent, "cannot be the parent of %d", child.pid)
			}
			current, ok := read(parent)
			switch {
			case ok && current.link.StartedAfter(child.link):
				return nil, false, refuseLink(parent, "started after its child %d", child.pid)
			case ok:
				walked = append(walked, current)
			case !reparented(end):
				return nil, false, refuseLink(parent, "is the parent of %d and could not be read", child.pid)
			}
			continue
		}
		if agreed == len(walked) {
			return walked, child.link.Parent == 1 && child.pid != last, nil
		}
		seen := walked[agreed]
		again, ok := read(seen.pid)
		switch {
		case !ok && !reparented(agreed-1):
			return nil, false, refuseLink(seen.pid, "could not be read again")
		case !ok:
		case !sameRun(seen.link, again.link):
			return nil, false, refuseLink(seen.pid, "was replaced, stopped or continued between two reads")
		case again.name != seen.name || again.opaque != seen.opaque:
			return nil, false, refuseLink(seen.pid, "changed its program between two reads")
		case again.link.Parent != seen.link.Parent && seen.pid != last:
			if !reparented(agreed) {
				return nil, false, refuseLink(seen.pid, "changed its parent from %d to %d between two reads", seen.link.Parent, again.link.Parent)
			}
		default:
			agreed++
		}
	}
	return nil, false, refuseLink(first, "lost too many ancestors during the check")
}

// reparentedLink reads child again and returns its link when the same process
// now has another parent, which the kernel records when a parent exits.
func (o Observer) reparentedLink(ctx context.Context, pid int, child sys.ProcessStart) (sys.ProcessStart, bool) {
	again, ok := o.ancestorLink(ctx, pid)
	return again, ok && sameRun(child, again) && again.Parent != child.Parent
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
func (n *nativeChains) walk(rows map[int]processRow, first, last int) error {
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
		return refuseLink(first, "has no readable name")
	}
	walked, init, err := o.nativeWalk(ctx, first, link, &walkedLink{name: name, opaque: opaque}, last)
	if err != nil {
		return err
	}
	for _, seen := range walked {
		row := processRow{parent: seen.link.Parent, opaque: seen.opaque}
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

// processArgv is processText for args=, word by word. Only the ps fallback
// cannot tell a space inside a word from one between two.
func (o Observer) processArgv(ctx context.Context, pid int) ([]string, error) {
	reader, ok := o.Process.(nativeTextReader)
	if !ok {
		args, err := o.processText(ctx, pid, psArgs, 16*1024)
		return strings.Fields(args), err
	}
	before, linked := o.nativeLink(ctx, pid)
	argv, status := reader.NativeProcessArgv(ctx, pid)
	after, again := o.nativeLink(ctx, pid)
	if status != sys.ArgsRead || !linked || !again || before.Parent != after.Parent || !sameRun(before, after) {
		return nil, errCallerAncestry
	}
	return argv, nil
}

// processTextWith keeps a call site's own ps argument order for its fallback.
func (o Observer) processTextWith(ctx context.Context, pid int, field psField, limit int, fallback []string) (string, error) {
	if reader, ok := o.Process.(nativeTextReader); ok {
		if field != psComm {
			argv, err := o.processArgv(ctx, pid)
			return strings.Join(argv, " "), err
		}
		before, linked := o.nativeLink(ctx, pid)
		text, status := reader.NativeProcessName(ctx, pid)
		after, again := o.nativeLink(ctx, pid)
		if status != sys.ArgsRead || !linked || !again || before.Parent != after.Parent || !sameRun(before, after) {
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
