package process

import (
	"fmt"
	"os/exec"
	"time"
)

// OpenLink passes a private URL as one argument with all streams disconnected.
// A browser may remain open. Keep a waiter for the child after handoff.
func OpenLink(path, link string) error {
	cmd := exec.Command(path, link)
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if exit, ok := err.(*exec.ExitError); ok && exit.Exited() {
			return fmt.Errorf("%q exited with exit status: %d", path, exit.ExitCode())
		}
		return err
	case <-time.After(3 * time.Second):
		return nil
	}
}
