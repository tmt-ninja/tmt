package sys

import (
	"context"
	"time"

	"golang.org/x/sys/unix"
)

// shellReadyWithin is how long a new shell reads its terminal by itself: its
// start files ask the terminal what it can do, and the answers count as input.
const shellReadyWithin = 4 * time.Second

// ShellStarting reports that a process is so new that its start files may still
// run.
func ShellStarting(ctx context.Context, pid int) bool {
	starts, native := ReadProcessStarts(ctx, []int{pid})
	return native && len(starts) == 1 && time.Since(startedAt(starts[0])) < shellReadyWithin
}

// NoteTerminalReads makes the system record when the terminals of these
// processes were last read. macOS marks a read and may write its time down only
// when somebody asks, more than a second late.
func NoteTerminalReads(ctx context.Context, pids []int) {
	starts, _ := ReadProcessStarts(ctx, pids)
	for _, start := range starts {
		if path := terminalPath(start.Terminal); start.Terminal != 0 && path != "" {
			_ = unix.Lstat(path, new(unix.Stat_t))
		}
	}
}

func startedAt(start ProcessStart) time.Time {
	return time.Unix(int64(start.Seconds), int64(start.Micros)*1000)
}

// TerminalUnused reports that this shell shows its prompt and that nobody has
// typed there since it began. Any doubt answers false.
//
// A shell reads single keys at its prompt and leaves the terminal in line mode
// while its start files run. A shell that edits no line, as dash, never counts.
// The access time of a terminal moves when its program reads input. Linux hides
// a read that follows another within the same eight seconds, so what is typed in
// the first twelve seconds of a shell can stay unseen there.
func TerminalUnused(ctx context.Context, pid int) bool {
	starts, native := ReadProcessStarts(ctx, []int{pid})
	if !native || len(starts) != 1 || starts[0].Terminal == 0 {
		return false
	}
	path := terminalPath(starts[0].Terminal)
	if path == "" || !TerminalForeground(path, pid) || !readsKeys(path) {
		return false
	}
	var stat unix.Stat_t
	if err := unix.Lstat(path, &stat); err != nil {
		return false
	}
	read := time.Unix(stat.Atim.Unix())
	return !read.After(startedAt(starts[0]).Add(shellReadyWithin))
}

func readsKeys(path string) bool {
	descriptor, err := unix.Open(path, unix.O_RDONLY|unix.O_NOCTTY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	defer unix.Close(descriptor)
	mode, err := unix.IoctlGetTermios(descriptor, terminalRequest)
	return err == nil && mode.Lflag&unix.ICANON == 0
}
