//go:build darwin || linux

package runtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

type procEntry struct {
	parent int
	state  byte
	ticks  uint64
}

// steppingProc serves the real Linux start reader from controlled proc data,
// at 100 ticks a second, and moves the boot time by step before every read, as
// a wall-clock step does.
type steppingProc struct {
	t     *testing.T
	root  string
	boot  int64
	step  int64
	tree  map[int]procEntry
	reads map[int]int
	// change edits a pid's entry, and may move boot, before its nth read.
	change func(p *steppingProc, pid, read int)
}

func newSteppingProc(t *testing.T, step int64) *steppingProc {
	return &steppingProc{t: t, root: t.TempDir(), boot: 1_700_000_000, step: step, reads: map[int]int{},
		tree: map[int]procEntry{1000: {900, 'S', 4000}, 900: {700, 'S', 3000}, 700: {1, 'S', 2000}}}
}

func (p *steppingProc) write(name, body string) {
	p.t.Helper()
	path := filepath.Join(p.root, name)
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(body), 0o600)); err != nil {
		p.t.Fatal(err)
	}
}

func (p *steppingProc) NativeProcessStarts(ctx context.Context, pids []int) ([]sys.ProcessStart, bool) {
	p.boot += p.step
	for _, pid := range pids {
		p.reads[pid]++
		if p.change != nil {
			p.change(p, pid, p.reads[pid])
		}
		entry := p.tree[pid]
		p.write(strconv.Itoa(pid)+"/stat", fmt.Sprintf("%d (p) %c %d 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 %d 0\n",
			pid, entry.state, entry.parent, entry.ticks))
	}
	p.write("stat", fmt.Sprintf("btime %d\n", p.boot))
	return sys.ReadProcStarts(ctx, p.root, 100, pids)
}

func (p *steppingProc) NativeProcessName(context.Context, int) (string, sys.ArgsStatus) {
	return "p", sys.ArgsRead
}

func (p *steppingProc) NativeProcessArgv(context.Context, int) ([]string, sys.ArgsStatus) {
	return []string{"p"}, sys.ArgsRead
}

func (p *steppingProc) Run(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
	p.t.Error("available native evidence must not launch ps")
	return ports.Bounded{}, errors.New("no ps")
}

var clockSteps = map[string]int64{"forwards": 3600, "backwards": -3600}

func TestAWallClockStepKeepsOneLinuxProcess(t *testing.T) {
	for name, step := range clockSteps {
		t.Run(name, func(t *testing.T) {
			ctx := soonContext(t)
			observer := Observer{Process: newSteppingProc(t, step)}

			if chain, err := observer.CallerAncestry(ctx, 1000); err != nil || !slices.Equal(chain, []int{1000, 900, 700, 1}) {
				t.Fatalf("verified walk = %v, %v", chain, err)
			}
			if text, err := observer.processText(ctx, 900, psComm, 64); err != nil || text != "p" {
				t.Fatalf("name between two link reads = %q, %v", text, err)
			}
			worker := &CodexDigestWorkerHost{}
			attribute := func() (CodexDigestHostEvidence, error) {
				return CodexDigestHostEvidence{Kind: CodexDigestHostIndependent, PID: 900}, nil
			}
			for range 2 {
				if host, err := worker.observe(ctx, observer, attribute); err != nil || host.PID != 900 {
					t.Fatalf("retained host = %+v, %v", host, err)
				}
			}

			pinned, err := observer.PinnedCallerAncestry(ctx, 1000)
			if err != nil || len(pinned) != 3 {
				t.Fatalf("pinned chain = %+v, %v", pinned, err)
			}
			again, err := observer.ObserveStarts(ctx, []int{1000, 900, 700})
			if err != nil {
				t.Fatal(err)
			}
			for _, link := range pinned {
				if !again[link.PID].Same(link) || again[link.PID].Start == link.Start {
					t.Fatalf("re-read of %+v = %+v, want the same process under a moved token", link, again[link.PID])
				}
			}

			// The token keeps its wall-clock meaning, so a value recorded before
			// the step no longer matches. This limit is documented, not hidden.
			first, err := observer.Observe(ctx, 900)
			if err != nil {
				t.Fatal(err)
			}
			recorded := Incarnation{PID: 900, Start: first.Incarnation.Start}
			later, err := observer.Observe(ctx, 900)
			if err != nil || later.Match(first.Incarnation) != Alive || later.Match(recorded) != Gone {
				t.Fatalf("later %+v: match of the read = %d, of the record = %d, %v",
					later, later.Match(first.Incarnation), later.Match(recorded), err)
			}
		})
	}
}

func TestAWallClockStepAdmitsNoChangedLinuxLink(t *testing.T) {
	second := func(edit func(*procEntry)) func(*steppingProc, int, int) {
		return func(p *steppingProc, pid, read int) {
			if pid == 900 && read == 2 {
				entry := p.tree[pid]
				edit(&entry)
				p.tree[pid] = entry
			}
		}
	}
	for name, change := range map[string]func(*steppingProc, int, int){
		"changed parent": second(func(e *procEntry) { e.parent = 1 }),
		"changed state":  second(func(e *procEntry) { e.state = 'T' }),
		"reused pid":     second(func(e *procEntry) { e.ticks += 100 }),
		// The new process's wall-clock start equals the old one's, because
		// the clock stepped back by exactly their age difference.
		"reused pid the token cannot tell apart": func(p *steppingProc, pid, read int) {
			switch {
			case pid == 900 && read == 2:
				p.tree[pid] = procEntry{700, 'S', 3100}
				p.boot--
			case pid == 700 && read == 2:
				p.boot++
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			proc := newSteppingProc(t, 0)
			proc.change = change
			if chain, err := (Observer{Process: proc}).CallerAncestry(soonContext(t), 1000); err == nil {
				t.Fatalf("admitted %v", chain)
			}
		})
	}
}

func TestParentStartOrderIgnoresTheWallClock(t *testing.T) {
	for name, step := range clockSteps {
		t.Run(name, func(t *testing.T) {
			ctx := soonContext(t)
			proc := newSteppingProc(t, step)
			// The parent started 10 s after its child: its pid was reused.
			proc.tree[900] = procEntry{700, 'S', 5000}
			observer := Observer{Process: proc}
			if chain, err := observer.CallerAncestry(ctx, 1000); err == nil {
				t.Fatalf("verified walk admitted %v", chain)
			}
			if pinned, err := observer.PinnedCallerAncestry(ctx, 1000); err == nil {
				t.Fatalf("pinned chain admitted %+v", pinned)
			}
		})
	}
}
