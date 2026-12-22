package runtime

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const bootSeconds = 1_700_000_000

type procStat struct {
	parent int
	state  byte
	ticks  uint64
}

// steppedProc is controlled proc data under the real Linux reader. Before
// each read it writes the btime that boot gives for that read, as a stepped
// wall clock does, and it can replace a process from its second read.
type steppedProc struct {
	t     *testing.T
	root  string
	boot  func(read int) uint64
	tree  map[int]procStat
	later map[int]procStat
	seen  map[int]int
	reads int
}

func newSteppedProc(t *testing.T, boot func(int) uint64, tree map[int]procStat) *steppedProc {
	return &steppedProc{t: t, root: t.TempDir(), boot: boot, tree: tree, later: map[int]procStat{}, seen: map[int]int{}}
}

func (p *steppedProc) write(name, text string) {
	p.t.Helper()
	path := filepath.Join(p.root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		p.t.Fatal(err)
	}
}

func (p *steppedProc) NativeProcessStarts(ctx context.Context, pids []int) ([]sys.ProcessStart, bool) {
	p.write("stat", fmt.Sprintf("btime %d\n", p.boot(p.reads)))
	p.reads++
	for _, pid := range pids {
		stat := p.tree[pid]
		if next, ok := p.later[pid]; ok && p.seen[pid] > 0 {
			stat = next
		}
		p.seen[pid]++
		p.write(filepath.Join(strconv.Itoa(pid), "stat"), fmt.Sprintf("%d (sh) %c %d %s%d 0\n",
			pid, stat.state, stat.parent, "0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 ", stat.ticks))
	}
	return sys.ReadProcessStartsAt(ctx, p.root, pids)
}

func (p *steppedProc) NativeProcessName(context.Context, int) (string, sys.ArgsStatus) {
	return "sh", sys.ArgsRead
}

func (p *steppedProc) NativeProcessArgv(context.Context, int) ([]string, sys.ArgsStatus) {
	return []string{"sh"}, sys.ArgsRead
}

func (p *steppedProc) Run(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
	p.t.Fatal("native evidence must not launch ps")
	return ports.Bounded{}, nil
}

// clockSteps move btime between every two reads.
var clockSteps = map[string]func(int) uint64{
	"forwards":  func(read int) uint64 { return bootSeconds + uint64(read)*3600 },
	"backwards": func(read int) uint64 { return bootSeconds - uint64(read)*3600 },
}

func steadyClock(int) uint64 { return bootSeconds }

func procChain() map[int]procStat {
	return map[int]procStat{1000: {900, 'S', 300_000}, 900: {700, 'S', 200_000}, 700: {1, 'S', 100_000}}
}

// clockRate is the reader's ticks per second, taken from its own answer.
func clockRate(t *testing.T) uint64 {
	t.Helper()
	const ticks = 1_000_000
	proc := newSteppedProc(t, steadyClock, map[int]procStat{900: {1, 'S', ticks}})
	starts, ok := proc.NativeProcessStarts(t.Context(), []int{900})
	if !ok || len(starts) != 1 || starts[0].Seconds <= bootSeconds {
		t.Fatalf("clock rate read = %+v, %v", starts, ok)
	}
	return ticks / (starts[0].Seconds - bootSeconds)
}

func TestOneLiveProcessComparesEqualAcrossAClockStep(t *testing.T) {
	for name, boot := range clockSteps {
		t.Run(name, func(t *testing.T) {
			observer := func() Observer { return Observer{Process: newSteppedProc(t, boot, procChain())} }
			ctx := soonContext(t)

			chain, err := observer().CallerAncestry(ctx, 1000)
			if err != nil || !slices.Equal(chain, []int{1000, 900, 700, 1}) {
				t.Fatalf("unnamed chain = %v, %v", chain, err)
			}
			table, err := observer().ReadCallerProcessTable(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if named, err := table.Ancestry(1000); err != nil || len(named) != 4 {
				t.Fatalf("named chain = %v, %v", named, err)
			}
			pinned, err := observer().PinnedCallerAncestry(ctx, 1000)
			if err != nil || len(pinned) != 3 {
				t.Fatalf("pinned chain = %v, %v", pinned, err)
			}
			if text, err := observer().processText(ctx, 900, psComm, 64); err != nil || text != "sh" {
				t.Fatalf("process text = %q, %v", text, err)
			}
			host := CodexDigestWorkerHost{}
			worker := observer()
			attribute := func() (CodexDigestHostEvidence, error) {
				return CodexDigestHostEvidence{Kind: CodexDigestHostIndependent, PID: 900}, nil
			}
			for range 2 {
				if _, err := host.observe(ctx, worker, attribute); err != nil {
					t.Fatalf("worker host = %v", err)
				}
			}

			same := observer()
			first, err := same.Observe(ctx, 900)
			if err != nil {
				t.Fatal(err)
			}
			second, err := same.Observe(ctx, 900)
			if err != nil || second.Match(first.Incarnation) != Alive || !second.Incarnation.Same(first.Incarnation) {
				t.Fatalf("second read = %+v, %v, want %+v", second, err, first)
			}
			// The printed token keeps its wall-clock meaning, and a recorded
			// one, which has no ticks, still reads as another process.
			recorded := Incarnation{PID: 900, Start: first.Incarnation.Start}
			if second.Incarnation.Start == recorded.Start || second.Match(recorded) != Gone {
				t.Fatalf("recorded token = %+v against %+v", recorded, second)
			}
		})
	}
}

func TestAClockStepDoesNotLoosenTheLinkChecks(t *testing.T) {
	hz := clockRate(t)
	for name, change := range map[string]procStat{
		"changed parent": {500, 'S', 200_000},
		"changed state":  {700, 'T', 200_000},
		"zombie":         {700, 'Z', 200_000},
		"reused pid":     {700, 'S', 200_001},
		// One second of ticks later, read after the clock stepped one second
		// back: the wall-clock start is the one first read.
		"reused pid with an equal wall-clock start": {700, 'S', 200_000 + hz},
	} {
		t.Run(name, func(t *testing.T) {
			// Reads 0 to 2 walk the chain; the later reads verify it.
			boot := func(read int) uint64 {
				if read < 3 {
					return bootSeconds
				}
				return bootSeconds - 1
			}
			proc := newSteppedProc(t, boot, procChain())
			proc.later[900] = change
			if chain, err := (Observer{Process: proc}).CallerAncestry(soonContext(t), 1000); err == nil {
				t.Fatalf("changed link accepted: %v", chain)
			}
			same := newSteppedProc(t, func(read int) uint64 { return bootSeconds - uint64(read) }, procChain())
			same.later[900] = change
			observer := Observer{Process: same}
			first, err := observer.Observe(soonContext(t), 900)
			if err != nil {
				t.Fatal(err)
			}
			second, err := observer.Observe(soonContext(t), 900)
			if err != nil || change.ticks != 200_000 && second.Match(first.Incarnation) != Gone {
				t.Fatalf("reused pid = %+v, %v after %+v", second, err, first)
			}
		})
	}
}

func TestParentOrderDoesNotDependOnTheWallClock(t *testing.T) {
	// The parent's ticks are later than its child's, and the clock steps back
	// an hour before the parent is read, so its wall-clock start is earlier.
	tree := map[int]procStat{1000: {900, 'S', 300_000}, 900: {1, 'S', 300_001}}
	observer := func() Observer {
		return Observer{Process: newSteppedProc(t, clockSteps["backwards"], tree)}
	}
	if chain, err := observer().CallerAncestry(soonContext(t), 1000); err == nil {
		t.Fatalf("younger parent accepted: %v", chain)
	}
	if chain, err := observer().PinnedCallerAncestry(soonContext(t), 1000); err == nil && len(chain) != 1 {
		t.Fatalf("younger parent pinned: %v", chain)
	}
	steady := Observer{Process: newSteppedProc(t, steadyClock, procChain())}
	if chain, err := steady.CallerAncestry(soonContext(t), 1000); err != nil || len(chain) != 4 {
		t.Fatalf("steady chain = %v, %v", chain, err)
	}
}
