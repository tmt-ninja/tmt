package workspace

import (
	"context"
	"encoding/base64"
	json "encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/config"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// CaptureBudget is shared by the native-compatible bounded host observations.
const CaptureBudget = 200 * time.Millisecond
const capturePeriodMs = 30_000
const captureRecordLimit = 64
const captureAttemptFile = "capture-attempt.json"

var ErrCaptureServerNotCurrent = errors.New("Recorded workspace server is not current.")
var ErrCaptureServerChanged = errors.New("Recorded workspace server changed.")
var errCaptureAttempt = errors.New("Malformed workspace capture coordination.")

type CaptureReport struct {
	Attempted int            `json:"attempted"`
	Published int            `json:"published"`
	Skipped   int            `json:"skipped"`
	Reasons   map[string]int `json:"reasons,omitempty"`
}

// CaptureSocket takes one read-only topology observation from the given
// recorded incarnation. It verifies the recorded process before host IO.
type CaptureSocket func(context.Context, SnapshotServer) (Snapshot, error)

// CaptureTmuxEvent mirrors native workspace::capture_event for an exact
// bound server. It may establish the first generation for that socket.
func CaptureTmuxEvent(ctx context.Context, root home.Root, server core.ServerEvidence, client tmux.Client) (bool, error) {
	if server.Host != "tmux" || server.ID == "" || server.PID == 0 || server.StartTime == "" ||
		!filepath.IsAbs(server.Socket) || strings.ContainsRune(server.Socket, 0) {
		return false, ErrCaptureServerNotCurrent
	}
	return captureTmuxEvent(ctx, root, server.Socket, nil, func(ctx context.Context) (Snapshot, error) {
		expected := SnapshotServer{Socket: server.Socket, ID: &server.ID, Process: core.ProcessIncarnation{PID: server.PID}}
		return observeSnapshot(ctx, root, expected, &server, client)
	})
}

// CaptureTmuxCallerEvent admits the caller only through ancestry in the
// captured topology, as native tmux workspace_capture does.
func CaptureTmuxCallerEvent(ctx context.Context, root home.Root, socket, pane string, pid int, client tmux.Client) (bool, error) {
	return captureTmuxCaller(ctx, root, socket, pane, pid, nil, client)
}

// RefreshTmuxCaller captures only after the native global refresh interval.
func RefreshTmuxCaller(ctx context.Context, root home.Root, socket, pane string, pid int, nowMs uint64, client tmux.Client) (bool, error) {
	return captureTmuxCaller(ctx, root, socket, pane, pid, &nowMs, client)
}

func captureTmuxCaller(ctx context.Context, root home.Root, socket, pane string, pid int, commandAt *uint64, client tmux.Client) (bool, error) {
	if !filepath.IsAbs(socket) || strings.ContainsRune(socket, 0) || pane == "" || pid <= 0 {
		return false, ErrCaptureServerNotCurrent
	}
	return captureTmuxEvent(ctx, root, socket, commandAt, func(ctx context.Context) (Snapshot, error) {
		topology, err := client.WorkspaceTopology(ctx, socket)
		if err != nil {
			return Snapshot{}, err
		}
		return observeTopologySnapshot(ctx, root, topology, runtime.Observer{Process: client.Process}, nil, &workspaceCaller{pane, pid})
	})
}

func captureTmuxEvent(ctx context.Context, root home.Root, socket string, commandAt *uint64, observe func(context.Context) (Snapshot, error)) (bool, error) {
	enabled, intervalMs, err := config.WorkspaceCapturePolicy(root)
	if err != nil || !enabled || commandAt != nil && intervalMs == 0 {
		return false, err
	}
	if err := os.MkdirAll(root.Dir, 0700); err != nil {
		return false, err
	}
	key := storeKey(socket)
	if err := ensureWorkspaceStore(root, key); err != nil {
		return false, err
	}
	return captureRounds(ctx, root, key, commandAt == nil, func(ctx context.Context, store *publicationStore, due bool) (bool, error) {
		previous, catalogue, err := store.previous(socket)
		if err != nil {
			return false, err
		}
		// Native command_refresh_due uses a strict interval and refuses clock
		// rollback. A command without a previous snapshot is immediately due.
		if commandAt != nil && previous != nil && !due {
			last := previous.Snapshot.CapturedAtMs
			if *commandAt < last || *commandAt-last <= intervalMs {
				return false, nil
			}
		}
		if err := ctx.Err(); err != nil {
			return false, err
		}
		// The lock, the previous document and the due decision come first: the
		// budget bounds only the observation, so a slow disk never spends it.
		ctx, cancel := context.WithTimeout(ctx, CaptureBudget)
		defer cancel()
		snapshot, err := observe(ctx)
		if err != nil {
			return false, err
		}
		if err := ctx.Err(); err != nil {
			return false, err
		}
		return store.commitCapture(snapshot, previous, catalogue)
	})
}

// captureMissedFile says that an event found the publication lock held, so
// the capture in flight may not show what that event changed.
const captureMissedFile = "capture-missed"

// maxCaptureRounds bounds one process that captures for the events it held off.
const maxCaptureRounds = 5

// captureRounds runs one capture under the publication lock and never waits
// for it. An event that finds the lock held leaves a mark, and the holder
// captures again once it has let go: the event looks at the lock after it
// marked, and the holder at the mark after it unlocked, so one of them always
// takes the event's own state.
func captureRounds(ctx context.Context, root home.Root, key string, event bool,
	round func(ctx context.Context, store *publicationStore, due bool) (bool, error),
) (published bool, err error) {
	missed := filepath.Join(root.Dir, "workspace", key, captureMissedFile)
	for again := range maxCaptureRounds {
		store, err := openPublicationKey(root, key)
		if errors.Is(err, ErrSnapshotBusy) && event {
			if err := markCaptureMissed(root, key); err != nil {
				return published, err
			}
			store, err = openPublicationKey(root, key)
		}
		if errors.Is(err, ErrSnapshotBusy) {
			return published, nil
		}
		if err != nil {
			return published, err
		}
		// A mark also makes a coalesced capture due at once.
		due := store.takeMissed() || again > 0
		changed, err := round(ctx, store, due)
		store.close()
		if changed {
			finishMoves(ctx, root, key)
		}
		published = published || changed
		if err != nil {
			if event {
				// Left for the next capture: what changed is not saved yet. One
				// that only answers a mark does not put it back, or every hook on
				// a busy host would observe again at once.
				_ = markCaptureMissed(root, key)
			}
			return published, err
		}
		if _, err := os.Lstat(missed); err != nil || ctx.Err() != nil {
			return published, nil
		}
	}
	return published, nil
}

// takeMissed clears the mark before the capture that answers it.
func (s *publicationStore) takeMissed() bool { return s.root.Remove(captureMissedFile) == nil }

func markCaptureMissed(root home.Root, key string) error {
	directory, err := openStoreKey(root, key)
	if err != nil {
		return err
	}
	defer directory.Close()
	file, err := sys.OpenEntryNoFollow(directory, captureMissedFile, os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	return file.Close()
}

// PrepareDispatchMarker remembers a foreground extension across exec. Its
// returned cleanup is called only if exec returns to the same process.
func PrepareDispatchMarker(ctx context.Context, root home.Root, pane ports.PaneRef, pid int, name string, args []string, client tmux.Client) func() {
	return prepareDispatchMarker(ctx, root, pane, pid, name, args, client, sys.TerminalForeground)
}

// prepareDispatchMarker takes the terminal foreground check as native
// prepare_dispatch does (adapters/src/workspace.rs), so a test can answer it.
func prepareDispatchMarker(ctx context.Context, root home.Root, pane ports.PaneRef, pid int, name string, args []string,
	client tmux.Client, foreground func(tty string, pid int) bool,
) func() {
	if !foreground("/dev/tty", pid) {
		return nil
	}
	bounded, cancel := context.WithTimeout(ctx, CaptureBudget)
	defer cancel()
	enabled, err := config.WorkspaceCaptureEnabled(root)
	if err != nil || !enabled {
		return nil
	}
	tty, err := client.WorkspacePaneTTY(bounded, pane)
	if err != nil || !foreground(tty, pid) {
		return nil
	}
	process := runtime.Observer{Process: client.Process}
	starts, err := process.ObserveStarts(bounded, []int{pid})
	start := starts[pid]
	if err != nil || !start.Valid() {
		return nil
	}
	command := SnapshotCommand{Argv: append([]string{"tmt", name}, args...), Owner: core.ProcessIncarnation{PID: uint64(pid), StartIdentity: start.Start}}
	body, err := command.MarshalJSON()
	if err != nil || len(body) > 32*1024 {
		return nil
	}
	marker := base64.RawURLEncoding.EncodeToString(body)
	if decodeSnapshotCommandMarker(marker) == nil || client.SetWorkspaceCommand(bounded, pane, marker) != nil {
		return nil
	}
	return func() {
		cleanup := context.WithoutCancel(ctx)
		clear, finish := context.WithTimeout(cleanup, CaptureBudget)
		_ = client.ClearWorkspaceCommand(clear, pane, marker)
		finish()
		_, _ = CaptureTmuxCallerEvent(cleanup, root, pane.Server, pane.PaneID, pid, client)
	}
}

// CaptureRecorded scans only already recorded socket stores. One common
// deadline and a per-incarnation coalescing stamp bound repeated attempts.
func CaptureRecorded(ctx context.Context, root home.Root, nowMs uint64, capture CaptureSocket) (CaptureReport, error) {
	var report CaptureReport
	ctx, cancel := context.WithTimeout(ctx, CaptureBudget)
	defer cancel()

	directory, err := openWorkspaceDirectory(root)
	if errors.Is(err, fs.ErrNotExist) {
		return report, nil
	}
	if err != nil {
		return report, err
	}
	defer directory.Close()
	entries, err := directory.ReadDir(captureRecordLimit)
	if err != nil && !errors.Is(err, io.EOF) {
		return report, err
	}
	for _, entry := range entries {
		key := entry.Name()
		if !validGenerationID("g:" + key) {
			continue
		}
		if ctx.Err() != nil {
			report.count("deadline", false)
			continue
		}
		attempted, reason := captureRecordedStore(ctx, root, key, nowMs, capture)
		if attempted && reason == "" {
			finishMoves(ctx, root, key)
		}
		report.count(reason, attempted)
	}
	return report, nil
}

// upgradeCaptureBudget bounds the one save after an upgrade, over all hosts.
const upgradeCaptureBudget = 3 * time.Second

// CaptureAfterUpgrade saves every host that has a saved workspace once, with
// the program and the store of the new release, so a restart right after the
// upgrade does not restore what the older release saved. It names each host it
// could not save. The earlier snapshots stay, as after any other capture.
func CaptureAfterUpgrade(ctx context.Context, root home.Root, nowMs uint64, capture CaptureSocket, runner ports.Process) (unsaved []string) {
	ctx, cancel := context.WithTimeout(ctx, upgradeCaptureBudget)
	defer cancel()
	for _, socket := range RecordedSockets(root) {
		key := storeKey(socket)
		// The older release may have saved a moment ago; that is no reason to wait.
		if err := markCaptureMissed(root, key); err != nil {
			unsaved = append(unsaved, "tmux "+socket)
			continue
		}
		switch _, reason := captureRecordedStore(ctx, root, key, nowMs, capture); reason {
		case "", "unchanged":
		case "server_not_current", "server_changed": // The saved server is gone, so nothing of it runs.
		default:
			unsaved = append(unsaved, "tmux "+socket)
		}
	}
	for _, server := range RecordedServers(root) {
		if _, err := CaptureDriverEvent(ctx, root, server.Host, server.Socket, runner); err != nil && !errors.Is(err, ErrCaptureServerNotCurrent) {
			unsaved = append(unsaved, server.Host+" "+server.Socket)
		}
	}
	store, err := openStoreKey(root, builtinStoreKey)
	if errors.Is(err, fs.ErrNotExist) {
		return unsaved
	}
	if err == nil {
		err = store.Close()
	}
	if err == nil {
		_, err = CaptureBuiltinEvent(ctx, root)
	}
	if err != nil {
		unsaved = append(unsaved, "built-in")
	}
	return unsaved
}

func (r *CaptureReport) count(reason string, attempted bool) {
	if attempted {
		r.Attempted++
	} else {
		r.Skipped++
	}
	if reason == "" {
		r.Published++
		return
	}
	if r.Reasons == nil {
		r.Reasons = make(map[string]int)
	}
	r.Reasons[reason]++
}

func captureRecordedStore(ctx context.Context, root home.Root, key string, nowMs uint64, capture CaptureSocket) (attempted bool, reason string) {
	store, err := openPublicationKey(root, key)
	if errors.Is(err, ErrSnapshotBusy) {
		return false, "busy"
	}
	if err != nil {
		return false, "refused"
	}
	missed := store.takeMissed()
	defer func() {
		if missed && !attempted {
			_ = markCaptureMissed(root, key)
		}
		store.close()
	}()
	previous, catalogue, err := store.previous("")
	if err != nil || previous == nil {
		return false, "refused"
	}
	server := previous.Snapshot.Server
	if server.Host != "" || digestHex([]byte(server.Socket)) != key {
		return false, "refused"
	}
	if ctx.Err() != nil {
		return false, "deadline"
	}
	admitted, err := store.admitCapture(server.Process, nowMs, missed)
	if err != nil {
		return false, "refused"
	}
	if !admitted {
		return false, "not_due"
	}
	if capture == nil {
		return true, "failed"
	}
	snapshot, err := capture(ctx, server)
	if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
		return true, "deadline"
	}
	if errors.Is(err, ErrCaptureServerNotCurrent) {
		return true, "server_not_current"
	}
	if errors.Is(err, ErrCaptureServerChanged) {
		return true, "server_changed"
	}
	if err != nil {
		return true, "failed"
	}
	if !sameSnapshotServer(server, snapshot.Server) {
		return true, "server_changed"
	}
	published, err := store.commitCapture(snapshot, previous, catalogue)
	if err != nil {
		return true, "failed"
	}
	if !published {
		return true, "unchanged"
	}
	return true, ""
}

func sameSnapshotServer(a, b SnapshotServer) bool {
	if a.Host != b.Host || a.Socket != b.Socket || a.Process != b.Process {
		return false
	}
	if a.ID == nil || b.ID == nil {
		return a.ID == b.ID
	}
	return *a.ID == *b.ID
}

type captureAttempt struct {
	Version     uint8   `json:"version"`
	PID         uint64  `json:"pid"`
	Start       string  `json:"start"`
	AttemptedMs *uint64 `json:"attemptedAtMs"`
}

// admitCapture coalesces attempts on one incarnation; a missed event is due at once.
func (s *publicationStore) admitCapture(process core.ProcessIncarnation, nowMs uint64, due bool) (bool, error) {
	data, err := readBoundedWorkspaceFile(s.directory, captureAttemptFile, 2048, errCaptureAttempt)
	if err == nil {
		var previous captureAttempt
		data, err = editableDocument(data, errCaptureAttempt)
		if err != nil || json.Unmarshal(data, &previous, json.RejectUnknownMembers(true)) != nil ||
			previous.Version != 1 || previous.AttemptedMs == nil || !core.ValidJSSafeInteger(*previous.AttemptedMs) ||
			!validSnapshotProcess(core.ProcessIncarnation{PID: previous.PID, StartIdentity: previous.Start}) {
			return false, errCaptureAttempt
		}
		if !due && previous.PID == process.PID && previous.Start == process.StartIdentity &&
			nowMs >= *previous.AttemptedMs && nowMs-*previous.AttemptedMs < capturePeriodMs {
			return false, nil
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	attempt := captureAttempt{Version: 1, PID: process.PID, Start: process.StartIdentity, AttemptedMs: &nowMs}
	data, err = json.Marshal(attempt)
	if err != nil {
		return false, err
	}
	return true, s.publishFile(captureAttemptFile, data, publishEphemeral)
}
