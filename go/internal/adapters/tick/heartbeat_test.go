package tick

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// sharedClock is moved by the work of a minute, beside the clock itself.
type sharedClock struct {
	mu sync.Mutex
	at clockReading
}

func (c *sharedClock) now() clockReading {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *sharedClock) advance(wall uint64, elapsed time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at.wallMs += wall
	c.at.elapsed += elapsed
}

func (c *sharedClock) wait(ctx context.Context, until time.Duration) error {
	at := c.now().elapsed
	c.advance(uint64((until-at)/time.Millisecond), until-at)
	return ctx.Err()
}

type beatLease struct {
	beats chan uint64
	lose  bool
}

func (*beatLease) Verify() error { return nil }

func (l *beatLease) Renew(at uint64) error {
	if l.lose && at != 60_000 {
		return ErrLeaseLost
	}
	l.beats <- at
	return nil
}

func TestTheHeartbeatFollowsTheWallClockToo(t *testing.T) {
	for _, tc := range []struct {
		name    string
		wall    int64
		elapsed time.Duration
		want    int
	}{
		{"soon", 9_999, 9_999 * time.Millisecond, 0},
		{"ten seconds", 10_000, 10 * time.Second, 1},
		{"sleep", 3_600_000, time.Second, 1},
		{"the wall clock went back", -60_000, time.Second, 0},
		{"the wall clock stands still", 0, 10 * time.Second, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first := clockReading{wallMs: 100_000}
			lease := &recordedClockLease{}
			now := clockReading{wallMs: uint64(100_000 + tc.wall), elapsed: tc.elapsed}
			beat := heartbeat{time: &scriptedClock{at: now}, lease: lease, last: first}
			for range 2 { // the second call has nothing to do
				if err := beat.keep(); err != nil {
					t.Fatal(err)
				}
			}
			if len(lease.renewed) != tc.want || tc.want == 1 && lease.renewed[0] != now.wallMs {
				t.Fatalf("renewed at %v", lease.renewed)
			}
		})
	}
}

// slowCheck is a finite minute whose check goes on after all other work.
func slowCheck(clock *sharedClock, lease clockLease, check func(context.Context) error) clockWork {
	return clockWork{
		time: clock, lease: lease, cleanupUnconfirmed: func(error) bool { return false },
		runner: clockProcessFunc(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) { return ports.Bounded{}, nil }),
		jobPass: func(context.Context, *Window, ports.Process, uint64, func() bool) (JobPassReport, error) {
			return JobPassReport{Complete: true}, nil
		},
		checkPass: func(ctx context.Context, _ uint64, _ func() time.Duration) (CheckPassReport, error) {
			return CheckPassReport{Complete: true}, check(ctx)
		},
	}
}

func TestAClockThatWaitsForItsLanesKeepsItsLease(t *testing.T) {
	clock := &sharedClock{at: clockReading{wallMs: 60_000}}
	lease := &beatLease{beats: make(chan uint64, 100)}
	const past = 60_000 + 10*60_000 // long after the minute's end
	work := slowCheck(clock, lease, func(ctx context.Context) error {
		clock.advance(past-60_000, 0) // the computer slept
		for {
			select {
			case at := <-lease.beats:
				if at >= past {
					return nil
				}
			case <-time.After(10 * time.Second):
				return errors.New("no heartbeat while the check ran")
			}
		}
	})
	if ok, err := work.run(t.Context(), false, func(MinuteReport) error { return nil }); err != nil || !ok {
		t.Fatalf("clock = %t, %v", ok, err)
	}
}

func TestALeaseLostDuringALaneEndsTheLaneAndTheClock(t *testing.T) {
	clock := &sharedClock{at: clockReading{wallMs: 60_000}}
	work := slowCheck(clock, &beatLease{beats: make(chan uint64, 100), lose: true}, func(ctx context.Context) error {
		clock.advance(10*60_000, 0)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Second):
			return errors.New("the lane went on without the lease")
		}
	})
	if _, err := work.run(t.Context(), false, func(MinuteReport) error { return nil }); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("clock = %v", err)
	}
}
