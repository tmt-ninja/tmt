package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

const noticeWorkerReady = 'R'

const (
	// noticeStartWait is how long the starting command waits for a worker's
	// acknowledgment.
	noticeStartWait = 3 * time.Second
	// noticeStartupLimit is how long a worker may take to become ready before
	// it exits by itself, whether or not anyone still waits for it.
	noticeStartupLimit = time.Minute
)

// errNoticeWorkerSlow is a worker that is alive but not ready yet. It keeps
// starting and does its work, or ends at noticeStartupLimit.
var errNoticeWorkerSlow = fmt.Errorf("notice worker not ready within %s; it is still starting and gives up after %s",
	noticeStartWait, noticeStartupLimit)

func requestObserverLog(id core.RequestID) (string, error) {
	value, prefixed := strings.CutPrefix(string(id), "req_")
	if !prefixed || !core.ValidUUID(value) {
		return "", errors.New("invalid request observer ID")
	}
	return filepath.Join("request-observers", string(id)+".log"), nil
}

func replyNoticeWorkerLog(id string) (string, error) {
	if !noticeLogID(id) {
		return "", errors.New("invalid reply worker log ID")
	}
	return filepath.Join("reply-notice-workers", id+".log"), nil
}

func noticeLogID(id string) bool {
	if len(id) != 36 {
		return false
	}
	for i := range len(id) {
		c := id[i]
		if c != '-' && !(c >= '0' && c <= '9') && !(c >= 'a' && c <= 'f') && !(c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

func generatedNoticeLogName(name string, observer bool) bool {
	id, ok := strings.CutSuffix(name, ".log")
	if observer && ok {
		id, ok = strings.CutPrefix(id, "req_")
	}
	return ok && noticeLogID(id)
}

// startNoticeWorker waits a bounded time for the child's acknowledgment. A
// child that exits or answers wrongly is broken and is reaped here. A child
// that has not answered yet counts as slow: it may outlive the invocation, and
// bounds its own startup. Broken and slow both return an error.
func startNoticeWorker(ctx context.Context, root home.Root, relativeLog string, args ...string) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	dir, err := os.OpenRoot(root.Dir)
	if err != nil {
		return err
	}
	defer dir.Close()
	parent := filepath.Dir(relativeLog)
	if err := dir.MkdirAll(parent, 0700); err != nil {
		return err
	}
	process.PruneDetachedLogs(dir, parent, func(name string) bool {
		return generatedNoticeLogName(name, parent == "request-observers")
	})
	log, err := dir.OpenFile(relativeLog, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer log.Close()

	reader, writer, err := os.Pipe()
	if err != nil {
		return err
	}
	defer reader.Close()
	defer writer.Close()
	startup, cancel := context.WithTimeout(ctx, noticeStartWait)
	defer cancel()
	deadline, _ := startup.Deadline()
	if err := reader.SetReadDeadline(deadline); err != nil {
		return err
	}
	stop := context.AfterFunc(startup, func() { _ = reader.SetReadDeadline(time.Now()) })
	defer stop()
	if err := startup.Err(); err != nil {
		return err
	}
	cmd := exec.Command(executable, args...)
	cmd.Env = invoke.OverlayEnv(os.Environ(), []string{flavor.EnvHome + "=" + root.Dir})
	cmd.Stdout, cmd.Stderr = writer, log
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = writer.Close()
	var ready [1]byte
	_, err = io.ReadFull(reader, ready[:])
	if err == nil && ready[0] == noticeWorkerReady {
		go func() { _ = cmd.Wait() }()
		return nil
	}
	if errors.Is(err, os.ErrDeadlineExceeded) {
		go func() { _ = cmd.Wait() }()
		return errNoticeWorkerSlow
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if err != nil {
		return fmt.Errorf("notice worker did not acknowledge startup: %w", err)
	}
	return errors.New("invalid notice worker acknowledgment")
}

// noticeStartup is a worker's side of the startup handshake. The first write
// is the acknowledgment: it ends the startup limit, and it succeeds also when
// the starting command has already stopped waiting.
type noticeStartup struct {
	reader io.Writer
	limit  *time.Timer
}

func (s noticeStartup) Write(p []byte) (int, error) {
	s.limit.Stop()
	// A failed write means nobody reads any more; the work still stands.
	_, _ = s.reader.Write(p)
	return len(p), nil
}

// A normally completed worker removes only the file already open as its
// diagnostics. A crash or an unacknowledged worker keeps that log.
func discardNoticeLog(root home.Root, relativeLog string, stderr *os.File) error {
	dir, err := os.OpenRoot(root.Dir)
	if err != nil {
		return err
	}
	defer dir.Close()
	original, err := stderr.Stat()
	if err != nil {
		return err
	}
	current, err := dir.Lstat(relativeLog)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !current.Mode().IsRegular() || !os.SameFile(current, original) {
		return err
	}
	return dir.Remove(relativeLog)
}
