package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// The capture walk reads each link once, so a step between a child's read and
// its parent's must not decide which of the two is younger.
func TestCaptureStartOrderIgnoresTheWallClock(t *testing.T) {
	for _, tc := range []struct {
		name        string
		step        int64
		parentTicks uint64
		want        bool
	}{
		{"older parent, clock forwards", 3600, 3000, true},
		{"older parent, clock backwards", -3600, 3000, true},
		{"reused parent, clock forwards", 3600, 5000, false},
		{"reused parent, clock backwards", -3600, 5000, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, boot := t.TempDir(), int64(1_700_000_000)
			write := func(name, body string) {
				path := filepath.Join(root, name)
				if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(body), 0o600)); err != nil {
					t.Fatal(err)
				}
			}
			stat := func(pid, parent int, ticks uint64) {
				write(fmt.Sprintf("%d/stat", pid), fmt.Sprintf("%d (p) S %d 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 %d 0\n", pid, parent, ticks))
			}
			stat(30, 20, 4000)
			stat(20, 1, tc.parentTicks)
			ancestry := newCaptureAncestry(func(ctx context.Context, pid int) (processLink, bool) {
				boot += tc.step
				write("stat", fmt.Sprintf("btime %d\n", boot))
				return processLinkFrom(ctx, func(ctx context.Context, pids []int) ([]sys.ProcessStart, bool) {
					return sys.ReadProcStarts(ctx, root, 100, pids)
				}, pid)
			})
			if got := ancestry.contains(t.Context(), 30, 20); got != tc.want {
				t.Fatalf("contains = %v, want %v", got, tc.want)
			}
		})
	}
}
