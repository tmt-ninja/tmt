//go:build darwin || linux

package channel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// CheckPaneEvidence applies both provider fences before any paste.
func CheckPaneEvidence(ctx context.Context, runner ports.Process, root home.Root, pane PaneAddress, binding core.BindingID) (PaneEvidence, error) {
	ctx, cancel := context.WithTimeout(ctx, evidenceBudget)
	defer cancel()
	claude, err := ClaudePaneEvidence(ctx, runner, root, pane, binding)
	if err != nil || claude.Enrolled {
		return claude, err
	}
	codex, err := codexPaneEvidence(ctx, runner, root, pane.record(), string(binding))
	codex.Skipped = append(claude.Skipped, codex.Skipped...)
	return codex, err
}

func codexPaneEvidence(ctx context.Context, runner ports.Process, root home.Root, pane paneRecord, binding string) (PaneEvidence, error) {
	path := filepath.Join(ClaudeDirectory(root), codexDirectory)
	var result PaneEvidence
	unknown := &EvidenceError{Fault: ChannelUnverifiable, Path: path}
	if ctx.Err() != nil {
		return result, unknown
	}
	dir, err := openCodexDir(root, false)
	if errors.Is(err, errNoChannelDirectory) || errors.Is(err, fs.ErrNotExist) {
		return result, nil
	}
	if err != nil {
		return result, unknown
	}
	defer dir.close()
	if !pane.complete() {
		return result, unknown
	}
	observer := runtime.Observer{Process: runner}
	for ctx.Err() == nil {
		names, readErr := dir.file.Readdirnames(32)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return result, unknown
		}
		for _, name := range names {
			if ctx.Err() != nil {
				return result, unknown
			}
			id, ok := strings.CutSuffix(name, ".json")
			if !ok || !core.ValidUUID(id) {
				continue
			}
			recordPath := filepath.Join(path, name)
			record, err := dir.readCodex(id)
			if err != nil || record == nil {
				if id == binding {
					// Native codex/pane.rs :67-68.
					return result, codexOwnRecordInvalid(recordPath, pane)
				}
				result.Skipped = append(result.Skipped, recordPath)
				continue
			}
			if record.Attribution == nil {
				if id == binding {
					return result, codexUnverified(recordPath, *record)
				}
				result.Skipped = append(result.Skipped, recordPath)
				continue
			}
			if record.Attribution.pane() != pane {
				continue
			}
			ended := record.Foreground.Process != nil
			for _, process := range record.processes() {
				switch observeRecorded(ctx, observer, process) {
				case runtime.Alive, runtime.Suspended:
					result.Enrolled, result.Record = true, recordPath
					return result, nil
				case runtime.Gone:
				default:
					ended = false
				}
			}
			if !ended {
				return result, codexUnverified(recordPath, *record)
			}
		}
		if errors.Is(readErr, io.EOF) {
			if ctx.Err() != nil || checkPrivatePath(dir, path) != nil {
				return result, unknown
			}
			return result, nil
		}
	}
	return result, unknown
}

// codexOwnRecordInvalid is native codex/pane.rs :67-68: the unreadable
// record of the pane's own binding.
func codexOwnRecordInvalid(path string, pane paneRecord) *EvidenceError {
	return &EvidenceError{Fault: ChannelInvalidRecord, Path: path, Detail: fmt.Sprintf(
		"Record %s belongs to this binding. Verify pane %s on server %s no longer runs the original foreground or owned app-server before removing only that named stale record. Recovery pastes nothing.",
		output.RustDebug(path), output.RustDebug(pane.PaneID), output.RustDebug(pane.ServerID))}
}

// codexUnverified carries native codex/record.rs recovery (:556-582) as the
// detail: the exact record, pane and foreground to verify and the command
// that recovers it. Guidance only; delivery never runs it.
func codexUnverified(path string, record codexRecord) *EvidenceError {
	pane := "the original pane (attribution is unavailable)"
	if attribution := record.Attribution; attribution != nil {
		pane = fmt.Sprintf("pane %s (pid %d) on server %s at %s", output.RustDebug(attribution.PaneID), attribution.PanePID,
			output.RustDebug(attribution.ServerID), output.RustDebug(attribution.SocketPath))
	}
	foreground := "the original foreground (its incarnation was not published)"
	if process := record.Foreground.Process; record.Foreground.State == "known" && process != nil {
		foreground = fmt.Sprintf("the original foreground pid %d start %s", process.PID, output.RustDebug(process.Start))
	}
	return &EvidenceError{Fault: ChannelUnverifiable, Path: path, Detail: fmt.Sprintf(
		"Enrollment record %s. Verify %s no longer runs the opted-in session, and that %s, the launch owner and the owned app-server are gone. "+
			"Only after verification, recover it with: %s. It refuses while a recorded process runs or cannot be observed, and sends or pastes nothing.",
		output.RustDebug(path), pane, foreground, recoverCommand(record.BindingID, record.Generation))}
}

func (a codexAttribution) pane() paneRecord {
	return paneRecord{
		Host: a.Host, ServerID: a.ServerID, SocketPath: a.SocketPath, ServerPID: a.Server.PID,
		ServerStartTime: a.Server.Start, PaneID: a.PaneID, PanePID: a.PanePID,
	}
}

func (r codexRecord) processes() []processRecord {
	processes := []processRecord{r.LaunchOwner}
	if r.Foreground.Process != nil {
		processes = append(processes, *r.Foreground.Process)
	}
	if r.Ready != nil {
		processes = append(processes, r.Ready.Server)
	} else if r.Fresh != nil {
		processes = append(processes, r.Fresh.Server)
	}
	return processes
}
