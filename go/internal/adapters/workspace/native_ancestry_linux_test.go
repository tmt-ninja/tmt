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

func writeWorkspaceProcStat(t *testing.T, procRoot string, btime uint64) {
	t.Helper()
	body := fmt.Sprintf("cpu  0 0 0 0 0 0 0 0 0 0\nbtime %d\n", btime)
	if err := os.WriteFile(filepath.Join(procRoot, "stat"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeWorkspacePIDStat(t *testing.T, procRoot string, pid, parent int, state byte, ticks uint64) {
	t.Helper()
	dir := filepath.Join(procRoot, strconv.Itoa(pid))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	line := fmt.Sprintf("%d (proc) %c %d 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 %d 20\n",
		pid, state, parent, ticks)
	if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLinuxProcFSCaptureAncestryOrdersByTicksAcrossWallClockStep(t *testing.T) {
	const (
		hz       = 100
		baseBoot = 1_700_000_000
	)
	procRoot := t.TempDir()
	writeWorkspaceProcStat(t, procRoot, baseBoot)
	writeWorkspacePIDStat(t, procRoot, 30, 20, 'S', 40_000)
	writeWorkspacePIDStat(t, procRoot, 20, 1, 'S', 30_000)

	// Step btime forward between reading child 30 and parent 20 so parent's
	// wall-clock Seconds > child's while its ticks remain earlier.
	read := func(ctx context.Context, pid int) (processLink, bool) {
		if pid == 20 {
			writeWorkspaceProcStat(t, procRoot, baseBoot+3_600)
		}
		starts, ok := sys.ReadProcessStartsFromProc(ctx, procRoot, hz, []int{pid})
		if !ok || len(starts) != 1 {
			return processLink{}, false
		}
		return processLinkFromStart(starts[0])
	}
	if !newCaptureAncestry(read).contains(t.Context(), 30, 20) {
		t.Fatal("captureAncestry rejected valid parent after forward wall-clock step")
	}

	// Reused parent with later ticks even after a backward btime step must refuse.
	reusedRoot := t.TempDir()
	writeWorkspaceProcStat(t, reusedRoot, baseBoot)
	writeWorkspacePIDStat(t, reusedRoot, 30, 20, 'S', 40_000)
	writeWorkspacePIDStat(t, reusedRoot, 20, 1, 'S', 40_001)
	readReused := func(ctx context.Context, pid int) (processLink, bool) {
		if pid == 20 {
			writeWorkspaceProcStat(t, reusedRoot, baseBoot-3_600)
		}
		starts, ok := sys.ReadProcessStartsFromProc(ctx, reusedRoot, hz, []int{pid})
		if !ok || len(starts) != 1 {
			return processLink{}, false
		}
		return processLinkFromStart(starts[0])
	}
	if newCaptureAncestry(readReused).contains(t.Context(), 30, 20) {
		t.Fatal("captureAncestry accepted reused parent after backward wall-clock step")
	}
}
