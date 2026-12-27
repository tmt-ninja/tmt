//go:build darwin || linux

package pty

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

var ErrTerminalRelaunchUnsupported = errors.New("the built-in terminal does not support relaunch")
var ErrTerminalEndpointLost = errors.New("the built-in terminal supervisor is gone")

type RelaunchRefused struct{ Reason string }

func (e *RelaunchRefused) Error() string { return e.Reason }

// endingAgentWait is what an agent that is just ending gets before the one
// more try.
const endingAgentWait = 500 * time.Millisecond

const programStillRunning = "the program is still running; exit it first"

// RelaunchTerminal submits one launch on the exact retained terminal. An
// inferred missing socket is insufficient to authorize independent launch. A
// LaunchNotStarted error means that no launch request was sent.
func RelaunchTerminal(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding,
	kind ptyprotocol.RelaunchKind, program []string) (MemberLaunchResult, error) {
	var result MemberLaunchResult
	check, cancel := context.WithTimeout(ctx, terminalBudget)
	defer cancel()
	server := binding.Server
	if server.Host != "pty" || server.PID == 0 || server.PID > 1<<31-1 ||
		binding.IdentityID != identity.ID || identity.ID == "" || binding.ID == "" || server.ID == "" ||
		!filepath.IsAbs(root.Dir) || !validMember(binding.PaneID) || len(server.Socket) > 100 ||
		server.Socket != filepath.Join(root.Dir, "pty", binding.PaneID+".sock") {
		return result, ErrTerminalUnverified
	}
	expected := runtime.Incarnation{PID: int(server.PID), Start: server.StartTime}
	if !expected.Valid() {
		return result, ErrTerminalUnverified
	}
	observation, err := (runtime.Observer{Process: process.Runner{}}).Observe(check, expected.PID)
	if err != nil || check.Err() != nil {
		return result, ErrTerminalUnverified
	}
	if observation.Match(expected) == runtime.Gone {
		return result, ErrTerminalEndpointLost
	}
	member, err := OpenTerminal(check, root, identity, binding)
	if err != nil {
		return result, &LaunchNotStarted{Cause: err}
	}
	defer member.Close()
	requested := false
	err = member.withDeadline(check, func() error {
		caps, err := member.control(ptyprotocol.Control{Tag: ptyprotocol.ControlCapabilities})
		if err != nil {
			return err
		}
		if caps.Tag != ptyprotocol.ReplyCapabilities {
			return errTerminalProtocol
		}
		if !caps.CapRelaunch {
			return ErrTerminalRelaunchUnsupported
		}
		if HeadlessProgram(program) {
			// A supervisor from before an upgrade would type into the runner.
			features, err := member.control(ptyprotocol.Control{Tag: ptyprotocol.ControlFeatures})
			if err != nil {
				return err
			}
			if features.Tag != ptyprotocol.ReplyFeatures || features.Features&ptyprotocol.FeatureKeepsHeadless == 0 {
				return ErrTerminalRelaunchUnsupported
			}
		}
		requested = true
		request := ptyprotocol.Control{Tag: ptyprotocol.ControlRelaunch, RelaunchKind: kind, Program: program}
		reply, err := member.control(request)
		if err == nil && reply.Tag == ptyprotocol.ReplyError && reply.Text == programStillRunning {
			select {
			case <-check.Done():
			case <-time.After(endingAgentWait):
				reply, err = member.control(request)
			}
		}
		if err != nil {
			return err
		}
		if reply.Tag == ptyprotocol.ReplyError {
			return &RelaunchRefused{Reason: reply.Text}
		}
		if reply.Tag != ptyprotocol.ReplyApplied || !reply.Applied {
			return errTerminalProtocol
		}
		return nil
	})
	if err != nil && !requested {
		return result, &LaunchNotStarted{Cause: err}
	}
	if err != nil || kind == ptyprotocol.RelaunchShell {
		return result, err
	}
	cancel()
	wait, cancelWait := context.WithTimeout(ctx, memberLaunchBudget)
	defer cancelWait()
	err = member.withDeadline(wait, func() error {
		var err error
		result, err = member.awaitLaunch()
		return err
	})
	return result, err
}
