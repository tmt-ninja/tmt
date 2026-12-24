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
// answer it. It reports false where this process was started to ignore Ctrl-Z.
func CatchSuspend(requests chan<- os.Signal) bool {
	if ignored, err := signalAction(syscall.SIGTSTP, false); err != nil || ignored {
		return false
	}
	signal.Notify(requests, syscall.SIGTSTP)
	return true
}

// SuspendWhenFree stops this process as an uncaught Ctrl-Z does, once nothing
// holds it, and returns after it was continued. No new hold begins meanwhile.
// Unlike SIGSTOP, the kernel drops this stop when no shell could continue it.
func SuspendWhenFree(requests chan<- os.Signal) {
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
	// No program starts in between: it would ignore Ctrl-Z for good.
	syscall.ForkLock.RLock()
	signal.Ignore(syscall.SIGTSTP)
	_, err := signalAction(syscall.SIGTSTP, true)
	syscall.ForkLock.RUnlock()
	defer signal.Notify(requests, syscall.SIGTSTP)
	if err != nil || syscall.Kill(os.Getpid(), syscall.SIGTSTP) != nil {
		return
	}
	// The stop can land on another thread just after kill returns.
	select {
	case <-continued:
	case <-time.After(50 * time.Millisecond):
	}
}
