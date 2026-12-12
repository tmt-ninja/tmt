package extserve

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestBufferedAcceptWinsOverLaterEOFButNeverErasesShutdown(t *testing.T) {
	parent, worker := pair(t)
	var stop atomic.Bool
	handoff, failure := NewHandoff(testHandshake(10*time.Second, 10*time.Second), worker, &stop)
	if failure != nil {
		t.Fatal(failure)
	}
	if _, err := parent.Write([]byte{Accept}); err != nil {
		t.Fatal(err)
	}
	if err := parent.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if failure := handoff.Ready(map[string]string{"fixture": "ready"}); failure != nil {
		t.Fatal(failure)
	}
	if stop.Load() || handoff.monitor != nil || handoff.conn != nil {
		t.Fatalf("after an accepted handoff stop=%v monitor=%v conn=%v", stop.Load(), handoff.monitor != nil, handoff.conn != nil)
	}

	parent, worker = pair(t)
	var stopped atomic.Bool
	handoff, failure = NewHandoff(testHandshake(10*time.Second, 10*time.Second), worker, &stopped)
	if failure != nil {
		t.Fatal(failure)
	}
	if _, err := parent.Write([]byte{Accept}); err != nil {
		t.Fatal(err)
	}
	if !<-handoff.monitor {
		t.Fatal("the buffered accept was not read")
	}
	handoff.monitor = nil
	stopped.Store(true)
	handoff.Close()
	if !stopped.Load() {
		t.Fatal("finishing erased a real shutdown")
	}
}

func TestEOFCancelAndFailureWakeAndJoinTheOnlyMonitor(t *testing.T) {
	for _, command := range []int{-1, int(Cancel), 99} {
		parent, worker := pair(t)
		var stop atomic.Bool
		handoff, failure := NewHandoff(testHandshake(10*time.Second, 10*time.Second), worker, &stop)
		if failure != nil {
			t.Fatal(failure)
		}
		if command >= 0 {
			if _, err := parent.Write([]byte{byte(command)}); err != nil {
				t.Fatal(err)
			}
		}
		_ = parent.Close()
		if <-handoff.monitor {
			t.Fatalf("command %d accepted", command)
		}
		handoff.monitor = nil
		if !stop.Load() {
			t.Fatalf("command %d did not stop the worker", command)
		}
	}
	_, worker := pair(t)
	var stop atomic.Bool
	handoff, failure := NewHandoff(testHandshake(10*time.Second, 10*time.Second), worker, &stop)
	if failure != nil {
		t.Fatal(failure)
	}
	handoff.Close()
	if handoff.monitor != nil {
		t.Fatal("the monitor was not joined")
	}
}
