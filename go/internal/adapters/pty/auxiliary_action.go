//go:build darwin || linux

package pty

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const auxiliaryActionBudget = 5 * time.Second

var (
	ErrAuxiliaryNotFound       = errors.New("no such terminal")
	ErrAuxiliaryBusy           = errors.New("a program is still running in this terminal")
	ErrAuxiliaryRunUnsupported = errors.New("the terminal cannot confirm command submission")
)

// AuxiliaryRunUnconfirmed means the run control may have been accepted.
type AuxiliaryRunUnconfirmed struct{ Cause error }

func (e *AuxiliaryRunUnconfirmed) Error() string { return e.Cause.Error() }
func (e *AuxiliaryRunUnconfirmed) Unwrap() error { return e.Cause }

// CloseAuxiliary confirms that the authenticated supervisor removed its socket.
// It sends close only after the same connection reports its busy state.
func CloseAuxiliary(ctx context.Context, root home.Root, id string, force bool) error {
	socket, err := validAuxiliarySocket(root, id)
	if err != nil {
		return err
	}
	probe, finishProbe := context.WithTimeout(ctx, auxiliaryListBudget)
	client, err := connectAuxiliary(probe, socket, 0)
	if err != nil {
		finishProbe()
		return ErrAuxiliaryNotFound
	}
	defer client.Close()
	terminal, owner, err := describeAuxiliary(probe, client, socket, id)
	finishProbe()
	if err != nil || owner == "" {
		return ErrAuxiliaryNotFound
	}
	if terminal.Busy && !force {
		return ErrAuxiliaryBusy
	}

	closeCtx, cancel := context.WithTimeout(ctx, auxiliaryActionBudget)
	defer cancel()
	return closeAuxiliaryPeer(closeCtx, client, socket)
}

// CloseOwnedAuxiliaries closes verified terminals of one identity in parallel.
// The probe and close phases share one deadline. Its return is advisory and
// contains only admitted endpoints whose socket removal could not be confirmed.
func CloseOwnedAuxiliaries(ctx context.Context, root home.Root, identity core.IdentityID) []string {
	if identity == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, auxiliaryActionBudget)
	defer cancel()
	var left []string
	var results sync.Mutex
	scanAuxiliaries(ctx, root, func(terminal AuxiliaryTerminal, owner core.IdentityID, client *TerminalConnection) {
		if owner == identity && closeAuxiliaryPeer(ctx, client, terminal.Socket) != nil {
			if _, err := os.Lstat(terminal.Socket); !errors.Is(err, os.ErrNotExist) {
				results.Lock()
				left = append(left, terminal.ID)
				results.Unlock()
			}
		}
	})
	slices.Sort(left)
	return left
}

func closeAuxiliaryPeer(ctx context.Context, client *TerminalConnection, socket string) error {
	err := client.withDeadline(ctx, func() error {
		reply, err := client.control(ptyprotocol.Control{Tag: ptyprotocol.ControlClose})
		if err != nil {
			return err
		}
		if reply.Tag != ptyprotocol.ReplyApplied || !reply.Applied {
			return errors.New("unexpected terminal close reply")
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("closing is not confirmed: %w", err)
	}
	_ = client.Close()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		if _, err := os.Lstat(socket); errors.Is(err, os.ErrNotExist) {
			return nil
		} else if err != nil {
			return fmt.Errorf("closing is not confirmed: %w", err)
		}
		select {
		case <-ctx.Done():
			return errors.New("closing is not confirmed: the terminal did not end in time")
		case <-tick.C:
		}
	}
}

// RunAuxiliary sends at most one command frame to the same supervisor that
// advertised run support. The supervisor checks the owner and foreground.
func RunAuxiliary(ctx context.Context, root home.Root, id string, owner AuxiliaryOwner, command string) (ptyprotocol.TerminalRunResult, error) {
	socket, err := validAuxiliarySocket(root, id)
	if err != nil {
		return 0, err
	}
	if normalized, ok := ptyprotocol.Script(command); !validAuxiliaryOwner(owner) || !ok || normalized != command {
		return 0, os.ErrInvalid
	}
	handshake, finishHandshake := context.WithTimeout(ctx, auxiliaryActionBudget)
	client, err := connectAuxiliary(handshake, socket, 0)
	finishHandshake()
	if errors.Is(err, os.ErrNotExist) {
		return 0, ErrAuxiliaryNotFound
	}
	if err != nil {
		return 0, err
	}
	defer client.Close()
	result, err := auxiliaryControl(ctx, client, ptyprotocol.Control{Tag: ptyprotocol.ControlCapabilities})
	if err != nil {
		return 0, err
	}
	// Only a supervisor that says so runs a multi-line script as one unit; an
	// older one or a non-POSIX shell is never sent one (#7254).
	if result.Tag != ptyprotocol.ReplyCapabilities || !result.CapTermRun ||
		ptyprotocol.Staged(command) && !result.CapTermScript {
		return 0, ErrAuxiliaryRunUnsupported
	}
	result, err = auxiliaryControl(ctx, client, ptyprotocol.Control{Tag: ptyprotocol.ControlTerminalRun,
		Owner: string(owner.Identity), MemberPID: uint64(owner.Member.PID), MemberStart: owner.Member.Start, Command: command})
	if err != nil {
		return 0, &AuxiliaryRunUnconfirmed{Cause: err}
	}
	if result.Tag != ptyprotocol.ReplyTerminalRan {
		return 0, &AuxiliaryRunUnconfirmed{Cause: errors.New("unexpected terminal run reply")}
	}
	return result.TerminalRan, nil
}

// ErrAuxiliaryRenameUnsupported is native RenameError::Unsupported: the
// terminal's supervisor does not grant the rename capability.
var ErrAuxiliaryRenameUnsupported = errors.New("the terminal does not support renaming")

// RenameAuxiliary is native pty/terminal.rs rename: it sets (name) or clears
// (nil) live extra terminal id's display name. A terminal that is gone or
// refuses (Applied false) is ErrAuxiliaryNotFound; any other failure leaves
// the name unconfirmed.
func RenameAuxiliary(ctx context.Context, root home.Root, id string, name *string) error {
	socket, err := validAuxiliarySocket(root, id)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, auxiliaryListBudget)
	defer cancel()
	client, err := connectAuxiliary(ctx, socket, 0)
	if errors.Is(err, os.ErrNotExist) || sys.SocketConnectionRefused(err) {
		return ErrAuxiliaryNotFound
	}
	if err != nil {
		return err
	}
	defer client.Close()
	var reply ptyprotocol.ControlReply
	err = client.withDeadline(ctx, func() error {
		caps, err := client.control(ptyprotocol.Control{Tag: ptyprotocol.ControlCapabilities})
		if err != nil {
			return err
		}
		if caps.Tag != ptyprotocol.ReplyCapabilities || !caps.CapTermRename {
			return ErrAuxiliaryRenameUnsupported
		}
		reply, err = client.control(ptyprotocol.Control{Tag: ptyprotocol.ControlTerminalRename, Name: name})
		return err
	})
	switch {
	case err != nil:
		return err
	case reply.Tag != ptyprotocol.ReplyApplied:
		return errors.New("unexpected terminal rename reply")
	case !reply.Applied:
		return ErrAuxiliaryNotFound
	}
	return nil
}

func auxiliaryControl(ctx context.Context, client *TerminalConnection, control ptyprotocol.Control) (ptyprotocol.ControlReply, error) {
	ctx, cancel := context.WithTimeout(ctx, auxiliaryListBudget)
	defer cancel()
	var reply ptyprotocol.ControlReply
	err := client.withDeadline(ctx, func() error {
		var err error
		reply, err = client.control(control)
		return err
	})
	return reply, err
}

func validAuxiliarySocket(root home.Root, id string) (string, error) {
	socket := auxiliarySocket(root, id)
	if !filepath.IsAbs(root.Dir) || !IsAuxiliaryID(id) || len(socket) > 100 {
		return "", ErrAuxiliaryNotFound
	}
	return socket, nil
}

func connectAuxiliary(ctx context.Context, socket string, supervisorPID uint64) (*TerminalConnection, error) {
	client, err := dialVerifiedPTY(ctx, socket, supervisorPID)
	if err != nil {
		return nil, err
	}
	if err := client.withDeadline(ctx, client.hello); err != nil {
		_ = client.Close()
		return nil, err
	}
	return client, nil
}
