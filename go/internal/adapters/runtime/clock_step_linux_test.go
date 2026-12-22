package runtime

import (
	"context"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/procfixture"
)

// steppedRunner answers link reads from the real Linux reader over controlled
// proc records and runs change once, just before read number changeAt.
type steppedRunner struct {
	t        *testing.T
	proc     *procfixture.Proc
	reads    int
	changeAt int
	change   func(*procfixture.Proc)
}

func (r *steppedRunner) Run(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
	r.t.Fatal("available native evidence must not launch ps")
	return ports.Bounded{}, nil
}

func (r *steppedRunner) NativeProcessStarts(ctx context.Context, pids []int) ([]sys.ProcessStart, bool) {
	r.reads++
	if r.reads == r.changeAt {
		r.change(r.proc)
	}
	return sys.ReadProcessStartsFrom(ctx, r.proc.Root, pids)
}

func (r *steppedRunner) NativeProcessName(context.Context, int) (string, sys.ArgsStatus) {
	return "codex", sys.ArgsRead
}

func (r *steppedRunner) NativeProcessArgv(context.Context, int) ([]string, sys.ArgsStatus) {
	return []string{"codex", "exec"}, sys.ArgsRead
}

// The chain is 300, 200, 100, one tick apart, under PID 1.
func newSteppedRunner(t *testing.T, changeAt int, change func(*procfixture.Proc)) *steppedRunner {
	proc := procfixture.New(t)
	proc.Process(100, 1, 'S', 50_000)
	proc.Process(200, 100, 'S', 50_001)
	proc.Process(300, 200, 'S', 50_002)
	return &steppedRunner{t: t, proc: proc, changeAt: changeAt, change: change}
}

var steppedChecks = []struct {
	name  string
	reads int
	prove func(context.Context, Observer) bool
}{
	{"unnamed walk", 6, func(ctx context.Context, o Observer) bool {
		chain, err := o.CallerAncestry(ctx, 300)
		return err == nil && slices.Equal(chain, []int{300, 200, 100, 1})
	}},
	{"named walk", 6, func(ctx context.Context, o Observer) bool {
		table, err := o.ReadCallerProcessTable(ctx)
		if err != nil {
			return false
		}
		names, err := table.Commands(300)
		return err == nil && slices.Equal(names, []string{"codex", "codex", "codex"})
	}},
	{"pinned chain", 3, func(ctx context.Context, o Observer) bool {
		chain, err := o.PinnedCallerAncestry(ctx, 300)
		return err == nil && len(chain) == 3
	}},
	{"process text", 2, func(ctx context.Context, o Observer) bool {
		text, err := o.processText(ctx, 300, psArgs, 1024)
		return err == nil && text == "codex exec"
	}},
	{"Codex worker host", 2, func(ctx context.Context, o Observer) bool {
		var host CodexDigestWorkerHost
		want := CodexDigestHostEvidence{Kind: CodexDigestHostIndependent, PID: 300}
		for range 2 {
			got, err := host.observe(ctx, o, func() (CodexDigestHostEvidence, error) { return want, nil })
			if err != nil || got != want {
				return false
			}
		}
		return true
	}},
	{"observed incarnation", 2, func(ctx context.Context, o Observer) bool {
		first, err := o.Observe(ctx, 300)
		if err != nil || first.State != Alive {
			return false
		}
		again, err := o.Observe(ctx, 300)
		return err == nil && again.Match(first.Incarnation) == Alive
	}},
	{"observed batch", 2, func(ctx context.Context, o Observer) bool {
		first, err := o.ObserveStarts(ctx, []int{300, 200})
		if err != nil || len(first) != 2 {
			return false
		}
		again, err := o.ObserveStarts(ctx, []int{300, 200})
		return err == nil && again[300].Same(first[300]) && again[200].Same(first[200])
	}},
}

func TestNativeProofsHoldWhenTheClockSteps(t *testing.T) {
	for _, check := range steppedChecks {
		for _, step := range []int64{0, 5, -5} {
			// The step comes before each read of the proof in turn.
			for at := 2; at <= check.reads; at++ {
				runner := newSteppedRunner(t, at, func(p *procfixture.Proc) { p.StepClock(step) })
				if !check.prove(soonContext(t), Observer{Process: runner}) {
					t.Errorf("%s: a %d s step before read %d refused unchanged processes", check.name, step, at)
				}
				if runner.reads != check.reads {
					t.Errorf("%s: %d reads, want %d with no retry", check.name, runner.reads, check.reads)
				}
			}
		}
	}
}

// A step of -3 s hides a start that is 300 ticks later (Linux reports 100 ticks
// a second) from every comparison of derived starts.
func TestNativeProofsRefuseAChangedProcessWhenTheClockSteps(t *testing.T) {
	for _, change := range []struct {
		name   string
		apply  func(*procfixture.Proc)
		checks []string
	}{
		{"reused pid", func(p *procfixture.Proc) { p.Process(300, 200, 'S', 50_302); p.StepClock(-3) },
			[]string{"unnamed walk", "named walk", "process text", "Codex worker host", "observed incarnation", "observed batch"}},
		{"reused pid, no step", func(p *procfixture.Proc) { p.Process(300, 200, 'S', 50_302) },
			[]string{"unnamed walk", "named walk", "process text", "Codex worker host", "observed incarnation", "observed batch"}},
		{"new parent", func(p *procfixture.Proc) { p.Process(300, 100, 'S', 50_002); p.StepClock(5) },
			[]string{"unnamed walk", "named walk", "process text"}},
		{"stopped", func(p *procfixture.Proc) { p.Process(300, 200, 'T', 50_002); p.StepClock(5) },
			[]string{"unnamed walk", "named walk", "process text", "Codex worker host", "observed incarnation"}},
	} {
		for _, check := range steppedChecks {
			if !slices.Contains(change.checks, check.name) {
				continue
			}
			runner := newSteppedRunner(t, 2, change.apply)
			if check.prove(soonContext(t), Observer{Process: runner}) {
				t.Errorf("%s: %s was accepted", check.name, change.name)
			}
		}
	}
	// A reused parent pid is younger than its child in ticks, whatever the
	// derived starts say after the clock went back.
	for _, check := range steppedChecks[:3] {
		runner := newSteppedRunner(t, 2, func(p *procfixture.Proc) { p.Process(200, 100, 'S', 50_102); p.StepClock(-3) })
		if check.prove(soonContext(t), Observer{Process: runner}) {
			t.Errorf("%s: a parent younger than its child was accepted", check.name)
		}
		if runner.reads != 2 {
			t.Errorf("%s: %d reads, want the refusal at the parent", check.name, runner.reads)
		}
	}
}

// A stored or sent value has only the token, whose format and meaning stay:
// after a step the live process no longer matches it.
func TestStoredIncarnationStillComparesByItsToken(t *testing.T) {
	proc := procfixture.New(t)
	proc.Process(300, 1, 'S', 200)
	observer := Observer{Process: &steppedRunner{t: t, proc: proc}}
	seen, err := observer.Observe(t.Context(), 300)
	if err != nil || seen.Incarnation.Start != "ps-v1:Tue Nov 14 22:13:22 2023" {
		t.Fatalf("token = %+v, %v", seen, err)
	}
	stored := Incarnation{PID: 300, Start: seen.Incarnation.Start}
	if got := seen.Match(stored); got != Alive {
		t.Fatalf("stored value without a step = %v", got)
	}
	proc.StepClock(1)
	seen, err = observer.Observe(t.Context(), 300)
	if err != nil || seen.Match(stored) != Gone {
		t.Fatalf("stored value after a step = %+v, %v", seen, err)
	}
}
