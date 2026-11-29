//go:build darwin || linux

package api

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/framedstdio"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

const opsTerminalCommandRun = "terminal.command.run"

type opsCommandSession struct {
	input, output *os.File
	used          bool
	pending       *core.KeepSavedCommand
	kept          *opsSavedTerminalDocument
}

type opsRunCommand struct {
	command *string
	stream  bool
	target  any
}

type opsLocalCommand struct {
	Kind string `json:"kind"`
	Cwd  string `json:"cwd"`
}

type opsMemberCommand struct {
	Kind       string          `json:"kind"`
	IdentityID core.IdentityID `json:"identityId"`
	RoomID     *core.RoomID    `json:"roomId"`
	opsCommandTarget
}

type opsSavedCommand struct {
	Kind             string `json:"kind"`
	TerminalID       string `json:"terminalId"`
	ExpectedRevision uint64 `json:"expectedRevision"`
}

func decodeOpsRunCommand(raw jsontext.Value) (opsRunCommand, bool) {
	var input struct {
		Command *string        `json:"command"`
		Target  jsontext.Value `json:"target"`
		Stream  jsontext.Value `json:"stream"`
	}
	if !decodeObject(raw, &input) || input.Stream != nil && input.Stream.Kind() != 't' && input.Stream.Kind() != 'f' {
		return opsRunCommand{}, false
	}
	var target struct {
		Kind string `json:"kind"`
	}
	if input.Target.Kind() != '{' || json.Unmarshal(input.Target, &target) != nil {
		return opsRunCommand{}, false
	}
	result := opsRunCommand{command: input.Command, stream: input.Stream.Kind() == 't'}
	valid := func(cwd string) bool {
		return validOpsCommandCwd(cwd) && input.Command != nil && ptyprotocol.ValidCommand(*input.Command)
	}
	switch target.Kind {
	case "local":
		var local opsLocalCommand
		if decodeObject(input.Target, &local) && valid(local.Cwd) {
			result.target = local
		}
	case "member":
		var member opsMemberCommand
		if decodeObject(input.Target, &member) && valid(member.Cwd) && validOpsReferenceID(string(member.IdentityID)) &&
			(member.RoomID == nil || validOpsReferenceID(string(*member.RoomID))) &&
			validOpsReferenceID(string(member.BindingID)) && member.PaneIncarnation != "" && len(member.PaneIncarnation) <= 256 {
			result.target = member
		}
	case "saved":
		var saved opsSavedCommand
		if decodeObject(input.Target, &saved) && input.Command == nil && validOpsReferenceID(saved.TerminalID) &&
			saved.ExpectedRevision != 0 && core.ValidJSSafeInteger(saved.ExpectedRevision) {
			result.target = saved
		}
	}
	return result, result.target != nil
}

func validOpsCommandCwd(cwd string) bool {
	return filepath.IsAbs(cwd) && len(cwd) <= 4096 && !strings.ContainsRune(cwd, 0)
}

type opsCommandResult struct {
	RunID     string `json:"runId"`
	Command   string `json:"command"`
	Cwd       string `json:"cwd"`
	StartedMs uint64 `json:"startedMs"`
	EndedMs   uint64 `json:"endedMs"`
	ExitCode  *int32 `json:"exitCode"`
	Signal    *int32 `json:"signal"`
	TimedOut  bool   `json:"timedOut"`
	Truncated bool   `json:"truncated"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
}

func (s *requestSession) respondOpsCommandRun(ctx context.Context, request Request, session *opsCommandSession) (any, *Fault, error) {
	input, ok := decodeOpsRunCommand(request.Input)
	if !ok {
		return nil, invalid(), nil
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault, nil
	}
	if session.input == nil {
		return nil, &Fault{Code: "TERMINAL_COMMAND_SESSION_REQUIRED", Message: "Run the command on a dedicated framed session."}, nil
	}
	if session.used {
		return nil, &Fault{Code: "TERMINAL_COMMAND_SESSION_USED", Message: "Start a fresh session for another attempt."}, nil
	}
	if input.stream && session.output == nil {
		return nil, &Fault{Code: "TERMINAL_COMMAND_STREAM_UNAVAILABLE", Message: "Live output needs a dedicated framed session. Nothing was started."}, nil
	}
	launch, fault := s.prepareOpsCommand(ctx, input)
	if fault != nil {
		return nil, fault, nil
	}
	command, cwd := launch.Output.Command, launch.Output.Cwd
	stats, err := os.Stat(cwd)
	if err != nil || !stats.IsDir() {
		return nil, &Fault{Code: "TERMINAL_COMMAND_DIRECTORY_UNAVAILABLE", Message: "The confirmed directory is unavailable. Nothing was started."}, nil
	}
	session.used = true
	started := uint64(time.Now().UnixMilli())
	var observer process.ShellObserver
	if input.stream {
		observer = opsCommandProgress(session.output)
	}
	run, err := process.RunShell(ctx, command, cwd, session.input, 120*time.Second, 65_536, observer)
	var streamErr *process.ShellProgressError
	switch {
	case errors.As(err, &streamErr):
		return nil, nil, err
	case errors.Is(err, process.ErrChildNotStarted):
		return nil, &Fault{Code: "SHELL_RUN_FAILED", Message: "The shell could not be started. Nothing was run."}, nil
	case err != nil:
		return nil, &Fault{Code: "SHELL_RUN_UNCONFIRMED", Message: "The shell may have started; its result could not be confirmed. Do not retry automatically."}, nil
	case run.Cancelled:
		return nil, &Fault{Code: "SHELL_RUN_CANCELLED", Message: "Shell cancelled; its process group was terminated and reaped."}, nil
	default:
		launch.RunID = newOpsUUID()
		output := &launch.Output
		output.StartedMs, output.EndedMs = started, max(started, uint64(time.Now().UnixMilli()))
		output.ExitCode, output.Signal = run.ExitCode, run.Signal
		output.TimedOut, output.Truncated = run.TimedOut, run.Truncated
		output.Stdout, output.Stderr = run.Stdout, run.Stderr
		session.pending = &launch
		return opsCommandResult{RunID: launch.RunID, Command: command, Cwd: cwd,
			StartedMs: output.StartedMs, EndedMs: output.EndedMs,
			ExitCode: output.ExitCode, Signal: output.Signal, TimedOut: output.TimedOut, Truncated: output.Truncated,
			Stdout: invoke.LossyUTF8(string(output.Stdout)), Stderr: invoke.LossyUTF8(string(output.Stderr))}, nil, nil
	}
}

func (s *requestSession) prepareOpsCommand(ctx context.Context, input opsRunCommand) (core.KeepSavedCommand, *Fault) {
	var launch core.KeepSavedCommand
	switch target := input.target.(type) {
	case opsLocalCommand:
		launch.ID = newOpsUUID()
		launch.Output.Command, launch.Output.Cwd = *input.command, target.Cwd
	case opsMemberCommand:
		current, fault := s.observeOpsCommandTarget(ctx, target.IdentityID)
		if fault != nil {
			return launch, fault
		}
		if current != target.opsCommandTarget {
			return launch, &Fault{Code: "TERMINAL_COMMAND_TARGET_CHANGED", Message: "The member's launch or directory changed. Confirm a fresh target. Nothing was started."}
		}
		launch.ID = newOpsUUID()
		launch.Output.Command, launch.Output.Cwd = *input.command, target.Cwd
		launch.Placement = core.SavedTerminalPlacement{IdentityID: &target.IdentityID, RoomID: target.RoomID}
	case opsSavedCommand:
		row, err := s.store.ReadSavedTerminal(ctx, target.TerminalID)
		if err != nil {
			return launch, opsSavedCommandFault(err)
		}
		if row == nil {
			return launch, opsSavedTerminalMissing()
		}
		if row.Revision != target.ExpectedRevision {
			return launch, opsSavedCommandFault(&core.SavedTerminalFailure{Code: core.SavedTerminalRevisionConflict})
		}
		launch.ID = row.ID
		launch.ExpectedRevision = &target.ExpectedRevision
		launch.Output.Command, launch.Output.Cwd = row.Command, row.Cwd
	default:
		return launch, invalid()
	}
	return launch, nil
}

func opsCommandProgress(output *os.File) process.ShellObserver {
	var sanitizers [2]ptyprotocol.OutputSanitizer
	streamNames := [2]string{"stdout", "stderr"}
	var sequence uint64
	type chunk struct {
		Sequence uint64 `json:"sequence"`
		Stream   string `json:"stream"`
		Text     string `json:"text"`
	}
	return func(ctx context.Context, stream process.ShellStream, bytes []byte, deadline time.Time) error {
		for len(bytes) > 0 {
			size := min(len(bytes), 512)
			text := sanitizers[stream].Push(bytes[:size])
			bytes = bytes[size:]
			if text == "" {
				continue
			}
			body, err := json.Marshal(struct {
				CommandOutput chunk `json:"commandOutput"`
			}{chunk{sequence, streamNames[stream], text}})
			if err != nil {
				return err
			}
			if err := framedstdio.PublishProgress(ctx, output, body, OutputLimit, deadline); err != nil {
				return err
			}
			sequence++
		}
		return nil
	}
}
