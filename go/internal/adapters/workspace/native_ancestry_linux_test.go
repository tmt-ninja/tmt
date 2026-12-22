package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// The capture reads each link once, so a clock step between two links must
// neither refuse an older parent nor admit a younger one.
func TestCaptureAncestryOrderIgnoresAClockStep(t *testing.T) {
	const child, parent, boot = 1000, 900, 1_700_000_000
	for _, tc := range []struct {
		name        string
		step        int64
		parentTicks uint64
		want        bool
	}{
		{"older parent, clock forwards", 3600, 4990, true},
		{"older parent, clock backwards", -3600, 4990, true},
		{"younger parent, clock forwards", 3600, 5100, false},
		{"younger parent, clock backwards", -3600, 5100, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			write := func(name, text string) {
				t.Helper()
				path := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			process := func(pid, parent int, ticks uint64) {
				t.Helper()
				write(filepath.Join(strconv.Itoa(pid), "stat"),
					fmt.Sprintf("%d (agent) S %d%s %d 0\n", pid, parent, strings.Repeat(" 0", 17), ticks))
			}
			process(child, parent, 5000)
			process(parent, 1, tc.parentTicks)
			write("stat", fmt.Sprintf("btime %d\n", boot))
			read := func(ctx context.Context, pid int) (processLink, bool) {
				starts, ok := sys.ReadProcessStartsFrom(ctx, root, []int{pid})
				if !ok || len(starts) != 1 {
					t.Fatalf("read %d = %+v, %v", pid, starts, ok)
				}
				write("stat", fmt.Sprintf("btime %d\n", boot+tc.step))
				return nativeProcessLink(starts[0])
			}
			if got := newCaptureAncestry(read).contains(t.Context(), child, parent); got != tc.want {
				t.Fatalf("contains = %t, want %t", got, tc.want)
			}
		})
	}
}
