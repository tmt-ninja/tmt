package invoke

import (
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

func sleepingChild(t *testing.T) (*child, int) {
	t.Helper()
	c, err := startChild("/bin/sleep", []string{"3600"}, LaunchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return c, c.cmd.Process.Pid
}

func eventually(t *testing.T, what string, done func() bool) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); !done(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal(what)
		}
	}
}

// A killed child that ends after the cleanup budget is unconfirmed at first. It
// can still be reaped, and Ended says when it was (#9075).
func TestAChildThatEndsAfterTheCleanupBudgetIsStillReaped(t *testing.T) {
	c, pid := sleepingChild(t)
	failed := failure(FailureDeadline, nil)
	c.cleanup(failed, 0) // no time at all: the slowest machine there is
	if failed.Cleanup != CleanupUnconfirmed || failed.CleanupErr == nil || failed.Ended == nil {
		t.Fatalf("cleanup without time = %d, %v", failed.Cleanup, failed.CleanupErr)
	}
	eventually(t, "the killed child was never reaped", failed.Ended)
	if !failed.Ended() || !sys.ProcessGone(pid) {
		t.Fatalf("child %d is left behind", pid)
	}
	eventually(t, "the killed group is left behind", func() bool { return sys.ChildGroupGone(pid) })
}

// Darwin denies the group signal when the child ended by itself just before.
func TestCleanupIsConfirmedForARunningAndForAnEndedChild(t *testing.T) {
	for _, ended := range []bool{false, true} {
		c, pid := sleepingChild(t)
		if ended {
			if err := c.cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			eventually(t, "the child did not end", func() bool { return sys.ChildExitedUnreaped(pid) })
		}
		failed := failure(FailureDeadline, nil)
		c.cleanup(failed, 30*time.Second)
		if failed.Cleanup != CleanupConfirmed || failed.CleanupErr != nil || failed.Ended != nil || !sys.ProcessGone(pid) {
			t.Fatalf("ended %v: cleanup = %d, %v", ended, failed.Cleanup, failed.CleanupErr)
		}
	}
}
