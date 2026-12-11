//go:build darwin || linux

package api

import (
	"context"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

const opsTerminalCommandTarget = "terminal.command.target"

type opsCommandTarget struct {
	Cwd             string         `json:"cwd"`
	BindingID       core.BindingID `json:"bindingId"`
	PaneIncarnation string         `json:"paneIncarnation"`
}

func (s *requestSession) respondOpsCommandTarget(ctx context.Context, request Request) (any, *Fault) {
	var input struct {
		IdentityID core.IdentityID `json:"identityId"`
	}
	if !decodeObject(request.Input, &input) || !validOpsReferenceID(string(input.IdentityID)) {
		return nil, invalid()
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	return s.observeOpsCommandTarget(ctx, input.IdentityID)
}

func (s *requestSession) observeOpsCommandTarget(ctx context.Context, id core.IdentityID) (opsCommandTarget, *Fault) {
	target, fault := s.readOpsLocalCommandTarget(ctx, id, time.Now().Add(time.Second))
	if fault != nil || target.PaneIncarnation == "" || !validOpsCommandCwd(target.Cwd) {
		return opsCommandTarget{}, opsCommandDirectoryUnavailable()
	}
	return target, nil
}

func (s *requestSession) readOpsLocalCommandTarget(ctx context.Context, id core.IdentityID, deadline time.Time) (opsCommandTarget, *Fault) {
	identity, binding, err := readOpsIdentityBinding(ctx, s.store, id)
	if err != nil || identity == nil || binding == nil {
		return opsCommandTarget{}, opsCommandDirectoryUnavailable()
	}
	cwd, start, err := observeOpsCommandDirectory(ctx, deadline, s.root, *identity, *binding)
	if err != nil || !filepath.IsAbs(cwd) {
		return opsCommandTarget{}, opsCommandDirectoryUnavailable()
	}
	return opsCommandTarget{Cwd: cwd, BindingID: binding.ID, PaneIncarnation: start}, nil
}

func observeOpsCommandDirectory(ctx context.Context, deadline time.Time, root home.Root,
	identity core.Identity, binding core.Binding) (cwd, start string, err error) {
	switch binding.Server.Host {
	case "tmux":
		if !deadline.IsZero() {
			var cancel context.CancelFunc
			ctx, cancel = context.WithDeadline(ctx, deadline)
			defer cancel()
		}
		path, err := exec.LookPath("tmux")
		if err != nil {
			return "", "", err
		}
		client := tmux.Client{Path: path, Process: process.Runner{}}
		return client.ObserveCommandDirectory(ctx, identity, binding)
	case "pty":
		state, err := pty.ObserveMemberState(ctx, root, identity, binding)
		if err != nil || state.State != pty.MemberRunning || state.Cwd == nil || state.Program == nil {
			return "", "", err
		}
		return *state.Cwd, state.Program.StartIdentity, nil
	default:
		return "", "", nil
	}
}

func observeSkillsDirectory(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding) string {
	deadline := time.Now().Add(time.Second)
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	switch binding.Server.Host {
	case "tmux", "pty":
		cwd, start, _ := observeOpsCommandDirectory(ctx, deadline, root, identity, binding)
		if start != "" {
			return cwd
		}
		return ""
	default:
		cwd, _, _ := host.ObserveExternalCommandDirectory(ctx, root, process.Runner{}, identity, binding)
		return cwd
	}
}

func opsCommandDirectoryUnavailable() *Fault {
	return &Fault{Code: "SHELL_RUN_UNAVAILABLE", Message: "The member's current local directory could not be verified. Nothing was started."}
}
