package workspace

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"io/fs"

	"github.com/tmt-ninja/tmt/go/internal/adapters/config"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// CaptureHook is native workspace::capture_hook for an already admitted
// provider observation. A tmux store coalesces on the server incarnation, any
// other one on time alone, one attempt per period. A tmux or built-in store must
// exist; that of a host with a driver is made here. The caller bounds ctx (native min(deadline, now+budget)).
func CaptureHook(ctx context.Context, root home.Root, server core.ServerEvidence, nowMs uint64, client tmux.Client) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	builtin := server.Host == builtinStoreKey
	if !builtin && server.Host != "tmux" {
		return openDriverCapture(ctx, root, server.Host, server.Socket, &nowMs, client.Process)
	}
	if builtin {
		return publishBuiltinGated(ctx, root, func(store *publicationStore, due bool) (bool, error) {
			return store.admitPeriod(nowMs, due)
		}, func(ctx context.Context) (BuiltinSnapshot, error) {
			records, err := storage.ReadWorkspaceBuiltin(ctx, root)
			if err != nil {
				return BuiltinSnapshot{}, err
			}
			return observeBuiltinCapture(ctx, root, records)
		})
	}
	if server.ID == "" || server.PID == 0 || server.PID > 1<<31-1 {
		return false, ErrCaptureServerNotCurrent
	}
	enabled, err := config.WorkspaceCaptureEnabled(root)
	if err != nil || !enabled {
		return false, err
	}
	// Native `native(server_pid)`: the live incarnation now, not the stored one.
	starts, err := runtime.Observer{Process: client.Process}.ObserveStarts(ctx, []int{int(server.PID)})
	start := starts[int(server.PID)]
	if err != nil || !start.Valid() {
		return false, err
	}
	process := core.ProcessIncarnation{PID: server.PID, StartIdentity: start.Start}
	key := digestHex([]byte(server.Socket))
	if err := ensureWorkspaceStore(root, key); err != nil {
		return false, err
	}
	return captureRounds(ctx, root, key, false, func(ctx context.Context, store *publicationStore, due bool) (bool, error) {
		if admitted, err := store.admitCapture(process, nowMs, due); err != nil || !admitted {
			return false, err
		}
		previous, catalogue, err := store.previous(server.Socket)
		if err != nil {
			return false, err
		}
		expected := SnapshotServer{Socket: server.Socket, ID: &server.ID, Process: core.ProcessIncarnation{PID: server.PID}}
		snapshot, err := observeSnapshot(ctx, root, expected, &server, client)
		if err != nil {
			return false, err
		}
		if snapshot.Server.Process != process {
			return false, ErrCaptureServerChanged
		}
		if err := ctx.Err(); err != nil {
			return false, err
		}
		return store.commitCapture(snapshot, previous, catalogue)
	})
}

// periodAttempt is native capture.rs PeriodAttempt, the built-in store's
// ephemeral coalescing stamp in the same capture-attempt.json name.
type periodAttempt struct {
	Version     uint8   `json:"version"`
	AttemptedMs *uint64 `json:"attemptedAtMs"`
}

// admitPeriod is native admit_period: one attempt per period, and a backwards
// clock admits a fresh attempt.
func (s *publicationStore) admitPeriod(nowMs uint64, due bool) (bool, error) {
	data, err := readBoundedWorkspaceFile(s.directory, captureAttemptFile, 2048, errCaptureAttempt)
	if err == nil {
		var previous periodAttempt
		// Native admit_period reads the stamp as an editable document
		// (capture.rs:118), like admitCapture.
		data, err = editableDocument(data, errCaptureAttempt)
		if err != nil || json.Unmarshal(data, &previous, json.RejectUnknownMembers(true)) != nil ||
			previous.Version != 1 || previous.AttemptedMs == nil || !core.ValidJSSafeInteger(*previous.AttemptedMs) {
			return false, errCaptureAttempt
		}
		if !due && nowMs >= *previous.AttemptedMs && nowMs-*previous.AttemptedMs < capturePeriodMs {
			return false, nil
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	data, err = json.Marshal(periodAttempt{Version: 1, AttemptedMs: &nowMs})
	if err != nil {
		return false, err
	}
	return true, s.publishFile(captureAttemptFile, data, publishEphemeral)
}
