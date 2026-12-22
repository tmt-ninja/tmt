package workspace

import (
	"context"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/procfixture"
)

// The clock steps after the child's read and before its parent's.
func TestCaptureAncestryOrderIgnoresAClockStep(t *testing.T) {
	for _, tc := range []struct {
		name        string
		parentTicks uint64
		step        int64
		contained   bool
	}{
		{"forwards", 5_000, 5, true},
		{"backwards", 5_000, -5, true},
		{"a reused parent hidden by a backward step", 5_100, -5, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proc := procfixture.New(t)
			proc.Process(200, 100, 'S', 5_001)
			proc.Process(100, 1, 'S', tc.parentTicks)
			ancestry := newCaptureAncestry(func(ctx context.Context, pid int) (sys.ProcessStart, bool) {
				if pid == 100 {
					proc.StepClock(tc.step)
				}
				return nativeProcessLink(ctx, pid, func(ctx context.Context, pids []int) ([]sys.ProcessStart, bool) {
					return sys.ReadProcessStartsFrom(ctx, proc.Root, pids)
				})
			})
			if got := ancestry.contains(t.Context(), 200, 100); got != tc.contained {
				t.Fatalf("contained = %v, want %v", got, tc.contained)
			}
		})
	}
}
