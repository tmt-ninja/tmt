//go:build darwin || linux

package channel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// PiReceiptWindow is native drivers/pi/channel.rs receipt_window: an enrolled
// Pi binding reserves this long before dispatch, and its driver requires the
// same deadline before it submits a correlated request.
const PiReceiptWindow = 30 * time.Second

const piDirectory = "pi"

var errInvalidPiRecord = errors.New("invalid Pi channel record")

func piChannelDirectory(root home.Root) string {
	return filepath.Join(root.Dir, channelDirectory, piDirectory)
}

// readPiRecord is native claude/channel.rs read_record on the Pi directory:
// one no-follow open of a bounded regular file. A missing record is absent;
// anything unreadable or outside the record schema is invalid.
func readPiRecord(directory, bindingID string) (*claudeRecord, error) {
	file, err := sys.OpenReadOnlyNoFollow(filepath.Join(directory, bindingID+".json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errInvalidPiRecord
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, errInvalidPiRecord
	}
	data, err := io.ReadAll(io.LimitReader(file, recordLimit+1))
	if err != nil || len(data) > recordLimit {
		return nil, errInvalidPiRecord
	}
	return decodePiRecord(data)
}

// decodePiRecord accepts the native Record serde shape (deny_unknown_fields);
// send, not the reader, judges its values.
func decodePiRecord(data []byte) (*claudeRecord, error) {
	object, err := strictObject(data, "version", "bindingId", "identityId", "generation", "launchOwner", "pane", "foreground", "claude")
	if err != nil {
		return nil, errInvalidPiRecord
	}
	// Option fields (identityId, pane, foreground, claude) may be absent or
	// null; every other field is required and non-null.
	if !requiredFields(object, "version", "bindingId", "generation", "launchOwner") {
		return nil, errInvalidPiRecord
	}
	for _, key := range []string{"launchOwner", "foreground", "claude"} {
		if raw := object[key]; raw != nil && !isNull(raw) {
			fields, err := strictObject(raw, "pid", "start")
			if err != nil || !requiredFields(fields, "pid", "start") {
				return nil, errInvalidPiRecord
			}
		}
	}
	if pane := object["pane"]; pane != nil && !isNull(pane) {
		names := []string{"host", "serverId", "socketPath", "serverPid", "serverStartTime", "paneId", "panePid"}
		fields, err := strictObject(pane, names...)
		if err != nil || !requiredFields(fields, names...) {
			return nil, errInvalidPiRecord
		}
	}
	var record claudeRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return nil, errInvalidPiRecord
	}
	return &record, nil
}

func isNull(raw json.RawMessage) bool { return bytes.Equal(raw, []byte("null")) }

func requiredFields(object map[string]json.RawMessage, names ...string) bool {
	for _, name := range names {
		if raw := object[name]; raw == nil || isNull(raw) {
			return false
		}
	}
	return true
}

// PiNeedsReceiptWindow is native needs_receipt_window. A stale record for
// another independently verified launch is ignored by send and by the pane
// guard, so that launch keeps its ordinary paste.
func PiNeedsReceiptWindow(ctx context.Context, runner ports.Process, root home.Root, binding *core.Binding) bool {
	if binding == nil {
		return false
	}
	record, err := readPiRecord(piChannelDirectory(root), string(binding.ID))
	if err != nil {
		return true
	}
	if record == nil {
		return false
	}
	owner := binding.Session.LaunchOwner
	if owner == nil {
		return true
	}
	recorded := record.LaunchOwner.incarnation()
	same := recorded.Valid() && recorded.Same(runtime.Incarnation{PID: int(owner.PID), Start: owner.StartIdentity})
	return same || piLiveness(ctx, runner, *owner) != runtime.Alive
}

// piLiveness is native claude/channel.rs liveness for one recorded process.
func piLiveness(ctx context.Context, runner ports.Process, process core.ProcessIncarnation) runtime.State {
	return observeRecorded(ctx, runtime.Observer{Process: runner}, storedProcess(process))
}
