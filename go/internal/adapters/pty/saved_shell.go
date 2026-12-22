//go:build darwin || linux

package pty

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

type SavedShellView struct {
	ID      string
	Socket  string
	Busy    bool
	Process runtime.Incarnation
}

// LockSavedShellOperation matches the native cross-process lock for
// reservation, recovery and removal. It is held outside SQLite writers.
func LockSavedShellOperation(ctx context.Context, root home.Root) (*os.File, error) {
	return lockPTYOperation(ctx, root, "open-savedshell.lock", true)
}

func NewSavedShellID() string {
	var nonce [16]byte
	rand.Read(nonce[:])
	nonce[6] = nonce[6]&0x0f | 0x40
	nonce[8] = nonce[8]&0x3f | 0x80
	return "saved_" + hex.EncodeToString(nonce[:])
}

func validSavedShellSocket(root home.Root, owner, id string) (string, error) {
	path := auxiliarySocket(root, id)
	if !filepath.IsAbs(root.Dir) || !validTerminalOwner(owner) || !IsSavedShellID(id) || len(path) > 100 {
		return "", ErrTerminalUnverified
	}
	return path, nil
}

// ObserveSavedShell returns nil only when both the endpoint and prior
// supervisor are conclusively absent.
func ObserveSavedShell(ctx context.Context, root home.Root, owner, id string, expected *runtime.Incarnation) (*SavedShellView, error) {
	ctx, cancel := context.WithTimeout(ctx, auxiliaryActionBudget)
	defer cancel()
	client, view, err := connectSavedShell(ctx, root, owner, id, expected)
	if client != nil {
		_ = client.Close()
	}
	return view, err
}

func connectSavedShell(ctx context.Context, root home.Root, owner, id string, expected *runtime.Incarnation) (*TerminalConnection, *SavedShellView, error) {
	path, err := validSavedShellSocket(root, owner, id)
	if err != nil || expected != nil && !expected.Valid() {
		return nil, nil, ErrTerminalUnverified
	}
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		if savedShellAbsent(ctx, root, id, path, expected) {
			return nil, nil, nil
		}
		return nil, nil, ErrTerminalUnverified
	} else if err != nil {
		return nil, nil, err
	}
	var pid uint64
	if expected != nil {
		pid = uint64(expected.PID)
	}
	client, err := connectAuxiliary(ctx, path, pid)
	if err != nil {
		return nil, nil, err
	}
	var view SavedShellView
	err = client.withDeadline(ctx, func() error {
		report, err := client.control(ptyprotocol.Control{Tag: ptyprotocol.ControlTerminal})
		if err != nil {
			return err
		}
		if report.Tag != ptyprotocol.ReplyTerminal || report.Owner != owner {
			return ErrTerminalUnverified
		}
		state, err := client.control(ptyprotocol.Control{Tag: ptyprotocol.ControlInspect})
		if err != nil {
			return err
		}
		if state.Tag != ptyprotocol.ReplyState || state.Ended != nil ||
			uint64(state.SupervisorPID) != client.peerPID {
			return ErrTerminalUnverified
		}
		observed, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, int(state.SupervisorPID))
		if err != nil || observed.State != runtime.Alive || !observed.Incarnation.Valid() ||
			expected != nil && !observed.Incarnation.Same(*expected) {
			return ErrTerminalUnverified
		}
		view = SavedShellView{ID: id, Socket: path, Busy: report.Busy, Process: observed.Incarnation}
		return nil
	})
	if err != nil {
		_ = client.Close()
		return nil, nil, err
	}
	return client, &view, nil
}

func savedShellAbsent(ctx context.Context, root home.Root, id, path string, expected *runtime.Incarnation) bool {
	if expected != nil {
		return savedSupervisorGone(ctx, *expected)
	}
	// With the operation lock held, a free per-supervisor lock and the
	// still-absent socket prove an unconfirmed reservation has no holder.
	lock, err := lockPTYOperation(ctx, root, id+".lock", false)
	if err != nil {
		return false
	}
	defer lock.Close()
	_, err = os.Lstat(path)
	return errors.Is(err, os.ErrNotExist)
}

func savedSupervisorGone(ctx context.Context, expected runtime.Incarnation) bool {
	observed, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, expected.PID)
	return err == nil && observed.Match(expected) == runtime.Gone
}

// StartSavedShell starts the exact reserved supervisor. Once startup has
// been attempted, all failures retain the reservation for later recovery.
func StartSavedShell(ctx context.Context, root home.Root, executable, owner, id, directory string, shell []string) (*SavedShellView, error) {
	path, err := validSavedShellSocket(root, owner, id)
	if err != nil || !filepath.IsAbs(executable) || !filepath.IsAbs(directory) || len(shell) == 0 {
		return nil, &LaunchNotStarted{Cause: os.ErrInvalid}
	}
	logName := id + ".startup.log"
	dir, log, err := createMemberStartupLog(root, logName)
	if err != nil {
		return nil, &LaunchNotStarted{Cause: err}
	}
	defer dir.Close()
	defer log.Close()
	info, err := log.Stat()
	if err != nil {
		return nil, &LaunchNotStarted{Cause: err}
	}
	defer func() { _ = removeMemberEntry(dir, logName, info) }()
	created := strconv.FormatUint(uint64(max(time.Now().UnixMilli(), 0)), 10)
	argv := append([]string{"__pty-serve", "--terminal-owner", owner, "--created-ms", created,
		"--terminal-directory", directory, filepath.Dir(path), id, "80", "24"}, shell...)
	cmd := exec.Command(executable, argv...)
	cmd.Env = invoke.OverlayEnv(os.Environ(), []string{flavor.EnvHome + "=" + root.Dir})
	cmd.Stderr = log
	if err := startAcknowledgedMember(ctx, cmd); err != nil {
		return nil, err
	}
	defer func() { go func() { _ = cmd.Wait() }() }()
	view, err := ObserveSavedShell(ctx, root, owner, id, nil)
	if err != nil {
		return nil, err
	}
	if view == nil || view.Process.PID != cmd.Process.Pid {
		return nil, ErrTerminalUnverified
	}
	return view, nil
}

func CloseSavedShell(ctx context.Context, root home.Root, owner, id string, expected *runtime.Incarnation, force bool) error {
	ctx, cancel := context.WithTimeout(ctx, auxiliaryActionBudget)
	defer cancel()
	client, view, err := connectSavedShell(ctx, root, owner, id, expected)
	if err != nil || view == nil {
		return err
	}
	defer client.Close()
	if view.Busy && !force {
		return ErrAuxiliaryBusy
	}
	if err := closeAuxiliaryPeer(ctx, client, view.Socket); err != nil {
		return err
	}
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		if savedSupervisorGone(ctx, view.Process) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ErrTerminalUnverified
		case <-ticker.C:
		}
	}
}
