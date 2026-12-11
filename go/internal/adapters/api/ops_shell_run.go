//go:build darwin || linux

package api

import (
	"context"
	"errors"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

const (
	opsShellRun         = "shell.run"
	opsShellBudget      = 120 * time.Second
	opsShellOutputLimit = 65_536
)

func (s *requestSession) respondOpsShellRun(ctx context.Context, request Request) (any, *Fault) {
	var input struct {
		IdentityID core.IdentityID `json:"identityId"`
		Command    string          `json:"command"`
	}
	// Native #7254: a multi-line script runs as one -c argument, normalized.
	if !decodeObject(request.Input, &input) || !validOpsReferenceID(string(input.IdentityID)) {
		return nil, invalid()
	}
	script, ok := ptyprotocol.Script(input.Command)
	if !ok {
		return nil, invalid()
	}
	input.Command = script
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	target, fault := s.readOpsLocalCommandTarget(ctx, input.IdentityID, time.Time{})
	if fault != nil {
		return nil, fault
	}
	run, err := process.RunShell(ctx, input.Command, target.Cwd, s.commandRun.input, opsShellBudget, opsShellOutputLimit, nil)
	if fault := opsShellExecutionFault(run, err); fault != nil {
		return nil, fault
	}
	return struct {
		IdentityID core.IdentityID `json:"identityId"`
		Cwd        string          `json:"cwd"`
		Stdout     string          `json:"stdout"`
		Stderr     string          `json:"stderr"`
		ExitCode   *int32          `json:"exitCode"`
		Signal     *int32          `json:"signal"`
		TimedOut   bool            `json:"timedOut"`
		Truncated  bool            `json:"truncated"`
	}{input.IdentityID, target.Cwd, invoke.LossyUTF8(string(run.Stdout)), invoke.LossyUTF8(string(run.Stderr)),
		run.ExitCode, run.Signal, run.TimedOut, run.Truncated}, nil
}

func opsShellExecutionFault(run process.ShellResult, err error) *Fault {
	switch {
	case errors.Is(err, process.ErrChildNotStarted):
		return &Fault{Code: "SHELL_RUN_FAILED", Message: "The shell could not be started. Nothing was run."}
	case err != nil:
		return &Fault{Code: "SHELL_RUN_UNCONFIRMED", Message: "The shell may have started; its result could not be confirmed. Do not retry automatically."}
	case run.Cancelled:
		return &Fault{Code: "SHELL_RUN_CANCELLED", Message: "Shell cancelled; its process group was terminated and reaped."}
	default:
		return nil
	}
}
