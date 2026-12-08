//go:build darwin || linux

package channel

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

var (
	ErrRecoveryID             = errors.New("channel recovery requires UUID binding and generation")
	ErrEnrollmentChanged      = errors.New("channel enrollment changed")
	ErrEnrollmentLive         = errors.New("channel enrollment is live")
	ErrEnrollmentUnverifiable = errors.New("channel enrollment is unverifiable")
	ErrRecoveryFailed         = errors.New("channel recovery failed")
)

type EnrollmentState string

const (
	EnrollmentRunning      EnrollmentState = "running"
	EnrollmentUnverifiable EnrollmentState = "unverifiable"
	EnrollmentUnconfirmed  EnrollmentState = "unconfirmed"
	EnrollmentEnded        EnrollmentState = "ended"
)

type EnrollmentProcess struct {
	Role  string `json:"role"`
	PID   uint64 `json:"pid"`
	Start string `json:"start"`
	State string `json:"state"`
}

// EnrollmentReport describes what the record proves and what recovery would
// change. The recovery command is nil when the record cannot be recovered.
type EnrollmentReport struct {
	Driver             string              `json:"driver"`
	Record             string              `json:"record"`
	IdentityID         *string             `json:"identityId"`
	Generation         string              `json:"generation"`
	State              EnrollmentState     `json:"state"`
	Pane               *paneRecord         `json:"pane"`
	Processes          []EnrollmentProcess `json:"processes"`
	ForegroundRecorded bool                `json:"foregroundRecorded"`
	Verification       string              `json:"verification"`
	Removes            []string            `json:"removes"`
	Keeps              []string            `json:"keeps"`
	Recover            *string             `json:"recover"`
}

// RecoveryRefusal preserves the report observed before attempting recovery.
type RecoveryRefusal struct {
	Cause           error
	Report          *EnrollmentReport
	Path            string
	OtherGeneration bool
}

func (e *RecoveryRefusal) Error() string { return e.Cause.Error() }
func (e *RecoveryRefusal) Unwrap() error { return e.Cause }

type RecoveryResult struct {
	Report     *EnrollmentReport `json:"-"`
	BindingID  string            `json:"bindingId"`
	Generation string            `json:"generation"`
	Driver     string            `json:"driver,omitempty"`
	Recovered  bool              `json:"recovered"`
	Removed    []string          `json:"removed,omitempty"`
	Kept       *[]string         `json:"kept,omitempty"`
}

const recoveryBudget = 5 * time.Second

// InspectEnrollments reads the first-party enrollment records in registry order.
func InspectEnrollments(ctx context.Context, runner ports.Process, root home.Root, bindingID string) ([]EnrollmentReport, error) {
	if !core.ValidUUID(bindingID) {
		return nil, ErrRecoveryID
	}
	ctx, cancel := context.WithTimeout(ctx, recoveryBudget)
	defer cancel()
	reports := []EnrollmentReport{}
	for _, inspect := range []func(context.Context, ports.Process, home.Root, string) (*EnrollmentReport, error){inspectClaude, inspectCodex, inspectPi} {
		report, err := inspect(ctx, runner, root, bindingID)
		if err != nil {
			return nil, err
		}
		if report != nil {
			reports = append(reports, *report)
		}
	}
	return reports, nil
}

// RecoverEnrollment removes only the exact named generation. An exact outcome
// takes precedence over unreadable evidence from a different driver.
func RecoverEnrollment(ctx context.Context, runner ports.Process, root home.Root, bindingID, generation string) (RecoveryResult, error) {
	absent := RecoveryResult{BindingID: bindingID, Generation: generation}
	if !core.ValidUUID(bindingID) || !core.ValidUUID(generation) {
		return absent, ErrRecoveryID
	}
	ctx, cancel := context.WithTimeout(ctx, recoveryBudget)
	defer cancel()
	var invalid, other error
	for _, recover := range []func(context.Context, ports.Process, home.Root, string, string) (RecoveryResult, error){recoverClaude, recoverCodex, recoverPi} {
		result, err := recover(ctx, runner, root, bindingID, generation)
		var evidence *EvidenceError
		var refusal *RecoveryRefusal
		switch {
		case result.Recovered:
			return result, err
		case errors.As(err, &evidence):
			invalid = err
		case errors.As(err, &refusal) && refusal.OtherGeneration:
			other = err
		case err != nil:
			return result, err
		}
	}
	if invalid != nil {
		return absent, invalid
	}
	return absent, other
}

func recoveryRefusal(report *EnrollmentReport, generation string) *RecoveryRefusal {
	switch {
	case report.Generation != generation:
		return &RecoveryRefusal{Cause: ErrEnrollmentChanged, Report: report, OtherGeneration: true}
	case report.State == EnrollmentRunning:
		return &RecoveryRefusal{Cause: ErrEnrollmentLive, Report: report}
	case report.State == EnrollmentUnverifiable:
		return &RecoveryRefusal{Cause: ErrEnrollmentUnverifiable, Report: report}
	default:
		return nil
	}
}

// InspectClaude reads an exact enrollment and never creates the lock file.
func InspectClaude(ctx context.Context, runner ports.Process, root home.Root, bindingID string) (*EnrollmentReport, error) {
	if !core.ValidUUID(bindingID) {
		return nil, ErrRecoveryID
	}
	ctx, cancel := context.WithTimeout(ctx, evidenceBudget)
	defer cancel()
	return inspectClaude(ctx, runner, root, bindingID)
}

func inspectClaude(ctx context.Context, runner ports.Process, root home.Root, bindingID string) (*EnrollmentReport, error) {
	return inspectAt(ctx, runner, root, claudePlace(root), bindingID)
}

func inspectAt(ctx context.Context, runner ports.Process, root home.Root, place enrollmentPlace, bindingID string) (*EnrollmentReport, error) {
	dir, record, err := readEnrollment(root, place, bindingID, place.read)
	if dir != nil {
		defer dir.close()
	}
	if err != nil || record == nil {
		return nil, err
	}
	report := enrollmentReport(ctx, runner, place, dir, *record)
	return &report, nil
}

// RecoverClaude removes a named enrollment only after observing all of its
// recorded incarnations gone and comparing the entire record under the lock.
// Naming an unconfirmed generation certifies the caller checked its provider.
func RecoverClaude(ctx context.Context, runner ports.Process, root home.Root, bindingID, generation string) (RecoveryResult, error) {
	result := RecoveryResult{BindingID: bindingID, Generation: generation}
	if !core.ValidUUID(bindingID) || !core.ValidUUID(generation) {
		return result, ErrRecoveryID
	}
	ctx, cancel := context.WithTimeout(ctx, evidenceBudget)
	defer cancel()
	return recoverClaude(ctx, runner, root, bindingID, generation)
}

func recoverClaude(ctx context.Context, runner ports.Process, root home.Root, bindingID, generation string) (RecoveryResult, error) {
	return recoverAt(ctx, runner, root, claudePlace(root), bindingID, generation)
}

func recoverAt(ctx context.Context, runner ports.Process, root home.Root, place enrollmentPlace, bindingID, generation string) (RecoveryResult, error) {
	result := RecoveryResult{BindingID: bindingID, Generation: generation}
	dir, record, err := readEnrollment(root, place, bindingID, place.open)
	if dir != nil {
		defer dir.close()
	}
	if err != nil || record == nil {
		return result, err
	}
	report := enrollmentReport(ctx, runner, place, dir, *record)
	if refusal := recoveryRefusal(&report, generation); refusal != nil {
		return result, refusal
	}
	fail := func(cause error, path string) (RecoveryResult, error) {
		return result, &RecoveryRefusal{Cause: cause, Report: &report, Path: path}
	}
	lock, err := dir.lock(ctx)
	if err != nil {
		return fail(ErrRecoveryFailed, filepath.Join(place.base, lockName))
	}
	defer lock.Close()
	current, err := dir.readClaude(bindingID)
	if err != nil || current != nil && !sameRecord(*current, *record) {
		return fail(ErrEnrollmentChanged, report.Record)
	}
	if current == nil {
		return result, nil
	}
	if ctx.Err() != nil || checkPrivatePath(dir, place.base) != nil {
		return fail(ErrRecoveryFailed, report.Record)
	}
	// Remove the socket first so a failed unlink retains the evidence needed
	// for a retry. A regular file or symlink at the socket name stays put.
	removes, keeps, err := recoveryPaths(place, dir, bindingID)
	if err != nil {
		return fail(ErrRecoveryFailed, place.socket(bindingID))
	}
	if len(removes) > 1 {
		if err := sys.UnlinkEntry(dir.file, bindingID+".sock", false); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fail(ErrRecoveryFailed, place.socket(bindingID))
		}
	}
	if err := sys.UnlinkEntry(dir.file, bindingID+".json", false); err != nil {
		return fail(ErrRecoveryFailed, report.Record)
	}
	result.Driver, result.Recovered, result.Removed, result.Kept, result.Report = place.driver, true, removes, &keeps, &report
	return result, nil
}

func readEnrollment(root home.Root, place enrollmentPlace, bindingID string,
	open func(home.Root) (*channelDir, error),
) (*channelDir, *claudeRecord, error) {
	dir, err := open(root)
	if errors.Is(err, errNoChannelDirectory) || errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err == nil {
		record, readErr := dir.readClaude(bindingID)
		if readErr == nil {
			return dir, record, nil
		}
	}
	path, socket := place.record(bindingID), place.socket(bindingID)
	action := "a tool that preserves the non-UTF-8 bytes of its record and socket paths (no runnable command can name them)"
	if utf8.ValidString(path) && utf8.ValidString(socket) {
		action = "rm -- " + quotedRecoveryPath(path) + " " + quotedRecoveryPath(socket)
	}
	detail := fmt.Sprintf("It names no process that could be verified, so it cannot be recovered with `%s channel recover`. After confirming that the session it belonged to is gone, remove it with: %s.", flavor.Binary, action)
	return dir, nil, &EvidenceError{Fault: ChannelInvalidRecord, Path: path, Detail: detail}
}

// enrollmentPlace is one driver's record directory (native ClaudeChannel
// mechanics on channels or channels/pi).
type enrollmentPlace struct {
	driver string
	base   string
}

func claudePlace(root home.Root) enrollmentPlace {
	return enrollmentPlace{driver: "claude", base: ClaudeDirectory(root)}
}

func piPlace(root home.Root) enrollmentPlace {
	return enrollmentPlace{driver: "pi", base: piChannelDirectory(root)}
}

// open opens the place's existing record directory, owner-only all the way,
// for a caller that changes it.
func (p enrollmentPlace) open(root home.Root) (*channelDir, error) {
	if p.driver == "pi" {
		return openPiDir(root, false)
	}
	return openChannelDir(root, false)
}

// read opens the place's existing record directory for a reader: native's
// inspect (claude/channel/recovery.rs :23-30, read :95-112; Pi's is the
// same call on channels/pi, pi/channel.rs :114-120) reads the record by
// path and asks nothing of the channels directory's mode. Pi's own
// directory stays owner-only, as native makes it.
func (p enrollmentPlace) read(root home.Root) (*channelDir, error) {
	base, err := openChannelDirForRead(root)
	if err != nil || p.driver != "pi" {
		return base, err
	}
	defer base.close()
	return openPrivateChannelChild(base.root, piDirectory, false)
}

func (p enrollmentPlace) record(binding string) string { return filepath.Join(p.base, binding+".json") }
func (p enrollmentPlace) socket(binding string) string { return filepath.Join(p.base, binding+".sock") }

func quotedRecoveryPath(path string) string {
	return "'" + strings.ReplaceAll(path, "'", "'\\''") + "'"
}

func enrollmentLocation(pane *paneRecord) string {
	if pane == nil {
		return "its pane (the record names none)"
	}
	return fmt.Sprintf("pane %s on the tmux server at %s", pane.PaneID, pane.SocketPath)
}

func enrollmentReport(ctx context.Context, runner ports.Process, place enrollmentPlace, dir *channelDir, record claudeRecord) EnrollmentReport {
	report := EnrollmentReport{
		Driver: place.driver, Record: place.record(record.BindingID), Generation: record.Generation,
		Pane: record.Pane, ForegroundRecorded: record.foregroundRecorded(),
	}
	if record.IdentityID != "" {
		report.IdentityID = &record.IdentityID
	}
	observeEnrollment(ctx, runner, &report, record.processes())
	location := enrollmentLocation(report.Pane)
	report.Verification = fmt.Sprintf("Every process this enrollment recorded must be gone; TMT checks them itself. Recovery leaves %s and every process alone.", location)
	if !report.ForegroundRecorded {
		report.Verification = fmt.Sprintf("The launch ended before it recorded its provider process, so TMT cannot check it. Before recovering, confirm that no provider process started by launch owner %d (started %s) still runs in %s.",
			record.LaunchOwner.PID, record.LaunchOwner.Start, location)
	}
	var err error
	report.Removes, report.Keeps, err = recoveryPaths(place, dir, record.BindingID)
	if err != nil {
		report.Removes, report.Keeps = []string{report.Record}, []string{}
	}
	if ctx.Err() == nil && (report.State == EnrollmentEnded || report.State == EnrollmentUnconfirmed) {
		command := recoverCommand(record.BindingID, record.Generation)
		report.Recover = &command
	}
	return report
}

func observeEnrollment(ctx context.Context, runner ports.Process, report *EnrollmentReport, processes []recordedProcess) {
	report.State = EnrollmentEnded
	if !report.ForegroundRecorded {
		report.State = EnrollmentUnconfirmed
	}
	observer := runtime.Observer{Process: runner}
	for _, entry := range processes {
		state := "unobservable"
		switch observeRecorded(ctx, observer, entry.process) {
		case runtime.Alive, runtime.Suspended:
			state = "running"
			report.State = EnrollmentRunning
		case runtime.Gone:
			state = "gone"
		default:
			if report.State != EnrollmentRunning {
				report.State = EnrollmentUnverifiable
			}
		}
		report.Processes = append(report.Processes, EnrollmentProcess{Role: entry.role, PID: entry.process.PID, Start: entry.process.Start, State: state})
	}
}

func recoveryPaths(place enrollmentPlace, dir *channelDir, bindingID string) ([]string, []string, error) {
	removes := []string{place.record(bindingID)}
	keeps := []string{}
	info, err := dir.root.Lstat(bindingID + ".sock")
	if errors.Is(err, fs.ErrNotExist) {
		return removes, keeps, nil
	}
	if err != nil {
		return removes, keeps, err
	}
	if info.Mode()&fs.ModeSocket != 0 && sys.FileOwnedByEffectiveUser(info) {
		removes = append(removes, place.socket(bindingID))
	} else {
		keeps = append(keeps, place.socket(bindingID))
	}
	return removes, keeps, nil
}

func sameRecord(a, b claudeRecord) bool {
	return sameClaudeEnrollment(a, b) && sameProcess(a.Foreground, b.Foreground) && sameProcess(a.Claude, b.Claude)
}

func sameProcess(a, b *processRecord) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
