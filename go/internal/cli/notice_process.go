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

// noticeWorkerStartLimit ends a worker that hangs before it is ready. The
// command that started it may be gone, so the worker applies it to itself.
const noticeWorkerStartLimit = 30 * time.Second

var errNoticeWorkerLate = errors.New("notice worker is still starting")

// noticeWorkerProblem is the warning's word for a failed start: a late worker
// may still do its work.
func noticeWorkerProblem(err error) string {
	if errors.Is(err, errNoticeWorkerLate) {
		return "unconfirmed"
	}
	return "unavailable"
}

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

// startNoticeWorker waits a bounded time for the exact child to acknowledge its
// startup. A child that exits or answers wrongly is killed and reaped. One that
// is only late is left running: it is finite and its work has a durable claim.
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
	startup, cancel := context.WithTimeout(ctx, 3*time.Second)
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
	process.StartInNewSession(cmd)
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
		return errNoticeWorkerLate
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if err != nil {
		return fmt.Errorf("notice worker did not acknowledge startup: %w", err)
	}
	return errors.New("invalid notice worker acknowledgment")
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
