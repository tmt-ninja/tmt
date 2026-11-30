//go:build darwin || linux

package pty

import (
	"context"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

type MemberState uint8

const (
	MemberUnobserved MemberState = iota
	MemberRunning
	MemberEnded
	MemberShell
)

// MemberObservation is an exact read for workspace recovery. A kept terminal
// may be observable even when no verified provider program is running.
type MemberObservation struct {
	State   MemberState
	Paused  bool
	Program *core.ProcessIncarnation
	Cwd     *string
}

// ObserveMemberState uses Hello and Inspect only. It never attaches, resizes,
// provisions state or asks a supervisor to run a program.
func ObserveMemberState(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding) (MemberObservation, error) {
	ctx, cancel := context.WithTimeout(ctx, terminalBudget)
	defer cancel()
	var result MemberObservation
	server, pane := binding.Server, binding.PaneID
	if err := ctx.Err(); err != nil {
		return result, err
	}
	path := filepath.Join(root.Dir, "pty", pane+".sock")
	if !filepath.IsAbs(root.Dir) || server.Host != "pty" || !validMember(pane) ||
		server.Socket != path || len(path) > 100 || identity.ID == "" || binding.ID == "" ||
		binding.IdentityID != identity.ID || server.ID == "" || server.PID == 0 || server.PID > (1<<31)-1 ||
		binding.PanePID == 0 || binding.PanePID > (1<<31)-1 {
		return result, nil
	}
	client, err := dialMember(ctx, path, server.PID)
	if err != nil {
		return result, ctx.Err()
	}
	defer client.Close()
	err = client.withDeadline(ctx, func() error {
		if err := client.hello(); err != nil {
			return err
		}
		state, err := client.control(ptyprotocol.Control{Tag: ptyprotocol.ControlInspect})
		if err != nil {
			return err
		}
		if _, err := verifyTerminal(ctx, identity, binding, state, process.Runner{}); err != nil {
			return err
		}
		result.Paused = state.Paused
		switch {
		case state.Shell:
			result.State = MemberShell
		case state.Ended != nil:
			result.State = MemberEnded
		default:
			cwd, hasCwd := sys.ProcessCwd(int(state.PanePID))
			// The kernel read is advisory. Prove the same exact running
			// pair again before returning any observation from it.
			if _, err := verifyTerminal(ctx, identity, binding, state, process.Runner{}); err != nil {
				return err
			}
			result.State = MemberRunning
			result.Program = &core.ProcessIncarnation{PID: uint64(state.PanePID), StartIdentity: *binding.PaneIncarnation}
			if hasCwd {
				result.Cwd = &cwd
			}
		}
		return nil
	})
	if err != nil {
		return MemberObservation{}, ctx.Err()
	}
	return result, nil
}
