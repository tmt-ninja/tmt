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
	"syscall"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const hookDrainReserve = 100 * time.Millisecond
const hookDrainLimit = 64

var errHookCapturesRemain = errors.New("additional hook captures remain for the flusher")

func (app application) publishHookCapture(ctx context.Context, root home.Root, event core.HookCaptureEvent) (core.HookPublication, error) {
	ctx, cancel := context.WithTimeout(ctx, hookBudget)
	defer cancel()
	deadline, _ := ctx.Deadline()
	queue, err := storage.OpenHookQueue(ctx, root, min(500*time.Millisecond, max(0, time.Until(deadline))))
	if err != nil {
		return core.HookPublication{Status: core.HookPublicationUnpublished}, err
	}
	defer queue.Close()
	publication, err := queue.Enqueue(ctx, event)
	if publication.Status == core.HookPublicationQueued {
		// Startup is advisory after the queue has durably accepted the event.
		app.startHookFlusher(ctx, root, queue)
	}
	return publication, err
}

func (app application) drainHookCapturesBeforeSnapshot(ctx context.Context, root home.Root, store ports.CaptureStore) error {
	ctx, cancel := context.WithTimeout(ctx, hookBudget)
	defer cancel()
	return app.drainHookCaptures(ctx, root, nil, hookDrainReserve, store.CommitCapture)
}

func (app application) drainHookCapturesForDigest(ctx context.Context, root home.Root, store ports.CaptureStore, identity core.IdentityID) error {
	ctx, cancel := context.WithTimeout(ctx, hookBudget)
	defer cancel()
	deadline, _ := ctx.Deadline()
	drainDeadline := deadline.Add(-hookDrainReserve)
	ctx, cancelDrain := context.WithDeadline(ctx, drainDeadline)
	defer cancelDrain()
	commit := store.CommitCapture
	if current, ok := store.(*storage.Storage); ok {
		commit = current.CommitCaptureWithin
	}
	return app.drainHookCaptures(ctx, root, &identity, max(0, time.Until(drainDeadline)), commit)
}

func (app application) drainHookCaptures(ctx context.Context, root home.Root, identity *core.IdentityID, wait time.Duration, commit func(context.Context, core.HookCaptureEvent) (core.HookCaptureReceipt, error)) error {
	if pending, err := storage.HookQueueHasPending(ctx, root); !pending {
		return err
	}
	queue, err := storage.OpenHookQueue(ctx, root, wait)
	if errors.Is(err, storage.ErrHookQueueUnavailable) {
		return nil
	}
	if err != nil {
		return err
	}
	defer queue.Close()

	// These are independent transactions. A crash after commit but before mark
	// leaves the same event available through its durable receipt.
	for count := 0; ; count++ {
		entry, err := queue.NextUncommitted(ctx, identity)
		if err != nil {
			return err
		}
		if entry == nil {
			break
		}
		if count == hookDrainLimit {
			app.startHookFlusher(ctx, root, queue)
			return errHookCapturesRemain
		}
		if _, err := commit(ctx, entry.Event); err != nil {
			return err
		}
		if err := queue.MarkCommitted(ctx, entry.Event.ID); err != nil {
			return err
		}
	}
	if identity != nil {
		other, err := queue.NextUncommitted(ctx, nil)
		if err != nil {
			return err
		}
		if other != nil {
			app.startHookFlusher(ctx, root, queue)
		}
	}
	return nil
}

func (app application) startHookFlusher(ctx context.Context, root home.Root, queue ports.HookQueue) {
	executable := app.hookFlusherExecutable
	if !filepath.IsAbs(executable) || ctx.Err() != nil {
		return
	}
	userHome, err := invoke.UserHomeDir()
	if err != nil {
		return
	}
	configured, err := home.Resolve(invoke.LookupEnv, userHome)
	if err != nil || configured != root {
		return
	}
	claim, acquired, err := queue.TryClaim(ctx)
	if err == nil && !acquired {
		return
	}
	if err == nil {
		err = claim.Close()
	}
	if ctx.Err() != nil {
		return
	}

	dir, openErr := os.OpenRoot(root.Dir)
	if openErr != nil {
		return
	}
	defer dir.Close()
	process.PruneDetachedLogs(dir, ".", func(name string) bool {
		id, prefix := strings.CutPrefix(name, "hook-flush-")
		id, suffix := strings.CutSuffix(id, ".log")
		return prefix && suffix && noticeLogID(id)
	})
	id := talkUUID()
	log, openErr := dir.OpenFile(hookFlushLog(id), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if openErr != nil {
		return
	}
	defer log.Close()
	if err != nil {
		writeHookFlusherStartFailure(log, "claim", err)
		return
	}
	if err := spawnHookFlusher(ctx, executable, id, log); err != nil {
		writeHookFlusherStartFailure(log, "spawn", err)
	}
}

// Native hook_queue/worker.rs writes the error kind, never a path or an
// OS-rendered error string, to the retained startup log.
func writeHookFlusherStartFailure(log io.Writer, stage string, err error) {
	kind := "Other"
	switch {
	case errors.Is(err, os.ErrNotExist):
		kind = "NotFound"
	case errors.Is(err, os.ErrPermission):
		kind = "PermissionDenied"
	case errors.Is(err, os.ErrExist):
		kind = "AlreadyExists"
	case errors.Is(err, syscall.EINVAL), errors.Is(err, os.ErrInvalid):
		kind = "InvalidInput"
	case errors.Is(err, syscall.ENOTDIR):
		kind = "NotADirectory"
	case errors.Is(err, syscall.EISDIR):
		kind = "IsADirectory"
	case errors.Is(err, syscall.EINTR), errors.Is(err, context.Canceled):
		kind = "Interrupted"
	case errors.Is(err, syscall.ENOSPC):
		kind = "StorageFull"
	case errors.Is(err, syscall.EAGAIN):
		kind = "WouldBlock"
	case errors.Is(err, syscall.ETIMEDOUT), errors.Is(err, os.ErrDeadlineExceeded), errors.Is(err, context.DeadlineExceeded):
		kind = "TimedOut"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		kind = "UnexpectedEof"
	}
	fmt.Fprintf(log, "hook_flush_start=unconfirmed stage=%s queue_publication=accepted error_kind=%s\n", stage, kind)
}

func spawnHookFlusher(ctx context.Context, executable, id string, log *os.File) error {
	reader, writer, err := os.Pipe()
	if err != nil {
		return err
	}
	defer reader.Close()
	defer writer.Close()
	deadline, _ := ctx.Deadline()
	if err := reader.SetReadDeadline(deadline); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = reader.SetReadDeadline(time.Now()) })
	defer stop()
	if err := ctx.Err(); err != nil {
		return err
	}
	cmd := exec.Command(executable, "__flush", id)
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
	// This direct, unreaped child has no descendants before acknowledging.
	// Kill only that child and arrange a reap even if its exit is delayed.
	_ = cmd.Process.Kill()
	go func() { _ = cmd.Wait() }()
	if err != nil {
		return err
	}
	return errors.New("invalid hook flusher readiness")
}
