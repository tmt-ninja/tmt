//go:build darwin || linux

package sys

import (
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"golang.org/x/sys/unix"
)

// NewDetachedSession makes the calling child a new session and process group
// leader and detaches it from its inherited controlling terminal.
func NewDetachedSession() error {
	_, err := unix.Setsid()
	return err
}

// StartInNewSession makes cmd start as the leader of its own session, so no
// signal to the caller's process group reaches it, not even before its main.
func StartInNewSession(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

// LeadsSession reports whether this process already leads its session.
func LeadsSession() bool {
	sid, err := unix.Getsid(0)
	return err == nil && sid == os.Getpid()
}

// SurviveClosedOutput turns a write to a closed stdout or stderr into an
// error. It catches SIGPIPE rather than ignoring it, so children keep the
// default disposition.
func SurviveClosedOutput() {
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
}
