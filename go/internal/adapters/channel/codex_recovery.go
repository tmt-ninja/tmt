//go:build darwin || linux

package channel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

func inspectCodex(ctx context.Context, runner ports.Process, root home.Root, bindingID string) (*EnrollmentReport, error) {
	dir, record, err := readCodexEnrollment(root, bindingID)
	if dir != nil {
		defer dir.close()
	}
	if err != nil || record == nil {
		return nil, err
	}
	report, _ := codexEnrollmentReport(ctx, runner, dir, root, *record)
	return &report, nil
}

func readCodexEnrollment(root home.Root, bindingID string) (*channelDir, *codexRecord, error) {
	dir, err := openCodexDir(root, false)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errNoChannelDirectory) {
		return nil, nil, nil
	}
	if err == nil {
		record, readErr := dir.readCodex(bindingID)
		if readErr == nil {
			return dir, record, nil
		}
	}
	path := filepath.Join(ClaudeDirectory(root), codexDirectory, bindingID+".json")
	action := "remove only this record with a tool that preserves its non-UTF-8 path"
	if utf8.ValidString(path) {
		action = "remove only this record with: rm -- " + quotedRecoveryPath(path)
	}
	detail := fmt.Sprintf("It names no process that could be verified, so it cannot be recovered with `%s channel recover`. After confirming that the session it belonged to, its foreground and its app-server are gone, %s.", flavor.Binary, action)
	return dir, nil, &EvidenceError{Fault: ChannelInvalidRecord, Path: path, Detail: detail}
}

func codexEnrollmentReport(ctx context.Context, runner ports.Process, dir *channelDir, root home.Root, record codexRecord) (EnrollmentReport, bool) {
	base := filepath.Join(ClaudeDirectory(root), codexDirectory)
	report := EnrollmentReport{
		Driver: "codex", Record: filepath.Join(base, record.BindingID+".json"), Generation: record.Generation,
		ForegroundRecorded: record.Foreground.Process != nil, Keeps: []string{},
	}
	if a := record.Attribution; a != nil {
		pane := a.pane()
		report.Pane, report.IdentityID = &pane, &a.IdentityID
	}
	processes := []recordedProcess{{"launchOwner", record.LaunchOwner}}
	if report.ForegroundRecorded {
		processes = append(processes, recordedProcess{"foreground", *record.Foreground.Process})
	}
	if record.Ready != nil {
		processes = append(processes, recordedProcess{"endpoint", record.Ready.Server})
	} else if record.Fresh != nil {
		processes = append(processes, recordedProcess{"endpoint", record.Fresh.Server})
	}
	observeEnrollment(ctx, runner, &report, processes)
	location := enrollmentLocation(report.Pane)
	report.Verification = fmt.Sprintf("Every process this enrollment recorded must be gone; TMT checks them itself. Recovery leaves %s and every process alone.", location)
	if !report.ForegroundRecorded {
		report.Verification = fmt.Sprintf("The launch ended before it recorded its Codex foreground, so TMT cannot check it. Before recovering, confirm that no Codex started by launch owner %d (started %s) still runs in %s.", record.LaunchOwner.PID, record.LaunchOwner.Start, location)
	}
	endpoint := record.Ready != nil || record.Fresh != nil
	if !endpoint {
		report.Verification += " Its app-server was never recorded, so its generation directory is left in place."
	}
	report.Removes = []string{report.Record}
	path := filepath.Join(base, record.Generation)
	_, err := dir.root.Lstat(record.Generation)
	gone := report.State == EnrollmentEnded || report.State == EnrollmentUnconfirmed
	proven := err == nil && endpoint && gone
	if proven {
		report.Removes = append(report.Removes, filepath.Join(path, codexCapabilityFile), filepath.Join(path, codexServerLog), path)
	} else if err == nil {
		report.Keeps = append(report.Keeps, path)
	}
	if gone && ctx.Err() == nil {
		command := recoverCommand(record.BindingID, record.Generation)
		report.Recover = &command
	}
	return report, proven
}

func recoverCodex(ctx context.Context, runner ports.Process, root home.Root, bindingID, generation string) (RecoveryResult, error) {
	result := RecoveryResult{BindingID: bindingID, Generation: generation}
	dir, record, err := readCodexEnrollment(root, bindingID)
	if dir != nil {
		defer dir.close()
	}
	if err != nil || record == nil {
		return result, err
	}
	report, proven := codexEnrollmentReport(ctx, runner, dir, root, *record)
	if refusal := recoveryRefusal(&report, generation); refusal != nil {
		return result, refusal
	}
	fail := func(cause error, path string) (RecoveryResult, error) {
		return result, &RecoveryRefusal{Cause: cause, Path: path, Report: &report}
	}
	lock, err := dir.lockNamed(ctx, bindingID+".lock")
	if err != nil {
		return fail(ErrRecoveryFailed, report.Record)
	}
	defer lock.Close()
	current, err := dir.readCodex(bindingID)
	if err != nil {
		return fail(ErrRecoveryFailed, report.Record)
	}
	if current == nil {
		return result, nil
	}
	if !reflect.DeepEqual(current, record) {
		return fail(ErrEnrollmentChanged, report.Record)
	}
	if ctx.Err() != nil || checkPrivatePath(dir, filepath.Dir(report.Record)) != nil {
		return fail(ErrRecoveryFailed, report.Record)
	}
	removed, kept := []string{report.Record}, report.Keeps
	if proven {
		files, remaining, failed := cleanCodexRecovery(ctx, dir, generation, filepath.Join(filepath.Dir(report.Record), generation))
		if failed != "" {
			return fail(ErrRecoveryFailed, failed)
		}
		removed, kept = append(removed, files...), remaining
	}
	if ctx.Err() != nil || sys.UnlinkEntry(dir.file, bindingID+".json", false) != nil || dir.file.Sync() != nil {
		return fail(ErrRecoveryFailed, report.Record)
	}
	result.Driver, result.Recovered, result.Removed, result.Kept, result.Report = "codex", true, removed, &kept, &report
	return result, nil
}

// cleanCodexRecovery follows native codex/recovery.rs::clean_with. It unlinks
// only known regular files and attempts rmdir only on the exact empty root.
func cleanCodexRecovery(ctx context.Context, parent *channelDir, name, path string) (removed, kept []string, failed string) {
	kept = []string{}
	info, err := parent.root.Lstat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, kept, ""
	case err != nil:
		return nil, nil, path
	case !info.IsDir() || !sys.FileOwnedByEffectiveUser(info):
		return nil, []string{path}, ""
	}
	dir, err := parent.root.OpenRoot(name)
	if err != nil {
		return nil, nil, path
	}
	defer dir.Close()
	fd, err := dir.Open(".")
	if err != nil {
		return nil, nil, path
	}
	defer fd.Close()
	current, err := fd.Stat()
	if err != nil || !os.SameFile(info, current) {
		return nil, nil, path
	}
	for _, file := range []string{codexCapabilityFile, codexServerLog} {
		child := filepath.Join(path, file)
		info, err := dir.Lstat(file)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return nil, nil, child
		case !info.Mode().IsRegular() || !sys.FileOwnedByEffectiveUser(info):
			kept = append(kept, child)
		default:
			if ctx.Err() != nil || sys.UnlinkEntry(fd, file, false) != nil {
				return nil, nil, child
			}
			removed = append(removed, child)
		}
	}
	knownKept := len(kept)
	for {
		if ctx.Err() != nil {
			return nil, nil, path
		}
		names, err := fd.Readdirnames(64)
		for _, child := range names {
			full := filepath.Join(path, child)
			if !slices.Contains(kept[:knownKept], full) {
				kept = append(kept, full)
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				return removed, append(kept, path), ""
			}
			break
		}
	}
	current, err = parent.root.Lstat(name)
	if len(kept) == 0 && err == nil && os.SameFile(info, current) && sys.UnlinkEntry(parent.file, name, true) == nil {
		return append(removed, path), kept, ""
	}
	return removed, append(kept, path), ""
}
