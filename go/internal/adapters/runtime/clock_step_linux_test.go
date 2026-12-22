package runtime

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const (
	stepChild  = 1000
	stepParent = 900
	stepBoot   = 1_700_000_000
)

// steppedProc answers link reads through the real Linux reader on a private
// procfs. Its wall clock steps once, and row may change, just before read at.
type steppedProc struct {
	t     *testing.T
	root  string
	at    int
	step  int64
	row   func()
	reads int
}

func newSteppedProc(t *testing.T, at int, step int64) *steppedProc {
	p := &steppedProc{t: t, root: t.TempDir(), at: at, step: step}
	p.boot(stepBoot)
	p.process(stepChild, stepParent, 'S', 5000)
	p.process(stepParent, 1, 'S', 4990)
	return p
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

func (p *steppedProc) boot(seconds int64) { p.write("stat", fmt.Sprintf("btime %d\n", seconds)) }

func (p *steppedProc) process(pid, parent int, state byte, ticks uint64) {
	p.write(filepath.Join(strconv.Itoa(pid), "stat"),
		fmt.Sprintf("%d (agent) %c %d%s %d 0\n", pid, state, parent, strings.Repeat(" 0", 17), ticks))
}

func (p *steppedProc) Run(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
	p.t.Fatal("available native evidence must not launch ps")
	return ports.Bounded{}, nil
}

func (p *steppedProc) NativeProcessStarts(ctx context.Context, pids []int) ([]sys.ProcessStart, bool) {
	p.reads++
	if p.reads == p.at {
		p.boot(stepBoot + p.step)
		if p.row != nil {
			p.row()
		}
	}
	return sys.ReadProcessStartsFrom(ctx, p.root, pids)
}

func (p *steppedProc) NativeProcessName(context.Context, int) (string, sys.ArgsStatus) {
	return "agent", sys.ArgsRead
}

func (p *steppedProc) NativeProcessArgv(context.Context, int) ([]string, sys.ArgsStatus) {
	return []string{"agent"}, sys.ArgsRead
}

// Every comparison of two link reads accepts unchanged processes when the wall
// clock steps before any one of the reads.
func TestLinkReadsAgreeAcrossAClockStep(t *testing.T) {
	independent := CodexDigestHostEvidence{Kind: CodexDigestHostIndependent, PID: stepChild}
	for _, check := range []struct {
		name  string
		reads int
		run   func(context.Context, Observer) error
	}{
		{"verified walk", 4, func(ctx context.Context, o Observer) error {
			chain, err := o.CallerAncestry(ctx, stepChild)
			if err == nil && !slices.Equal(chain, []int{stepChild, stepParent, 1}) {
				return fmt.Errorf("chain = %v", chain)
			}
			return err
		}},
		{"named walk", 4, func(ctx context.Context, o Observer) error {
			table, err := o.ReadCallerProcessTable(ctx)
			if err != nil {
				return err
			}
			names, err := table.Commands(stepChild)
			if err == nil && !slices.Equal(names, []string{"agent", "agent"}) {
				return fmt.Errorf("names = %v", names)
			}
			return err
		}},
		{"pinned chain", 2, func(ctx context.Context, o Observer) error {
			chain, err := o.PinnedCallerAncestry(ctx, stepChild)
			if err == nil && len(chain) != 2 {
				return fmt.Errorf("chain = %v", chain)
			}
			return err
		}},
		{"process text", 2, func(ctx context.Context, o Observer) error {
			_, err := o.processText(ctx, stepChild, psComm, probeLimit)
			return err
		}},
		{"Codex worker host", 2, func(ctx context.Context, o Observer) error {
			var host CodexDigestWorkerHost
			attribute := func() (CodexDigestHostEvidence, error) { return independent, nil }
			if _, err := host.observe(ctx, o, attribute); err != nil {
				return err
			}
			_, err := host.observe(ctx, o, attribute)
			return err
		}},
	} {
		for _, step := range []int64{3600, -3600} {
			for at := 2; at <= check.reads; at++ {
				t.Run(fmt.Sprintf("%s/%+ds before read %d", check.name, step, at), func(t *testing.T) {
					proc := newSteppedProc(t, at, step)
					if err := check.run(soonContext(t), Observer{Process: proc}); err != nil {
						t.Fatal(err)
					}
					if proc.reads != check.reads {
						t.Fatalf("link reads = %d, want %d and no retry", proc.reads, check.reads)
					}
				})
			}
		}
	}
}

// A clock step never hides a changed link. Read 3 is the walk's second read of
// the child; the steps of -1 s and +1 s cancel a start one second away at the
// usual 100 ticks per second, so the rebuilt wall-clock starts look right.
func TestClockStepNeverHidesAChangedLink(t *testing.T) {
	for _, tc := range []struct {
		name   string
		step   int64
		change func(*steppedProc)
	}{
		{"reused pid with the same wall-clock start", -1, func(p *steppedProc) { p.process(stepChild, stepParent, 'S', 5100) }},
		{"reused pid with an earlier start", 1, func(p *steppedProc) { p.process(stepChild, stepParent, 'S', 4900) }},
		{"changed parent", 3600, func(p *steppedProc) { p.process(stepChild, 1, 'S', 5000) }},
		{"stopped", -3600, func(p *steppedProc) { p.process(stepChild, stepParent, 'T', 5000) }},
		{"zombie", 3600, func(p *steppedProc) { p.process(stepChild, stepParent, 'Z', 5000) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proc := newSteppedProc(t, 3, tc.step)
			proc.row = func() { tc.change(proc) }
			chain, err := (Observer{Process: proc}).CallerAncestry(soonContext(t), stepChild)
			if err == nil || proc.reads != 3 {
				t.Fatalf("chain = %v, %v after %d reads", chain, err, proc.reads)
			}
		})
	}
	// The parent started one second after its child; the clock steps back an
	// hour between their reads.
	for name, walk := range map[string]func(Observer) error{
		"verified walk": func(o Observer) error { _, err := o.CallerAncestry(soonContext(t), stepChild); return err },
		"pinned chain":  func(o Observer) error { _, err := o.PinnedCallerAncestry(soonContext(t), stepChild); return err },
	} {
		t.Run("younger parent/"+name, func(t *testing.T) {
			proc := newSteppedProc(t, 2, -3600)
			proc.process(stepParent, 1, 'S', 5100)
			if err := walk(Observer{Process: proc}); err == nil || proc.reads != 2 {
				t.Fatalf("a parent younger than its child was accepted: %v after %d reads", err, proc.reads)
			}
		})
	}
}
