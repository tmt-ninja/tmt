//go:build darwin || linux

package channel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const evidenceBudget = 3 * time.Second

// PaneAddress is the fresh host evidence for a paste target, independent of
// whether storage still binds any identity to that pane.
type PaneAddress struct {
	Server  core.ServerEvidence
	PaneID  string
	PanePID uint64
}

func (p PaneAddress) record() paneRecord {
	return paneRecord{
		Host: p.Server.Host, ServerID: p.Server.ID, SocketPath: p.Server.Socket, ServerPID: p.Server.PID,
		ServerStartTime: p.Server.StartTime, PaneID: p.PaneID, PanePID: p.PanePID,
	}
}

// PaneEvidence describes the channel enrollment check at the paste boundary.
// Paste requires a nil error and Enrolled false.
type PaneEvidence struct {
	Enrolled bool
	Record   string
	Skipped  []string
}

type EvidenceError struct {
	Fault  SendFault
	Path   string
	Detail string
}

func (e *EvidenceError) Error() string {
	text := fmt.Sprintf("Channel evidence %s at %q.", e.Fault, e.Path)
	if e.Detail != "" {
		text += " " + e.Detail
	}
	return text
}

// ClaudePaneEvidence scans Claude's own record names. A live or unconfirmed
// launch still protects its pane after a binding is removed or replaced.
func ClaudePaneEvidence(ctx context.Context, runner ports.Process, root home.Root, pane PaneAddress, bindingID core.BindingID) (PaneEvidence, error) {
	var found PaneEvidence
	ctx, cancel := context.WithTimeout(ctx, evidenceBudget)
	defer cancel()
	unknown := func() (PaneEvidence, error) {
		return found, &EvidenceError{Fault: ChannelUnverifiable, Path: ClaudeDirectory(root)}
	}
	if ctx.Err() != nil {
		return unknown()
	}
	dir, err := openChannelDirForRead(root)
	if errors.Is(err, errNoChannelDirectory) {
		return found, nil
	}
	address := pane.record()
	if err != nil {
		return unknown()
	}
	defer dir.close()
	if !address.complete() {
		return unknown()
	}
	observer := runtime.Observer{Process: runner}
	for ctx.Err() == nil {
		names, readErr := dir.file.Readdirnames(32)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return unknown()
		}
		for _, name := range names {
			if ctx.Err() != nil {
				return unknown()
			}
			stem, ok := strings.CutSuffix(name, ".json")
			if !ok || !core.ValidUUID(stem) {
				continue
			}
			path := recordPath(root, stem)
			record, err := dir.readClaudeForSend(stem)
			if err != nil {
				if stem == string(bindingID) {
					return found, invalidRecord(root, stem)
				}
				found.Skipped = append(found.Skipped, path)
				continue
			}
			if record == nil {
				continue
			}
			if record.Pane == nil {
				found.Skipped = append(found.Skipped, path)
				continue
			}
			if *record.Pane != address {
				continue
			}
			for _, entry := range record.processes() {
				switch observeRecorded(ctx, observer, entry.process) {
				case runtime.Alive, runtime.Suspended:
					found.Enrolled = true
					found.Record = path
					return found, nil
				case runtime.Gone:
				default:
					return found, claudeUnobserved(path, stem, entry.process.PID)
				}
			}
			if !record.foregroundRecorded() {
				return found, claudeLaunchUnproven(path, stem, *record)
			}
		}
		if errors.Is(readErr, io.EOF) {
			if ctx.Err() != nil || checkChannelPathForRead(dir, root) != nil {
				return unknown()
			}
			return found, nil
		}
	}
	return unknown()
}

// claudeUnobserved is native claude/channel.rs :799-806.
func claudeUnobserved(path, stem string, pid uint64) *EvidenceError {
	return &EvidenceError{Fault: ChannelUnverifiable, Path: path, Detail: fmt.Sprintf(
		"Process %d of this pane's enrollment could not be observed. Retry; `%s` shows what the enrollment recorded.",
		pid, inspectCommand(stem))}
}

// claudeLaunchUnproven is native claude/channel.rs :811-822: the launcher
// died before it recorded the foreground, so nothing proves that the agent
// it may have started is gone.
func claudeLaunchUnproven(path, stem string, record claudeRecord) *EvidenceError {
	return &EvidenceError{Fault: ChannelUnverifiable, Path: path, Detail: fmt.Sprintf(
		"A `%s run --channel` launch in pane %s on the tmux server at %s ended before it recorded its agent process, so that agent cannot be proven gone. "+
			"After confirming that no agent started by launch owner %d (started %s) still runs in that pane, recover its enrollment with: %s. Nothing is pasted until then.",
		flavor.Binary, record.Pane.PaneID, record.Pane.SocketPath, record.LaunchOwner.PID, record.LaunchOwner.Start,
		recoverCommand(stem, record.Generation))}
}

func recordPath(root home.Root, binding string) string {
	return filepath.Join(ClaudeDirectory(root), binding+".json")
}

func inspectCommand(binding string) string {
	return flavor.Binary + " channel inspect --binding " + binding
}

func recoverCommand(binding, generation string) string {
	return flavor.Binary + " channel recover --binding " + binding + " --generation " + generation
}

func invalidRecord(root home.Root, binding string) *EvidenceError {
	// Native claude/channel.rs :768-772 with recovery (:703-713).
	return &EvidenceError{Fault: ChannelInvalidRecord, Path: recordPath(root, binding), Detail: fmt.Sprintf(
		"The enrollment record of this pane's own binding is unreadable. After confirming that the session it belonged to is gone, remove it with: %s.",
		removalAction(recordPath(root, binding), socketPath(root, binding)))}
}

// removalAction is native claude/channel.rs recovery (:703-713): the command
// that removes a record and its socket, or, for a path that is not exact
// UTF-8, guidance with no command, whose lossy text would name another file.
func removalAction(record, socket string) string {
	if !utf8.ValidString(record) || !utf8.ValidString(socket) {
		return "a tool that preserves the non-UTF-8 bytes of its record and socket paths (no runnable command can name them)"
	}
	return "rm -- " + quotedRecoveryPath(record) + " " + quotedRecoveryPath(socket)
}

type recordedProcess struct {
	role    string
	process processRecord
}

func (r claudeRecord) processes() []recordedProcess {
	processes := []recordedProcess{{"launchOwner", r.LaunchOwner}}
	if r.Foreground != nil {
		processes = append(processes, recordedProcess{"foreground", *r.Foreground})
	}
	if r.Claude != nil {
		processes = append(processes, recordedProcess{"provider", *r.Claude})
	}
	return processes
}

func (r claudeRecord) foregroundRecorded() bool {
	return r.Foreground != nil || r.Claude != nil
}

// observeRecorded also treats an exact stopped incarnation as present. The
// send path requires a running process and still uses processState.
func observeRecorded(ctx context.Context, observer runtime.Observer, process processRecord) runtime.State {
	expected := process.incarnation()
	if !expected.Valid() || ctx.Err() != nil {
		return runtime.Unknown
	}
	seen, err := observer.Observe(ctx, expected.PID)
	if err != nil || ctx.Err() != nil {
		return runtime.Unknown
	}
	if seen.State == runtime.Suspended && seen.Incarnation.Same(expected) {
		return runtime.Suspended
	}
	return seen.Match(expected)
}

// ChannelInactive is native ChannelFault::Inactive: a session in the pane has
// channel evidence that no active binding verifiably names.
const ChannelInactive SendFault = "inactive"

// Reason is native runtime/channel.rs ChannelFault::reason.
func (f SendFault) Reason() string {
	switch f {
	case ChannelMismatch:
		return "The channel record does not match this binding's runtime."
	case ChannelInvalidRecord:
		return "The channel record is unreadable."
	case ChannelUnverifiable:
		return "The channel record's launch owner could not be verified."
	case ChannelNotReady:
		return "The session opted into a message channel that is not ready."
	case ChannelUnreachable:
		return "The session opted into a message channel that is not reachable."
	case ChannelStale:
		return "The session's message-channel enrollment belongs to a launch that has ended. Relaunch the agent with `" + flavor.Binary + " run` (add `--channel` to use the channel again)."
	case ChannelInactive:
		return "A session in this pane opted into a message channel, but no active binding verifiably names it, so nothing is pasted to it. Relaunch it with `" + flavor.Binary + " run` (add `--channel` to use the channel again)."
	case ChannelRefused:
		return "The channel endpoint refused the message."
	case ChannelTooLarge:
		return "The message exceeds the channel frame limit."
	default:
		return "The channel outcome is unknown after the connection was made."
	}
}

// ErrorCode is native ChannelFault::error_code: the public code when this
// fault stops a talk to an opted-in session.
func (f SendFault) ErrorCode() string {
	switch f {
	case ChannelNotReady:
		return "CHANNEL_NOT_READY"
	case ChannelUnreachable:
		return "CHANNEL_UNREACHABLE"
	case ChannelStale:
		return "CHANNEL_ENROLLMENT_ENDED"
	default:
		return "DELIVERY_PREPARATION_FAILED"
	}
}

// Message is native EvidenceError::message: the reason with the driver's
// recovery text, or at least the record at fault.
func (e *EvidenceError) Message() string {
	text := e.Fault.Reason()
	switch {
	case e.Detail != "":
		text += " " + e.Detail
	case e.Path != "":
		text += " See " + e.Path + "."
	}
	return text
}
