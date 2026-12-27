//go:build darwin || linux

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

const opsTerminalRelaunch = "terminal.relaunch"

type opsTerminalRelaunchInput struct {
	IdentityID core.IdentityID `json:"identityId"`
	Kind       string          `json:"kind"`
}

func (s *requestSession) respondOpsTerminalRelaunch(ctx context.Context, request Request) (any, *Fault) {
	var input opsTerminalRelaunchInput
	if !decodeObject(request.Input, &input) || !validOpsReferenceID(string(input.IdentityID)) {
		return nil, invalid()
	}
	var kind ptyprotocol.RelaunchKind
	switch input.Kind {
	case "resume":
		kind = ptyprotocol.RelaunchResume
	case "new":
		kind = ptyprotocol.RelaunchNew
	case "shell":
		kind = ptyprotocol.RelaunchShell
	default:
		return nil, invalid()
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	identity, binding, err := readOpsIdentityBinding(ctx, s.store, input.IdentityID)
	if err != nil {
		return nil, unavailable()
	}
	if identity == nil {
		return nil, &Fault{Code: "NAME_NOT_FOUND", Message: "The selected identity was not found."}
	}
	if binding == nil {
		return s.relaunchOffline(ctx, input, kind)
	}
	if binding.Server.Host != "pty" {
		return nil, opsRelaunchUnsupported()
	}
	program, fault := s.relaunchProgram(ctx, identity.ID, kind)
	if fault != nil {
		return nil, fault
	}
	result, err := pty.RelaunchTerminal(ctx, s.root, *identity, *binding, kind, program)
	switch {
	case errors.Is(err, pty.ErrTerminalEndpointLost):
		return s.relaunchOffline(ctx, input, kind)
	case errors.Is(err, pty.ErrTerminalRelaunchUnsupported):
		return nil, opsRelaunchUnsupported()
	case errors.Is(err, pty.ErrTerminalUnverified):
		return nil, opsTerminalUnavailable()
	case err != nil:
		var refused *pty.RelaunchRefused
		if errors.As(err, &refused) {
			return nil, opsRelaunchRefused(refused.Reason)
		}
		var notStarted *pty.LaunchNotStarted
		if errors.As(err, &notStarted) {
			return nil, opsTerminalUnavailable()
		}
		return nil, opsRelaunchUnconfirmed(err)
	case result.Exited != nil:
		return nil, opsRelaunchExited(*result.Exited, result.Output, "the terminal is kept")
	case kind != ptyprotocol.RelaunchShell:
		var marker driverprotocol.Marker
		if json.Unmarshal([]byte(result.Marker), &marker) != nil || marker.IdentityID != string(identity.ID) ||
			marker.ServerID != binding.Server.ID || !core.ValidUUID(marker.BindingID) || marker.Name == "" {
			return nil, opsRelaunchUnconfirmed(pty.ErrTerminalUnverified)
		}
	}
	return opsRelaunched(input), nil
}

func (s *requestSession) relaunchOffline(ctx context.Context, input opsTerminalRelaunchInput, kind ptyprotocol.RelaunchKind) (any, *Fault) {
	if kind == ptyprotocol.RelaunchShell {
		return nil, &Fault{Code: "TERMINAL_RELAUNCH_UNSUPPORTED",
			Message: "A shell opens only on a member's kept terminal; resume the member or start a new session first."}
	}
	folder, err := workspace.BuiltinMemberFolder(s.root, input.IdentityID)
	if err != nil {
		return nil, unavailable()
	}
	if folder == nil {
		return nil, opsRelaunchRefused("no folder is recorded for this member; start it with " + flavor.Binary + " resume" + " from its folder")
	}
	info, err := os.Stat(*folder)
	if err != nil || !info.IsDir() {
		return nil, opsRelaunchRefused("the member's folder " + *folder + " no longer exists")
	}
	program, fault := s.relaunchProgram(ctx, input.IdentityID, kind)
	if fault != nil {
		return nil, fault
	}
	started, err := pty.StartMember(ctx, s.root, program[0], program[1:], *folder)
	var exited *pty.LaunchExited
	var unconfirmed *pty.LaunchUnconfirmed
	var notStarted *pty.LaunchNotStarted
	var refused *pty.RelaunchRefused
	switch {
	case errors.As(err, &exited):
		return nil, opsRelaunchExited(exited.Status, exited.Output, "no terminal is kept")
	case errors.As(err, &unconfirmed):
		return nil, opsRelaunchUnconfirmed(unconfirmed.Cause)
	case errors.As(err, &notStarted):
		return nil, &Fault{Code: "TERMINAL_RELAUNCH_FAILED", Message: "Nothing was started: " + notStarted.Cause.Error() + "."}
	case errors.As(err, &refused):
		return nil, opsRelaunchRefused(refused.Reason)
	case err != nil:
		return nil, opsRelaunchUnconfirmed(err)
	case started.IdentityID != input.IdentityID:
		return nil, opsRelaunchUnconfirmed(pty.ErrTerminalUnverified)
	}
	return opsRelaunched(input), nil
}

func opsRelaunched(input opsTerminalRelaunchInput) map[string]any {
	return map[string]any{"identityId": input.IdentityID, "relaunched": input.Kind}
}

func opsLoginShell() []string { return []string{invoke.LoginShell(), "-l"} }

func (s *requestSession) relaunchProgram(ctx context.Context, id core.IdentityID, kind ptyprotocol.RelaunchKind) ([]string, *Fault) {
	if kind == ptyprotocol.RelaunchShell {
		return opsLoginShell(), nil
	}
	headless, err := storage.MemberHeadless(ctx, s.root, id)
	if err != nil {
		return nil, unavailable()
	}
	return opsRelaunchProgram(id, kind, headless)
}

func opsRelaunchProgram(id core.IdentityID, kind ptyprotocol.RelaunchKind, headless bool) ([]string, *Fault) {
	executable, err := opsTerminalExecutable()
	if err != nil {
		return nil, &Fault{Code: "TERMINAL_RELAUNCH_FAILED", Message: "Nothing was started: the Core executable could not be located."}
	}
	return append([]string{executable}, pty.RelaunchArguments(id, kind == ptyprotocol.RelaunchNew, headless)...), nil
}

func opsTerminalExecutable() (string, error) {
	// Native api/terminal.rs open, open_saved_shell and relaunch_program:
	// core_executable::selected.
	executable, err := invoke.CoreExecutable()
	if err != nil {
		return "", err
	}
	if !utf8.ValidString(executable) {
		return "", os.ErrInvalid
	}
	return executable, nil
}

func opsRelaunchUnsupported() *Fault {
	return &Fault{Code: "TERMINAL_RELAUNCH_UNSUPPORTED",
		Message: "Only a member on the built-in host whose supervisor keeps its terminal can be relaunched; restart the member."}
}

func opsRelaunchRefused(reason string) *Fault {
	return &Fault{Code: "TERMINAL_RELAUNCH_REFUSED", Message: "Nothing was started: " + reason + "."}
}

func opsRelaunchUnconfirmed(cause error) *Fault {
	return &Fault{Code: "TERMINAL_RELAUNCH_UNCONFIRMED",
		Message: "The relaunch was not confirmed; a program may have started: " + cause.Error()}
}

func opsRelaunchExited(status ptyprotocol.Exit, output, retention string) *Fault {
	label := "exit status"
	if status.Kind == ptyprotocol.ExitSignal {
		label = "signal"
	}
	return &Fault{Code: "TERMINAL_RELAUNCH_FAILED",
		Message: fmt.Sprintf("The relaunched command ended before it started (%s %d); %s.%s",
			label, status.Value, retention, opsRelaunchTail(output))}
}

func opsRelaunchTail(output string) string {
	lines := make([]string, 0, 6)
	for line := range strings.SplitSeq(output, "\n") {
		if line = strings.TrimRightFunc(line, unicode.IsSpace); line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return ""
	}
	text := strings.Join(lines[max(0, len(lines)-6):], "\n")
	if start := len(text) - 2048; start > 0 {
		for !utf8.RuneStart(text[start]) {
			start++
		}
		text = text[start:]
	}
	return "\n" + text
}
