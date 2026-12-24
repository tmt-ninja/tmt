package sys

import (
	"context"
	"time"

	"golang.org/x/sys/unix"
)

// shellReadyWithin is how long a new shell reads its terminal by itself: its
// start files ask the terminal what it can do, and the answers count as input.
const shellReadyWithin = 4 * time.Second

// TerminalUnused reports that this process is in front of its terminal and that
// nobody has typed there since it began. Any doubt answers false.
//
// The access time of a terminal moves when its program reads input. Linux hides
// a read that follows another within the same eight seconds, so what is typed in
// the first twelve seconds of a shell can stay unseen there.
func TerminalUnused(ctx context.Context, pid int) bool {
	starts, native := ReadProcessStarts(ctx, []int{pid})
	if !native || len(starts) != 1 || starts[0].Terminal == 0 {
		return false
	}
	path := terminalPath(starts[0].Terminal)
	if path == "" || !TerminalForeground(path, pid) {
		return false
	}
	var stat unix.Stat_t
	if err := unix.Lstat(path, &stat); err != nil {
		return false
	}
	started := time.Unix(int64(starts[0].Seconds), int64(starts[0].Micros)*1000)
	read := time.Unix(stat.Atim.Unix())
	return !read.After(started.Add(shellReadyWithin))
}
