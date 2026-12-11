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
