//go:build darwin || linux

package channel

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// ReplyNoticeEnrollment is the passive addressed and pane evidence used before
// queueing or pasting a reply notice. Presence never authorizes a channel send.
func ReplyNoticeEnrollment(ctx context.Context, runner ports.Process, root home.Root, pane PaneAddress, binding core.BindingID) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, evidenceBudget)
	defer cancel()
	path := ClaudeDirectory(root)
	unknown := &EvidenceError{Fault: ChannelUnverifiable, Path: path}
	if ctx.Err() != nil || !filepath.IsAbs(path) || !core.ValidUUID(string(binding)) {
		return false, unknown
	}
	dir, err := sys.OpenReadOnlyNoFollow(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, unknown
	}
	defer dir.Close()
	opened, err := dir.Stat()
	if err != nil || !opened.IsDir() {
		return false, unknown
	}
	enrolled, err := replyNoticeClaudeEvidence(ctx, runner, dir, root, pane.record(), binding)
	if err != nil || enrolled {
		return enrolled, err
	}
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(opened, current) {
		return false, unknown
	}

	// A shared Claude directory may be readable without a Codex directory.
	// Existing Codex records retain their own addressed and pane checks.
	if _, err := os.Lstat(filepath.Join(path, codexDirectory)); errors.Is(err, fs.ErrNotExist) {
		if ctx.Err() == nil {
			return false, nil
		}
		return false, unknown
	} else if err != nil {
		return false, unknown
	}
	enrolled, err = CodexEnrolled(root, binding)
	if err != nil || enrolled {
		return enrolled, err
	}
	evidence, err := codexPaneEvidence(ctx, runner, root, pane.record(), string(binding))
	return evidence.Enrolled, err
}

func replyNoticeClaudeEvidence(ctx context.Context, runner ports.Process, dir *os.File, root home.Root, address paneRecord, binding core.BindingID) (bool, error) {
	path := ClaudeDirectory(root)
	unknown := &EvidenceError{Fault: ChannelUnverifiable, Path: path}
	if !address.complete() {
		return false, unknown
	}
	// Native reply_notice.rs:29–51 selects addressed enrollment before scanning
	// pane-attributed records, including a legacy record without a pane.
	record, err := readReplyNoticeClaudeRecord(dir, string(binding))
	if err != nil {
		return false, invalidRecord(root, string(binding))
	}
	if record != nil {
		return true, nil
	}
	observer := runtime.Observer{Process: runner}
	for ctx.Err() == nil {
		names, readErr := dir.Readdirnames(32)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return false, unknown
		}
		for _, name := range names {
			if ctx.Err() != nil {
				return false, unknown
			}
			stem, ok := strings.CutSuffix(name, ".json")
			if !ok || !core.ValidUUID(stem) {
				continue
			}
			record, err := readReplyNoticeClaudeRecord(dir, stem)
			if err != nil && stem == string(binding) {
				return false, invalidRecord(root, stem)
			}
			if err != nil || record == nil {
				continue
			}
			if stem == string(binding) {
				return true, nil
			}
			if record.Pane == nil || *record.Pane != address {
				continue
			}
			enrolled, resolved := replyNoticeClaudeLaunch(ctx, observer, *record)
			if !resolved {
				return false, &EvidenceError{Fault: ChannelUnverifiable, Path: recordPath(root, stem)}
			}
			if enrolled {
				return true, nil
			}
		}
		if errors.Is(readErr, io.EOF) && ctx.Err() == nil {
			return false, nil
		}
	}
	return false, unknown
}

// Native drivers/claude/channel.rs:734–825 compares process identity only after
// matching the pane. A legacy plain timestamp is not exact live evidence, and
// a matching pane with no recorded foreground remains unresolved.
func replyNoticeClaudeLaunch(ctx context.Context, observer runtime.Observer, record claudeRecord) (enrolled, resolved bool) {
	for _, entry := range record.processes() {
		recorded := entry.process
		seen, err := observer.Observe(ctx, int(recorded.PID))
		if err != nil || ctx.Err() != nil {
			return false, false
		}
		switch seen.State {
		case runtime.Alive, runtime.Suspended:
			if uint64(seen.Incarnation.PID) == recorded.PID && seen.Incarnation.Start == recorded.Start {
				return true, true
			}
		case runtime.Gone:
		default:
			return false, false
		}
	}
	return false, record.foregroundRecorded()
}

// Native drivers/claude/channel.rs:1094–1113 reads a bounded regular file
// without following its final component. It does not require mode 0600.
func readReplyNoticeClaudeRecord(dir *os.File, binding string) (*claudeRecord, error) {
	file, err := sys.OpenEntryNoFollow(dir, binding+".json", os.O_RDONLY, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, ErrEnrollment
	}
	data, err := io.ReadAll(io.LimitReader(file, recordLimit+1))
	if err != nil || len(data) > recordLimit || !utf8.Valid(data) {
		return nil, ErrEnrollment
	}
	return decodeClaudeRecord(data, binding)
}
