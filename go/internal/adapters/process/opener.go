package process

import (
	"os/exec"
	"time"
)

// OpenLink passes a private URL as one argument with all streams disconnected.
// A browser may remain open. Keep a waiter for the child after handoff.
func OpenLink(path, link string) bool {
	cmd := exec.Command(path, link)
	if cmd.Start() != nil {
		return false
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err == nil
	case <-time.After(3 * time.Second):
		return true
	}
}
