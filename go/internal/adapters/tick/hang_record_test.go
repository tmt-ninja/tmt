//go:build darwin || linux

package tick

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// clockHungInItsRecord is a process that does nothing but hold the lock of the clock
// and that of its record, as a clock does that hangs while it changes the
// record. Only the end of the process frees them. ended closes with it.
func clockHungInItsRecord(t *testing.T, heartbeat time.Time, change func(*ServiceRecord)) (root home.Root, pid int, ended chan struct{}) {
	t.Helper()
	root = backgroundRoot(t)
	at := uint64(heartbeat.UnixMilli())
	lease := holdClock(t, root, "run", at)
	record, err := lease.dir.open(serviceLockName, os.O_CREATE|os.O_RDWR)
	if err != nil {
		t.Fatal(err)
	}
	defer record.Close()
	program := exec.Command("/bin/sleep", "120")
	program.ExtraFiles = []*os.File{lease.lock, record}
	if err := program.Start(); err != nil {
		t.Fatal(err)
	}
	ended = make(chan struct{})
	go func() { defer close(ended); _ = program.Wait() }()
	t.Cleanup(func() { _ = program.Process.Kill(); <-ended })
	pid = program.Process.Pid
	lease.holder.PID = uint32(pid)
	if err := lease.dir.writeHolder(lease.holder); err != nil {
		t.Fatal(err)
	}
	if _, err := ChangeService(root, func(r *ServiceRecord) bool {
		r.Clock = &ClockProcess{Token: lease.holder.Token, PID: uint32(pid), Start: processStart(t, pid)}
		r.Background = lease.holder.Token
		if change != nil {
			change(r)
		}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	// Both processes share these open files, so the locks are the program's
	// once this one has closed its own copies.
	if locked, err := sys.TryLockExclusive(record); err != nil || !locked {
		t.Fatal(locked, err)
	}
	crash(t, lease)
	return root, pid, ended
}

func TestAStartReplacesAClockThatHangsInItsRecord(t *testing.T) {
	for name, starts := range map[string]int{"one start": 1, "two starts at once": 2} {
		t.Run(name, func(t *testing.T) {
			root, pid, ended := clockHungInItsRecord(t, time.Now().Add(-time.Minute), nil)
			program := fixtureProgram(t)
			ctx, cancel := context.WithCancel(t.Context())
			var spawned atomic.Int32
			var clocks, asked sync.WaitGroup
			defer clocks.Wait()
			defer cancel()
			starter := Starter{Executable: program, Spawn: func(string, []string, []string) error {
				spawned.Add(1)
				clocks.Go(func() {
					if err := RunBackground(ctx, root, RunOptions{Executable: program, Build: "test"}); err != nil {
						t.Error(err)
					}
				})
				return nil
			}}
			for range starts {
				asked.Go(func() {
					if err := starter.Request(t.Context(), root, uint64(time.Now().UnixMilli())); err != nil {
						t.Error(err)
					}
				})
			}
			asked.Wait()
			select {
			case <-ended:
			case <-time.After(5 * time.Second):
				t.Error("the hung clock still runs")
			}
			status, err := Status(root, uint64(time.Now().UnixMilli()))
			if err != nil || status.State != "running" || int(status.Holder.PID) == pid || spawned.Load() != 1 {
				t.Fatalf("after %d starts: %+v, %v, %d new clocks", starts, status, err, spawned.Load())
			}
		})
	}
}

func TestAStartEndsNoOtherHolderOfTheRecord(t *testing.T) {
	refused := func(t *testing.T, heartbeat time.Time, change func(*ServiceRecord)) error {
		root, pid, ended := clockHungInItsRecord(t, heartbeat, change)
		starter := Starter{Executable: fixtureProgram(t), Spawn: func(string, []string, []string) error {
			t.Error("a second clock was started")
			return nil
		}}
		err := starter.Request(t.Context(), root, uint64(time.Now().UnixMilli()))
		select {
		case <-ended:
			t.Fatal("the process was ended")
		default:
		}
		if processStart(t, pid) == "" {
			t.Fatal("the process is gone")
		}
		return err
	}
	for name, change := range map[string]func(*ServiceRecord){
		"another start":   func(r *ServiceRecord) { r.Clock.Start = "ps-v1:Sat Jan 1 00:00:00 2000" },
		"no start":        func(r *ServiceRecord) { r.Clock.Start = "" },
		"another process": func(r *ServiceRecord) { r.Clock.PID++ },
		"another clock":   func(r *ServiceRecord) { r.Clock.Token = leaseToken() },
	} {
		t.Run(name, func(t *testing.T) {
			var hung *HungError
			if err := refused(t, time.Now().Add(-time.Minute), change); !errors.As(err, &hung) || !strings.Contains(err.Error(), "End that process yourself") {
				t.Fatalf("error = %v", err)
			}
		})
	}
	t.Run("a clock that beats", func(t *testing.T) {
		if err := refused(t, time.Now(), nil); !errors.Is(err, errServiceBusy) {
			t.Fatalf("error = %v", err)
		}
	})
}
