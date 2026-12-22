package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// The capture walk reads through the real Linux reader over controlled proc
// data, with the wall clock stepped between the child and its parent.
func TestCaptureAncestryOrdersStartsAcrossAClockStep(t *testing.T) {
	const childTicks = 300_000
	for _, tc := range []struct {
		name        string
		step        int
		parentTicks int
		want        bool
	}{
		{"forwards, older parent", 3600, childTicks - 1, true},
		{"backwards, older parent", -3600, childTicks - 1, true},
		{"forwards, younger parent", 3600, childTicks + 1, false},
		{"backwards, younger parent", -3600, childTicks + 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			write := func(name, text string) {
				path := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			for pid, link := range map[int][2]int{1000: {900, childTicks}, 900: {1, tc.parentTicks}} {
				write(filepath.Join(strconv.Itoa(pid), "stat"), fmt.Sprintf("%d (sh) S %d %s%d 0\n",
					pid, link[0], "0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 ", link[1]))
			}
			reads := 0
			read := func(ctx context.Context, pids []int) ([]sys.ProcessStart, bool) {
				write("stat", fmt.Sprintf("btime %d\n", 1_700_000_000+reads*tc.step))
				reads++
				return sys.ReadProcessStartsAt(ctx, root, pids)
			}
			ancestry := newCaptureAncestry(func(ctx context.Context, pid int) (processLink, bool) {
				return nativeProcessLink(ctx, read, pid)
			})
			if got := ancestry.contains(context.Background(), 1000, 900); got != tc.want {
				t.Fatalf("contains = %v, want %v", got, tc.want)
			}
		})
	}
}
