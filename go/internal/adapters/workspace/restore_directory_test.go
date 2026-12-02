package workspace

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// settleDirectory follows native verify_cwd and re-reads only while the pane
// still reports the tmux server's own cwd (#7162).
func TestSettleDirectoryRereadsOnlyTheServerCwdUntilTheDeadline(t *testing.T) {
	saved, server, other := t.TempDir(), t.TempDir(), t.TempDir()
	native := func(actual, want string) string {
		return "A restored pane opened in " + actual + " instead of " + want + ", so the restore stopped. " +
			"Check that the directory is reachable and is not a link that moved, then restore again"
	}
	for _, row := range []struct {
		name     string
		reads    []string
		saved    string
		budget   time.Duration
		want     string // "" passes
		minReads int
		maxReads int
	}{
		{"server cwd, then the saved path", []string{server, server, saved}, saved, 5 * time.Second, "", 3, 3},
		{"server cwd until the deadline", []string{server}, saved, 60 * time.Millisecond, native(server, saved), 2, 1 << 30},
		{"saved path equal to the server cwd", []string{server}, server, 5 * time.Second, "", 1, 1},
		{"another wrong path is final at once", []string{other, saved}, saved, 5 * time.Second, native(other, saved), 1, 1},
	} {
		t.Run(row.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), row.budget)
			defer cancel()
			reads := 0
			read := func() (string, error) {
				value := row.reads[min(reads, len(row.reads)-1)]
				reads++
				return value, nil
			}
			err := settleDirectory(ctx, row.saved, read, func() (string, bool) { return server, true })
			if row.want == "" && err != nil || row.want != "" && (err == nil || err.Error() != row.want) {
				t.Fatalf("err = %v, want %q", err, row.want)
			}
			if reads < row.minReads || reads > row.maxReads {
				t.Fatalf("reads = %d, want %d..%d", reads, row.minReads, row.maxReads)
			}
		})
	}
	// An unreadable server cwd never admits a re-read, and a read error is returned as is.
	if err := settleDirectory(context.Background(), saved, func() (string, error) { return server, nil },
		func() (string, bool) { return "", false }); err == nil || !strings.Contains(err.Error(), "opened in "+server) {
		t.Fatalf("unknown server cwd: %v", err)
	}
	failure := errors.New("tmux changed")
	if err := settleDirectory(context.Background(), saved, func() (string, error) { return "", failure },
		func() (string, bool) { return server, true }); !errors.Is(err, failure) {
		t.Fatalf("read error = %v", err)
	}
}
