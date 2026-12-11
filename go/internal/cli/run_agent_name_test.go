package cli

import (
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// These port native run_command/agent_name/tests.rs onto nameLaunchedAgent
// with scripted ports and a clock that never sleeps.

func agentNameIncarnation(pid uint64) core.ProcessIncarnation {
	return core.ProcessIncarnation{PID: pid, StartIdentity: "ps-v1:Mon Jan 1 00:00:00 2001"}
}

func agentNameTestLaunch() agentNameLaunch {
	return agentNameLaunch{identity: "identity", binding: core.Binding{ID: "binding", IdentityID: "identity"},
		owner: agentNameIncarnation(100), child: agentNameIncarnation(200)}
}

// agentNameHeld is an entry the test launch still holds.
func agentNameHeld(name string) agentNameEntry {
	owner, child := agentNameIncarnation(100), agentNameIncarnation(200)
	return agentNameEntry{identity: core.Identity{ID: "identity", Name: core.Name(name)},
		binding: &core.Binding{ID: "binding", IdentityID: "identity",
			Session: core.BindingSessionState{RuntimeState: "running", Runtime: &child, LaunchOwner: &owner}}}
}

type agentNameFake struct {
	mu         sync.Mutex
	calls      []string
	stored     func() *agentNameEntry
	dead       uint64
	aliveError *agentNameCallError
	probeOut   agentNameProbe
	probeError *agentNameCallError
	answers    []*agentNameCallError
	hook       func(calls int)
}

func newAgentNameFake() *agentNameFake {
	return &agentNameFake{stored: func() *agentNameEntry { e := agentNameHeld("worker"); return &e },
		probeOut: agentNameProbe{active: true}, hook: func(int) {}}
}

func (f *agentNameFake) call(name string) {
	f.mu.Lock()
	f.calls = append(f.calls, name)
	n := len(f.calls)
	f.mu.Unlock()
	f.hook(n)
}

func (f *agentNameFake) list() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *agentNameFake) entry() *agentNameEntry { f.call("entry"); return f.stored() }

func (f *agentNameFake) alive(p core.ProcessIncarnation) (bool, *agentNameCallError) {
	f.call("alive " + map[uint64]string{100: "100", 200: "200"}[p.PID])
	if f.aliveError != nil {
		return false, f.aliveError
	}
	return f.dead != p.PID, nil
}

func (f *agentNameFake) probe(agentNameEntry) (agentNameProbe, *agentNameCallError) {
	f.call("probe")
	return f.probeOut, f.probeError
}

func (f *agentNameFake) nameAgent(b core.Binding, i core.Identity) *agentNameCallError {
	if b.ID != "binding" {
		panic("named another binding")
	}
	f.call("set " + string(i.Name))
	if len(f.answers) == 0 {
		return nil
	}
	answer := f.answers[0]
	f.answers = f.answers[1:]
	return answer
}

type agentNameClock struct {
	mu    sync.Mutex
	waits []time.Time
	stop  atomic.Bool
}

func (c *agentNameClock) until(at time.Time) bool {
	c.mu.Lock()
	c.waits = append(c.waits, at)
	c.mu.Unlock()
	return !c.stopped()
}

func (c *agentNameClock) stopped() bool { return c.stop.Load() }

var agentNameAttempt = []string{"entry", "alive 100", "alive 200", "probe", "entry", "alive 100", "alive 200", "set worker"}

func TestAgentNamingHostWithoutAnAgentGetsFiveAttemptsOnSchedule(t *testing.T) {
	fake := newAgentNameFake()
	for range 5 {
		fake.answers = append(fake.answers, &agentNameCallError{refusal: agentNameNoAgent})
	}
	clock := &agentNameClock{}
	started := time.Now()
	if nameLaunchedAgent(agentNameTestLaunch(), fake, clock, started) {
		t.Fatal("cleanup failure reported")
	}
	var waits []time.Duration
	for _, at := range clock.waits {
		waits = append(waits, at.Sub(started))
	}
	if !slices.Equal(waits, agentNameAttempts[:]) {
		t.Fatalf("waits = %v", waits)
	}
	if want := slices.Repeat(agentNameAttempt, 5); !slices.Equal(fake.list(), want) {
		t.Fatalf("calls = %v", fake.list())
	}
}

func TestAgentNamingOnlyNoAgentAndNotReadyTryAgain(t *testing.T) {
	refusal := func(r agentNameRefusal, cleanup bool) *agentNameCallError {
		return &agentNameCallError{refusal: r, cleanupFailed: cleanup}
	}
	for _, row := range []struct {
		answers []*agentNameCallError
		sets    int
		cleanup bool
	}{
		{[]*agentNameCallError{refusal(agentNameNotReady, false), refusal(agentNameNoAgent, false), nil}, 3, false},
		{[]*agentNameCallError{refusal(agentNameRefused, false)}, 1, false},
		// A failed or timed-out call: the name may be set.
		{[]*agentNameCallError{refusal(agentNameUncertain, false)}, 1, false},
		{[]*agentNameCallError{refusal(agentNameUncertain, true)}, 1, true},
		// A cleanup failure ends the attempts whatever the host said.
		{[]*agentNameCallError{refusal(agentNameNoAgent, true)}, 1, true},
	} {
		fake := newAgentNameFake()
		fake.answers = row.answers
		cleanup := nameLaunchedAgent(agentNameTestLaunch(), fake, &agentNameClock{}, time.Now())
		sets := 0
		for _, call := range fake.list() {
			if strings.HasPrefix(call, "set ") {
				sets++
			}
		}
		if cleanup != row.cleanup || sets != row.sets {
			t.Fatalf("answers %v: cleanup %v sets %d, want %v %d", row.answers, cleanup, sets, row.cleanup, row.sets)
		}
	}
}

func TestAgentNamingLaunchThatNoLongerHoldsItsBindingIsNeverNamed(t *testing.T) {
	launch := agentNameTestLaunch()
	for i, change := range []func(*agentNameEntry){
		func(e *agentNameEntry) { e.binding = nil },
		func(e *agentNameEntry) { e.binding.ID = "other" },
		func(e *agentNameEntry) { o := agentNameIncarnation(101); e.binding.Session.LaunchOwner = &o },
		func(e *agentNameEntry) { c := agentNameIncarnation(201); e.binding.Session.Runtime = &c },
		func(e *agentNameEntry) { e.binding.Session.Runtime = nil },
		func(e *agentNameEntry) { e.binding.Session.RuntimeState = "ended" },
	} {
		entry := agentNameHeld("worker")
		change(&entry)
		if launch.holds(entry) {
			t.Fatalf("case %d still holds", i)
		}
	}
	if !launch.holds(agentNameHeld("worker")) {
		t.Fatal("the held entry does not hold")
	}
	for _, row := range []struct {
		stored func() *agentNameEntry
		dead   uint64
		calls  []string
	}{
		{func() *agentNameEntry { e := agentNameHeld("worker"); e.binding.ID = "second"; return &e }, 0, agentNameAttempt[:1]},
		{func() *agentNameEntry { return nil }, 0, agentNameAttempt[:1]},
		{nil, 100, agentNameAttempt[:2]},
		{nil, 200, agentNameAttempt[:3]},
	} {
		fake := newAgentNameFake()
		if row.stored != nil {
			fake.stored = row.stored
		}
		fake.dead = row.dead
		if nameLaunchedAgent(launch, fake, &agentNameClock{}, time.Now()) || !slices.Equal(fake.list(), row.calls) {
			t.Fatalf("dead %d: calls %v, want %v", row.dead, fake.list(), row.calls)
		}
	}
}

func TestAgentNamingNamedAgentUnboundPaneOrFailedEvidenceEndsIt(t *testing.T) {
	ann, worker := "ann", "worker"
	for _, row := range []struct {
		probe   agentNameProbe
		err     *agentNameCallError
		cleanup bool
	}{
		{agentNameProbe{active: true, name: &worker}, nil, false},
		{agentNameProbe{active: true, name: &ann}, nil, false},
		{agentNameProbe{}, nil, false},
		{agentNameProbe{}, &agentNameCallError{}, false},
		{agentNameProbe{}, &agentNameCallError{cleanupFailed: true}, true},
	} {
		fake := newAgentNameFake()
		fake.probeOut, fake.probeError = row.probe, row.err
		cleanup := nameLaunchedAgent(agentNameTestLaunch(), fake, &agentNameClock{}, time.Now())
		if cleanup != row.cleanup || !slices.Equal(fake.list(), agentNameAttempt[:4]) {
			t.Fatalf("%+v: cleanup %v calls %v", row, cleanup, fake.list())
		}
	}
	fake := newAgentNameFake()
	fake.aliveError = &agentNameCallError{cleanupFailed: true}
	if !nameLaunchedAgent(agentNameTestLaunch(), fake, &agentNameClock{}, time.Now()) ||
		!slices.Equal(fake.list(), agentNameAttempt[:2]) {
		t.Fatalf("alive cleanup failure: calls %v", fake.list())
	}
}

func TestAgentNamingStopAfterAnyStepStartsNoFurtherStep(t *testing.T) {
	type stopCase struct {
		at           int
		probeCleanup bool
	}
	var cases []stopCase
	for at := range 7 {
		cases = append(cases, stopCase{at, false})
	}
	cases = append(cases, stopCase{3, true})
	for _, row := range cases {
		clock := &agentNameClock{}
		fake := newAgentNameFake()
		if row.probeCleanup {
			fake.probeError = &agentNameCallError{cleanupFailed: true}
		}
		fake.hook = func(calls int) {
			if calls == row.at+1 {
				clock.stop.Store(true)
			}
		}
		cleanup := nameLaunchedAgent(agentNameTestLaunch(), fake, clock, time.Now())
		if !slices.Equal(fake.list(), agentNameAttempt[:row.at+1]) || cleanup != row.probeCleanup {
			t.Fatalf("stop at %d: cleanup %v calls %v", row.at, cleanup, fake.list())
		}
	}
	clock := &agentNameClock{}
	clock.stop.Store(true)
	fake := newAgentNameFake()
	if nameLaunchedAgent(agentNameTestLaunch(), fake, clock, time.Now()) || len(fake.list()) != 0 {
		t.Fatalf("stop before the first attempt asked %v", fake.list())
	}
}

// TestAgentNamingFinishReturnsTheOutcomeOfAnEndedWorkerOnly is native
// finish_returns_the_outcome_of_an_ended_thread_only and
// the_stop_signal_ends_a_wait: a stop ends the first wait at once, and a
// worker blocked past the bound gives no outcome.
func TestAgentNamingFinishReturnsTheOutcomeOfAnEndedWorkerOnly(t *testing.T) {
	fake := newAgentNameFake()
	naming := startAgentNamingWith(agentNameTestLaunch(), fake)
	begun := time.Now()
	if cleanup, ended := naming.finish(time.Second); cleanup || !ended || time.Since(begun) > 500*time.Millisecond {
		t.Fatalf("stopped in its first wait: cleanup %v ended %v after %v", cleanup, ended, time.Since(begun))
	}
	if len(fake.list()) != 0 {
		t.Fatalf("a stopped worker asked %v", fake.list())
	}

	release := make(chan struct{})
	defer close(release)
	blocked := newAgentNameFake()
	blocked.hook = func(int) { <-release }
	stop := agentNameStop{stop: make(chan struct{})}
	worker := &agentNaming{stop: stop, done: make(chan bool, 1)}
	go func() {
		worker.done <- nameLaunchedAgent(agentNameTestLaunch(), blocked, stop, time.Now().Add(-time.Minute))
	}()
	for len(blocked.list()) == 0 {
		time.Sleep(time.Millisecond)
	}
	if _, ended := worker.finish(50 * time.Millisecond); ended {
		t.Fatal("a worker blocked in a step gave an outcome")
	}
}
