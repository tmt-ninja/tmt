//go:build darwin || linux

package runtime

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Incarnation is a local process ID paired with its observed UTC start token.
type Incarnation struct {
	_     [0]func() // no ==: compare with Same
	PID   int
	Start string
	// ticks is the kernel start of a native Linux read (sys.ProcessStart.Ticks).
	// It never leaves the process: a stored, sent or ps-read start has zero.
	// Build a value with another Start from a new literal, not by assignment.
	ticks uint64
}

// Same reports whether both values name one process. Two native Linux reads
// compare by the kernel's ticks, so a wall-clock step between them changes
// nothing. A value without ticks has only its token, which does move with the
// clock on Linux.
func (i Incarnation) Same(other Incarnation) bool {
	if i.PID != other.PID {
		return false
	}
	if i.ticks != 0 && other.ticks != 0 {
		return i.ticks == other.ticks
	}
	return i.Start == other.Start
}

func (i Incarnation) Valid() bool {
	stamp, found := strings.CutPrefix(i.Start, "ps-v1:")
	fields := strings.Fields(stamp)
	return validPID(i.PID) && found && validStart(fields) && strings.Join(fields, " ") == stamp
}

// HoldsTerminal says whether pid, which the caller saw suspended, still has its
// terminal. Then no shell reads what is typed there, and fg does not help.
func HoldsTerminal(pid uint64) bool {
	if pid > math.MaxInt32 {
		return false
	}
	held, _ := sys.HoldsTerminal(int(pid))
	return held
}

// SuspendedInShell proves that expected is suspended and that another program,
// its shell, has the terminal: only fg typed there lets it go on in its place.
func (o Observer) SuspendedInShell(ctx context.Context, expected Incarnation) bool {
	seen, err := Observer{Process: o.Process}.Observe(ctx, expected.PID)
	if err != nil || seen.State != Suspended || !expected.Valid() || !seen.Incarnation.Same(expected) {
		return false
	}
	held, known := sys.HoldsTerminal(expected.PID)
	return known && !held
}

type State uint8

const (
	Unknown State = iota
	Alive
	Suspended
	Gone
	UnreapedZombie
)

type Observation struct {
	State       State
	Incarnation Incarnation
}

// Match classifies the recorded incarnation. Reuse proves it gone, while an
// unobserved or suspended match grants no authority to act.
func (o Observation) Match(expected Incarnation) State {
	if !expected.Valid() {
		return Unknown
	}
	switch o.State {
	case Alive, Suspended:
		if o.Incarnation.PID != expected.PID || !o.Incarnation.Valid() {
			return Unknown
		}
		if !o.Incarnation.Same(expected) {
			return Gone
		}
		if o.State == Alive {
			return Alive
		}
	case Gone:
		return Gone
	}
	return Unknown
}

type Observer struct {
	Process ports.Process
	// AcceptSuspended reads a suspended process as alive, for a stop: its
	// identity is as certain, and a stop has to end it too.
	AcceptSuspended bool
	// ReportCallerProbeFailure distinguishes an ancestry command failure or a
	// known non-live caller from missing evidence.
	ReportCallerProbeFailure bool
	// RequireLiveCaller also reports inconclusive main-process evidence.
	RequireLiveCaller bool
	// CheckAwaitingCodexRuntime fences the caller against the recorded
	// runtime before probing the launcher for full Codex Digest.
	CheckAwaitingCodexRuntime bool
}

const probeLimit = 512

type nativeProcessReader interface {
	NativeProcessStarts(ctx context.Context, pids []int) ([]sys.ProcessStart, bool)
}

// nativeTextReader is native CommandRunner::process_name and process_argv
// (process.rs, whose defaults return None and keep the ps read). A runner
// without it, such as a scripted test runner, keeps ps; the production
// process.Runner always implements it (#7366, #7368).
type nativeTextReader interface {
	NativeProcessName(ctx context.Context, pid int) (string, sys.ArgsStatus)
	NativeProcessArgv(ctx context.Context, pid int) ([]string, sys.ArgsStatus)
}

func (o Observer) nativeStarts(ctx context.Context, pids []int, owned bool) ([]Observation, bool) {
	reader, ok := o.Process.(nativeProcessReader)
	if !ok {
		return nil, false
	}
	starts, ok := reader.NativeProcessStarts(ctx, pids)
	if !ok || len(starts) != len(pids) || ctx.Err() != nil {
		return nil, false
	}
	result := make([]Observation, len(pids))
	for i, start := range starts {
		result[i] = nativeProcessObservation(pids[i], start, owned)
	}
	return result, true
}

func nativeProcessObservation(pid int, start sys.ProcessStart, owned bool) Observation {
	if start.State == 'X' || start.State == 'x' {
		return Observation{State: Gone}
	}
	if start.Seconds > math.MaxInt64 {
		return Observation{}
	}
	date := time.Unix(int64(start.Seconds), 0).UTC()
	if date.Year() < 1000 || date.Year() > 9999 {
		return Observation{}
	}
	observed := processObservation(pid, date.Format("Mon Jan 2 15:04:05 2006"), string(start.State), owned)
	if observed.Incarnation.PID != 0 {
		observed.Incarnation.ticks = start.Ticks
	}
	return observed
}

// Observe prefers a native start-time read and falls back to bounded ps.
// Both produce the same second-resolution UTC token.
func (o Observer) Observe(ctx context.Context, pid int) (Observation, error) {
	observed, err := o.observe(ctx, pid, false)
	if o.AcceptSuspended && observed.State == Suspended {
		observed.State = Alive
	}
	return observed, err
}

// ObserveOwnedChild samples the exact process returned by starting an
// interactive command. The caller must retain ownership and defer Wait until
// after this observation. Only the unreaped child can supply exit evidence.
func (o Observer) ObserveOwnedChild(ctx context.Context, child *os.Process) (Observation, error) {
	if child == nil {
		return Observation{}, nil
	}
	return o.observe(ctx, child.Pid, true)
}

func (o Observer) observe(ctx context.Context, pid int, owned bool) (Observation, error) {
	if !validPID(pid) {
		return Observation{}, nil
	}
	if starts, ok := o.nativeStarts(ctx, []int{pid}, owned); ok {
		return starts[0], nil
	}
	got, err := o.queryPS(ctx, probeLimit, "-p", strconv.Itoa(pid), "-o", "lstart=", "-o", "stat=")
	if err != nil {
		return Observation{}, fmt.Errorf("observe process %d: %w", pid, err)
	}
	if got.ExitCode != 0 {
		if sys.ProcessGone(pid) {
			return Observation{State: Gone}, nil
		}
		return Observation{}, nil
	}
	return parse(pid, got.Stdout, owned), nil
}

func (o Observer) queryPS(ctx context.Context, limit int, args ...string) (ports.Bounded, error) {
	if o.Process == nil {
		return ports.Bounded{}, errors.New("process observer requires a process runner")
	}
	// Native process/ps.rs query_ps runs within the caller's deadline (a
	// provider callback's work deadline) with no shorter cap; an unbounded
	// caller keeps the one-second bound.
	if _, bounded := ctx.Deadline(); !bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Second)
		defer cancel()
	}
	deadline, _ := ctx.Deadline()
	spec := ports.ProcessSpec{
		Path: "/bin/ps", Args: args,
		Env: []string{"LC_ALL=C", "TZ=UTC"}, Timeout: max(time.Until(deadline), time.Millisecond), MaxOut: limit,
	}
	got, err := o.Process.Run(ctx, spec)
	if errors.Is(err, os.ErrNotExist) && ctx.Err() == nil {
		spec.Path = "/usr/bin/ps"
		got, err = o.Process.Run(ctx, spec)
	}
	if err != nil {
		return ports.Bounded{}, err
	}
	if err := ctx.Err(); err != nil {
		return ports.Bounded{}, err
	}
	if got.Truncated || len(got.Stdout) > limit {
		return ports.Bounded{}, errors.New("process observation exceeded its output limit")
	}
	return got, nil
}

func validPID(pid int) bool {
	return pid > 0 && pid <= math.MaxInt32
}

func parse(pid int, output []byte, owned bool) Observation {
	if !validPID(pid) || len(output) > probeLimit || !utf8.Valid(output) {
		return Observation{}
	}
	fields := strings.Fields(string(output))
	if len(fields) != 6 || !validStart(fields[:5]) {
		return Observation{}
	}
	return processObservation(pid, strings.Join(fields[:5], " "), fields[5], owned)
}

func processObservation(pid int, stamp, state string, owned bool) Observation {
	if strings.ContainsRune("Xx", rune(state[0])) {
		return Observation{State: Gone}
	}
	var observed State
	switch {
	case state[0] == 'Z' || strings.ContainsRune(state[1:], 'E'):
		if owned {
			observed = UnreapedZombie
			break
		}
		return Observation{State: Gone}
	case strings.ContainsRune("Tt", rune(state[0])):
		observed = Suspended
	case strings.ContainsRune("RSIDU", rune(state[0])):
		observed = Alive
	default:
		return Observation{}
	}
	return Observation{State: observed, Incarnation: Incarnation{PID: pid, Start: "ps-v1:" + stamp}}
}

// StartedAt is the time in a process's start token, to the second.
func StartedAt(start string) (time.Time, bool) {
	stamp, found := strings.CutPrefix(start, "ps-v1:")
	at, err := time.Parse("Mon Jan 2 15:04:05 2006", stamp)
	return at, found && err == nil
}

func validStart(fields []string) bool {
	if len(fields) != 5 || len(fields[3]) != 8 || len(fields[4]) != 4 {
		return false
	}
	_, err := time.Parse("Mon Jan 2 15:04:05 2006", strings.Join(fields, " "))
	return err == nil
}
