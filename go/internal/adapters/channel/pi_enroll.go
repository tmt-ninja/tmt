//go:build darwin || linux

package channel

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// piChannelExtension is native drivers/pi/channel-extension.mjs, byte for byte.
//
//go:embed pi-channel-extension.mjs
var piChannelExtension []byte

const (
	piChannelVersion       = "1.6.1"
	piChannelExtensionName = "channel-v1.mjs"
)

var (
	// ErrPathTooLong means the Pi socket path for a binding would not fit.
	ErrPathTooLong = errors.New("channel socket path is too long")
	// ErrUnattributed means the launch's pane cannot be identified.
	ErrUnattributed = errors.New("channel enrollment pane is unattributed")
)

// PiVersionError is native ChannelError::ProviderVersion with the found text.
type PiVersionError struct{ Found string }

func (e *PiVersionError) Error() string { return ErrProviderVersion.Error() + ": " + e.Found }
func (e *PiVersionError) Unwrap() error { return ErrProviderVersion }

// PreflightPi is native PiChannel preflight after the caller has checked the
// interactive launch: the socket path must fit and Pi must report exactly the
// supported version.
func PreflightPi(ctx context.Context, runner ports.Process, root home.Root, command ports.ProcessSpec) error {
	if !piSocketFits(root) {
		return ErrPathTooLong
	}
	version, err := providerVersion(ctx, runner, command)
	if err != nil {
		return err
	}
	if version != piChannelVersion {
		return &PiVersionError{Found: version}
	}
	return nil
}

func piSocketFits(root home.Root) bool {
	directory := piChannelDirectory(root)
	return filepath.IsAbs(directory) && len(filepath.Join(directory, strings.Repeat("0", 36)+".sock")) <= maxUnixSocketPath
}

// PiEnrollment is one verified interactive Pi launch opting in to the channel.
type PiEnrollment struct {
	Root          home.Root
	Identity      core.Identity
	Binding       core.Binding
	Probe         core.EndpointProbe
	LaunchOwner   core.ProcessIncarnation
	Command       ports.ProcessSpec
	ResumeSession string
}

// PiLease holds one launch's Pi enrollment (native claude/channel.rs Lease on
// channels/pi with the Pi environment and extension argument).
type PiLease struct {
	root     home.Root
	key      claudeRecord
	observer runtime.Observer
	command  ports.ProcessSpec
}

// EnrollPi is native PiChannel enroll: install the channel extension, acquire
// the record lease, and return the command that loads the extension with its
// socket, generation and resume session.
func EnrollPi(ctx context.Context, runner ports.Process, in PiEnrollment) (*PiLease, error) {
	evidence, pane := core.EvaluateBinding(in.Identity, &in.Binding, in.Probe)
	if evidence != core.BindingActive || pane == nil || pane.Incarnation == nil || in.Binding.PaneIncarnation == nil ||
		*pane.Incarnation != *in.Binding.PaneIncarnation {
		return nil, fmt.Errorf("%w: binding or pane is unverified", ErrEnrollment)
	}
	if !piSocketFits(in.Root) {
		return nil, ErrPathTooLong
	}
	paneAddress := recordedPane(in.Binding)
	if !paneAddress.complete() {
		return nil, ErrUnattributed
	}
	record := claudeRecord{
		Version: 1, BindingID: string(in.Binding.ID), IdentityID: string(in.Identity.ID), Generation: launchGeneration(),
		LaunchOwner: storedProcess(in.LaunchOwner), Pane: &paneAddress,
	}
	if record.IdentityID == "" || !record.valid(record.BindingID) || !record.LaunchOwner.incarnation().Valid() {
		return nil, ErrEnrollment
	}
	dir, err := openPiDir(in.Root, true)
	if err != nil {
		return nil, errors.Join(ErrEnrollment, err)
	}
	defer dir.close()
	if !piExtensionCurrent(dir) {
		if err := dir.writeRaw(piChannelExtensionName, piChannelExtension); err != nil {
			return nil, errors.Join(ErrEnrollment, err)
		}
	}
	lock, err := dir.lock(ctx)
	if err != nil {
		return nil, errors.Join(ErrEnrollment, err)
	}
	defer lock.Close()
	observer := runtime.Observer{Process: runner}
	old, err := dir.readClaude(record.BindingID)
	if err != nil {
		return nil, ErrOccupied
	}
	if old != nil && old.LaunchOwner != record.LaunchOwner && !old.endedFor(ctx, observer, *record.Pane) {
		return nil, ErrOccupied
	}
	if err := ctx.Err(); err != nil {
		return nil, errors.Join(ErrEnrollment, err)
	}
	if err := dir.writeClaude(record); err != nil {
		return nil, errors.Join(ErrEnrollment, err)
	}
	command := in.Command
	directory := piChannelDirectory(in.Root)
	command.Env = append(command.Env,
		"TMT_PI_CHANNEL_SOCKET="+filepath.Join(directory, record.BindingID+".sock"),
		"TMT_PI_CHANNEL_GENERATION="+record.Generation,
		"TMT_PI_CHANNEL_RESUME="+in.ResumeSession)
	command.Args = append(append([]string(nil), command.Args...), "--extension", filepath.Join(directory, piChannelExtensionName))
	return &PiLease{root: in.Root, key: record, observer: observer, command: command}, nil
}

func (l *PiLease) Command() ports.ProcessSpec { return l.command }

// ForegroundStarted records the spawned foreground under the lock, only while
// the record still carries this launch's generation and owner.
func (l *PiLease) ForegroundStarted(ctx context.Context, child core.ProcessIncarnation) error {
	observed := storedProcess(child)
	if !observed.incarnation().Valid() {
		return ErrEnrollment
	}
	return l.withRecord(ctx, func(dir *channelDir, record *claudeRecord) error {
		record.Foreground = &observed
		return dir.writeClaude(*record)
	})
}

// Withdraw is native Lease withdraw: the launcher calls it only for a launch
// that never spawned or whose child was reaped.
func (l *PiLease) Withdraw(ctx context.Context) error {
	return l.withRecord(ctx, func(dir *channelDir, record *claudeRecord) error {
		if record.Claude != nil && processState(ctx, l.observer, *record.Claude) != runtime.Gone {
			return ErrOccupied
		}
		if err := dir.root.Remove(record.BindingID + ".sock"); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return dir.root.Remove(record.BindingID + ".json")
	})
}

func (l *PiLease) withRecord(ctx context.Context, change func(*channelDir, *claudeRecord) error) error {
	return withLeaseRecord(ctx, func() (*channelDir, error) { return openPiDir(l.root, false) }, l.key, change)
}

// openPiDir opens channels/pi, both owner-only.
func openPiDir(root home.Root, create bool) (*channelDir, error) {
	base, err := openChannelDir(root, create)
	if err != nil {
		return nil, err
	}
	defer base.close()
	return openPrivateChannelChild(base.root, piDirectory, create)
}

// piExtensionCurrent is native extension_up_to_date: an owner-only 0600
// regular file whose bytes are the embedded extension.
func piExtensionCurrent(dir *channelDir) bool {
	file, err := sys.OpenEntryNoFollow(dir.file, piChannelExtensionName, os.O_RDONLY, 0)
	if err != nil {
		return false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || !sys.FileOwnedByEffectiveUser(info) {
		return false
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(len(piChannelExtension))+1))
	return err == nil && bytes.Equal(data, piChannelExtension)
}

// writeRaw replaces name with private bytes through a fresh sibling.
func (dir *channelDir) writeRaw(name string, data []byte) error {
	var nonce [16]byte
	rand.Read(nonce[:])
	pending := fmt.Sprintf(".pi-%x", nonce)
	file, err := sys.OpenEntryNoFollow(dir.file, pending, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer dir.root.Remove(pending)
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := dir.root.Rename(pending, name); err != nil {
		return err
	}
	return dir.file.Sync()
}

// inspectPi is native PiChannel inspect: ClaudeChannel inspect on channels/pi.
func inspectPi(ctx context.Context, runner ports.Process, root home.Root, bindingID string) (*EnrollmentReport, error) {
	dir, err := openPiDir(root, false)
	if errors.Is(err, errNoChannelDirectory) || errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	place := enrollmentPlace{driver: "pi", base: piChannelDirectory(root)}
	var record *claudeRecord
	if err == nil {
		defer dir.close()
		record, err = dir.readClaude(bindingID)
	}
	if err != nil {
		return nil, &EvidenceError{Fault: ChannelInvalidRecord, Path: place.record(bindingID),
			Detail: "It names no process that could be verified. After confirming that the session it belonged to is gone, remove it with: rm -- " +
				quotedRecoveryPath(place.record(bindingID)) + " " + quotedRecoveryPath(place.socket(bindingID)) + "."}
	}
	if record == nil {
		return nil, nil
	}
	report := enrollmentReport(ctx, runner, place, dir, *record)
	// Pi recovery is not ported yet; name no recover command for it.
	report.Recover = nil
	return &report, nil
}
