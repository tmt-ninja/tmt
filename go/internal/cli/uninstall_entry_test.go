package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tick"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestUninstallEmptyPrivatePrefix(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (uninstall): they write provider or installation state, so they run only in GitHub Actions")
	}
	scratch := t.TempDir()
	goRoot := filepath.Join(scratch, flavor.Binary)
	prefix := filepath.Join(scratch, "absent-prefix")
	args := []string{"uninstall", "--prefix", prefix, "--json"}
	t.Setenv("HOME", scratch)
	t.Setenv("TMT_HOME", filepath.Join(scratch, "native"))
	t.Setenv(flavor.EnvHome, goRoot)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(scratch, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(scratch, "data"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(scratch, "state"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(scratch, "cache"))
	var stdout, stderr bytes.Buffer
	app := application{hookFlusherExecutable: filepath.Join(scratch, "unmanaged")}
	if status := app.run(t.Context(), args, &stdout, &stderr); status != 0 || stderr.Len() != 0 {
		t.Fatalf("Go uninstall status %d, stdout %s, stderr %s", status, stdout.String(), stderr.String())
	}
	want := fmt.Sprintf(`{"removed":[],"kept":[],"data":{"path":%q,"deleted":false}}`+"\n", goRoot)
	if stdout.String() != want {
		t.Fatalf("JSON = %s, want %s", &stdout, want)
	}
	if _, err := os.Lstat(prefix); !os.IsNotExist(err) {
		t.Fatalf("uninstall created missing prefix: %v", err)
	}
	if _, err := os.Lstat(goRoot); !os.IsNotExist(err) {
		t.Fatalf("uninstall created missing data root: %v", err)
	}
}

// uninstallWait runs endClockForUninstall in the bubble of the calling test,
// where time passes only while every goroutine waits.
type uninstallWait struct {
	*testing.T
	root    home.Root
	began   time.Time
	elapsed chan time.Duration
}

func beginUninstallWait(t *testing.T, root home.Root) uninstallWait {
	w := uninstallWait{T: t, root: root, began: time.Now(), elapsed: make(chan time.Duration, 1)}
	go func() {
		endClockForUninstall(root)
		w.elapsed <- time.Since(w.began)
	}()
	synctest.Wait()
	return w
}

// requireWaiting lets the wait look at the clock again; it must still go on.
func (w uninstallWait) requireWaiting(step string) {
	w.Helper()
	time.Sleep(time.Second)
	synctest.Wait()
	select {
	case elapsed := <-w.elapsed:
		w.Fatalf("%s: the wait ended after %s", step, elapsed)
	default:
	}
}

func (w uninstallWait) requireLease(state string, holder bool) {
	w.Helper()
	status, err := tick.Status(w.root, uint64(time.Now().UnixMilli()))
	if err != nil || status.State != state || (status.Holder != nil) != holder {
		w.Fatalf("lease = %+v, %v; want %s, holder %t", status, err, state, holder)
	}
}

// holdUninstallClock takes the lease as a clock does and returns its token.
func holdUninstallClock(t *testing.T, root home.Root, at time.Time) (*tick.Lease, string) {
	t.Helper()
	now := uint64(at.UnixMilli())
	lease, err := tick.Acquire(root, "run", "test", nil, now)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lease.Close() })
	status, err := tick.Status(root, now)
	if err != nil || status.Holder == nil {
		t.Fatalf("held lease = %+v, %v", status, err)
	}
	return lease, status.Holder.Token
}

// adoptUninstallClock records token as a background clock that passed its self-test.
func adoptUninstallClock(t *testing.T, root home.Root, token string) {
	t.Helper()
	if _, err := tick.ChangeService(root, func(r *tick.ServiceRecord) bool {
		r.Background, r.EndToken = token, ""
		return true
	}); err != nil {
		t.Fatal(err)
	}
}

// A clock removes its record before it gives up the lock. This holds that
// moment open: the clock has ended only when the lock is free.
func TestUninstallWaitsUntilTheClockReleasedItsLock(t *testing.T) {
	for name, seenRunning := range map[string]bool{
		"the record goes during the wait":   true,
		"the record is gone from the start": false,
	} {
		t.Run(name, func(t *testing.T) {
			root := home.Root{Dir: t.TempDir()}
			synctest.Test(t, func(t *testing.T) {
				lease, token := holdUninstallClock(t, root, time.Now())
				adoptUninstallClock(t, root, token)
				removeRecord := func() {
					if err := os.Remove(filepath.Join(root.Dir, "tick", "clock.json")); err != nil {
						t.Fatal(err)
					}
				}
				if !seenRunning {
					removeRecord()
				}
				wait := beginUninstallWait(t, root)
				if seenRunning {
					wait.requireLease("running", true)
					removeRecord()
				}
				wait.requireLease("unconfirmed", false)
				wait.requireWaiting("record removed, lock held")

				// The record is gone already, so only the lock is left to release.
				if err := lease.Close(); !errors.Is(err, tick.ErrLeaseLost) {
					t.Fatalf("release = %v", err)
				}
				if elapsed := <-wait.elapsed; elapsed >= 2*time.Second {
					t.Fatalf("the wait went on for %s after the release", elapsed)
				}
				status, err := tick.ObserveService(root, tick.ServiceNeed{Mode: tick.ServiceAuto, Scheduled: true}, uint64(time.Now().UnixMilli()))
				if err != nil || status.State != "stopped" || status.StoppedAtMs != nil {
					t.Fatalf("after the release = %+v, %v", status, err)
				}
			})
		})
	}
}

func TestUninstallWaitEndsAtItsLimit(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	synctest.Test(t, func(t *testing.T) {
		_, token := holdUninstallClock(t, root, time.Now())
		adoptUninstallClock(t, root, token)
		if err := os.Remove(filepath.Join(root.Dir, "tick", "clock.json")); err != nil {
			t.Fatal(err)
		}
		wait := beginUninstallWait(t, root)
		if elapsed := <-wait.elapsed; elapsed != 20*time.Second {
			t.Fatalf("the wait took %s, want 20s", elapsed)
		}
		wait.requireLease("unconfirmed", false)
	})
}

// Uninstall waits only for the clock that it asked to end.
func TestUninstallLeavesOtherClocksAlone(t *testing.T) {
	const earlier = "33333333-3333-4333-8333-333333333333"
	for name, test := range map[string]struct {
		// replaced is a clock that takes the lease during the wait for ours.
		replaced, background bool
		age                  time.Duration
		state                string
	}{
		"a foreground clock":                {state: "running"},
		"a foreground clock replaced ours":  {replaced: true, state: "running"},
		"a background clock replaced ours":  {replaced: true, background: true, state: "running"},
		"our clock hangs and cannot answer": {background: true, age: time.Minute, state: "unconfirmed"},
	} {
		t.Run(name, func(t *testing.T) {
			root := home.Root{Dir: t.TempDir()}
			synctest.Test(t, func(t *testing.T) {
				var wait uninstallWait
				if test.replaced {
					ours, token := holdUninstallClock(t, root, time.Now())
					adoptUninstallClock(t, root, token)
					wait = beginUninstallWait(t, root)
					wait.requireLease("running", true)
					if err := ours.Close(); err != nil {
						t.Fatal(err)
					}
				} else {
					adoptUninstallClock(t, root, earlier)
				}
				lease, token := holdUninstallClock(t, root, time.Now().Add(-test.age))
				if test.background {
					adoptUninstallClock(t, root, token)
				}
				if !test.replaced {
					wait = beginUninstallWait(t, root)
				}
				if elapsed := <-wait.elapsed; elapsed > 50*time.Millisecond {
					t.Fatalf("the wait took %s", elapsed)
				}
				wait.requireLease(test.state, true)
				if err := lease.Verify(); err != nil {
					t.Fatalf("the clock lost its lease: %v", err)
				}
				record, err := tick.ReadService(root)
				if err != nil || record.StoppedAtMs != nil || (record.EndToken == token) != (test.age != 0) {
					t.Fatalf("record = %+v, %v", record, err)
				}
			})
		})
	}
}
