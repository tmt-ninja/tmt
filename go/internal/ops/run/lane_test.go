package run

import (
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ops"
)

func TestTheLaneAnswersEveryJobAndJoinsOnClose(t *testing.T) {
	fakeTMT(t, "exit 0")
	core, err := ops.DiscoverCore()
	if err != nil {
		t.Fatal(err)
	}
	lane := StartLane(core)
	lane.Submit(ops.LaneJob{}, ops.LaneJob{})
	lane.Submit(ops.LaneJob{})
	for range 3 {
		select {
		case <-lane.Events():
		case <-time.After(10 * time.Second):
			t.Fatal("the lane answers each job")
		}
	}
	lane.Submit(ops.LaneJob{})
	lane.Close()
}

// A member's stop may take many seconds; the board's other work goes on.
func TestAJobAsideHoldsNoOtherJobBack(t *testing.T) {
	fakeTMT(t, "exit 0")
	core, err := ops.DiscoverCore()
	if err != nil {
		t.Fatal(err)
	}
	lane := StartLane(core)
	release := make(chan struct{})
	event := func(what string) {
		t.Helper()
		select {
		case <-lane.Events():
		case <-time.After(10 * time.Second):
			t.Fatal(what)
		}
	}
	lane.Submit(ops.AsideJob(func(*ops.Core) ops.BoardEvent { <-release; return ops.BoardEvent{} }), ops.LaneJob{})
	event("a job waited for the one aside")
	if lane.idle() {
		t.Fatal("the lane is idle while a job runs aside")
	}
	close(release)
	event("the job aside has no answer")
	lane.Submit(ops.AsideJob(func(*ops.Core) ops.BoardEvent { return ops.BoardEvent{} }))
	lane.Close()
}
