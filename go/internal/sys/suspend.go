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
	due  bool // a Ctrl-Z waits for the steps that run
} {
	s := &struct {
		sync.Mutex
		free *sync.Cond
		held int
		due  bool
	}{}
	s.free = sync.NewCond(&s.Mutex)
	return s
}()

// HoldSuspend makes SuspendWhenFree wait until release. It is for a short step
// in which a stopped process would keep a lock that others wait for. Holds nest;
// a first one waits for a Ctrl-Z that is due, so steps in a row cannot put it off.
func HoldSuspend() (release func()) {
	suspension.Lock()
	for suspension.due && suspension.held == 0 {
		suspension.free.Wait()
	}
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

// CatchSuspend catches Ctrl-Z from now on. next waits for one, and SuspendWhenFree
// has to answer it. CatchSuspend returns nil where this process was started to
// ignore Ctrl-Z. Nothing else in the process may catch SIGTSTP.
func CatchSuspend() (next func() bool) {
	next, err := catchSuspend()
	if err != nil {
		return nil
	}
	return next
}

// SuspendWhenFree stops this process as an uncaught Ctrl-Z does, once nothing
// holds it, and returns after it was continued. No new hold begins meanwhile.
// Unlike SIGSTOP, the kernel drops this stop when no shell could continue it.
func SuspendWhenFree() {
	suspension.Lock()
	defer suspension.Unlock()
	suspension.due = true
	defer func() {
		suspension.due = false
		suspension.free.Broadcast()
	}()
	for suspension.held > 0 {
		suspension.free.Wait()
	}
	// Go holds this lock while it starts a program. A program that is started
	// while the default action is set could stop before it runs, or ignore
	// Ctrl-Z for good.
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	continued := make(chan os.Signal, 1)
	signal.Notify(continued, ContinueSignal)
	defer signal.Stop(continued)
	defer recatchSuspend()
	if uncatchSuspend() != nil || syscall.Kill(os.Getpid(), syscall.SIGTSTP) != nil {
		return
	}
	// The stop can land on another thread after kill returns. One that comes
	// later still is caught again, and is the next request.
	select {
	case <-continued:
	case <-time.After(50 * time.Millisecond):
	}
}
