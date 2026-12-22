package verifiedstop

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/procfixture"
)

// steppedProcess reads controlled proc records and runs change once, before
// read number changeAt.
type steppedProcess struct {
	t        *testing.T
	proc     *procfixture.Proc
	reads    int
	changeAt int
	change   func()
}

func (p *steppedProcess) Run(ctx context.Context, _ ports.ProcessSpec) (ports.Bounded, error) {
	if ctx.Err() == nil {
		p.t.Error("available native evidence must not launch ps")
	}
	return ports.Bounded{}, errors.New("no ps")
}

func (p *steppedProcess) NativeProcessStarts(ctx context.Context, pids []int) ([]sys.ProcessStart, bool) {
	p.reads++
	if p.reads == p.changeAt {
		p.change()
	}
	return sys.ReadProcessStartsFrom(ctx, p.proc.Root, pids)
}

// A live process is never reported as exited because the clock stepped after
// the wait had matched it, and a pid reused behind a step is.
func TestWaitExitKeepsALiveProcessAcrossAClockStep(t *testing.T) {
	const pid = 300
	stored := runtime.Incarnation{PID: pid, Start: "ps-v1:Tue Nov 14 22:13:22 2023"}
	for _, step := range []int64{5, -5} {
		proc := procfixture.New(t)
		proc.Process(pid, 1, 'S', 200)
		reader := &steppedProcess{t: t, proc: proc, changeAt: 2, change: func() { proc.StepClock(step) }}
		stopper := Stopper{Observer: runtime.Observer{Process: reader}}
		if err := stopper.WaitExit(t.Context(), stored, 200*time.Millisecond); !errors.Is(err, ErrTimedOut) || reader.reads < 2 {
			t.Fatalf("live process after a %d s step = %v in %d reads", step, err, reader.reads)
		}
		reader.reads, reader.change = 0, func() { proc.Process(pid, 1, 'S', 500); proc.StepClock(-3) }
		proc.StepClock(-step)
		if err := stopper.WaitExit(t.Context(), stored, 5*time.Second); err != nil || reader.reads != 2 {
			t.Fatalf("reused pid behind a step = %v in %d reads", err, reader.reads)
		}
	}
}
