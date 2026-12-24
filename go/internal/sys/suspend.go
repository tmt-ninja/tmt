//go:build darwin || linux

package sys

import (
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
)

// suspension counts the steps that a Ctrl-Z has to wait for.
var suspension = func() *struct {
	sync.Mutex
	free *sync.Cond
	held int
} {
	s := &struct {
		sync.Mutex
		free *sync.Cond
		held int
	}{}
	s.free = sync.NewCond(&s.Mutex)
	return s
}()

// HoldSuspend makes SuspendWhenFree wait until release. It is for a short step
// in which a stopped process would keep a lock that others wait for.
func HoldSuspend() (release func()) {
	suspension.Lock()
	suspension.held++
	suspension.Unlock()
	return func() {
		suspension.Lock()
		defer suspension.Unlock()
		if suspension.held--; suspension.held == 0 {
			suspension.free.Broadcast()
		}
	}
}

// CatchSuspend sends each Ctrl-Z to requests from now on. SuspendWhenFree has to
// answer it.
func CatchSuspend(requests chan<- os.Signal) { signal.Notify(requests, syscall.SIGTSTP) }

// SuspendWhenFree stops this process as an uncaught Ctrl-Z does, once nothing
// holds it, and returns after it was continued. No new hold begins meanwhile.
// Unlike SIGSTOP, the kernel drops this stop when no shell could continue it.
//
// start has to run its function beside this one: when macOS continues a process
// that has only just stopped, the thread that asked for the stop can stay in the
// kernel.
func SuspendWhenFree(requests chan<- os.Signal, start func(stop func())) {
	suspension.Lock()
	defer suspension.Unlock()
	for suspension.held > 0 {
		suspension.free.Wait()
	}
	continued := make(chan os.Signal, 1)
	signal.Notify(continued, ContinueSignal)
	defer signal.Stop(continued)
	// Go keeps its handler for a signal that was caught once, and then drops it.
	// Ignore takes the handler away, so that the next Notify installs it again.
	signal.Ignore(syscall.SIGTSTP)
	defer CatchSuspend(requests)
	if defaultAction(syscall.SIGTSTP) != nil {
		return
	}
	start(func() { _ = syscall.Kill(os.Getpid(), syscall.SIGTSTP) })
	// A stop that comes later than this is caught as a new Ctrl-Z.
	select {
	case <-continued:
	case <-time.After(50 * time.Millisecond):
	}
}
