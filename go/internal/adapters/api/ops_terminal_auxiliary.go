//go:build darwin || linux

package api

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"slices"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const (
	opsTerminalOpen = "terminal.open"
	opsTerminalList = "terminal.list"
)

type opsAuxiliaryTerminal struct {
	TerminalID string  `json:"terminalId"`
	Socket     string  `json:"socket"`
	Pane       string  `json:"pane"`
	Busy       bool    `json:"busy"`
	CreatedMs  uint64  `json:"createdMs"`
	Shell      *string `json:"shell,omitempty"`
	Program    *string `json:"program,omitempty"`
	Name       *string `json:"name,omitempty"`
}

type opsAuxiliaryList struct {
	IdentityID core.IdentityID        `json:"identityId"`
	Terminals  []opsAuxiliaryTerminal `json:"terminals"`
}

func (s *requestSession) respondOpsAuxiliary(ctx context.Context, request Request) (any, *Fault) {
	if request.Operation == opsTerminalList {
		var batch struct {
			IDs []core.IdentityID `json:"identityIds"`
		}
		if decodeObject(request.Input, &batch) && batch.IDs != nil {
			if len(batch.IDs) == 0 || len(batch.IDs) > 256 {
				return nil, invalid()
			}
			for _, id := range batch.IDs {
				if !validOpsReferenceID(string(id)) {
					return nil, invalid()
				}
			}
			slices.Sort(batch.IDs)
			return s.listOpsAuxiliaryMany(ctx, slices.Compact(batch.IDs))
		}
	}
	var input struct {
		ID core.IdentityID `json:"identityId"`
	}
	if !decodeObject(request.Input, &input) || !validOpsReferenceID(string(input.ID)) {
		return nil, invalid()
	}
	binding, fault := s.opsAuxiliaryMember(ctx, input.ID)
	if fault != nil {
		return nil, fault
	}
	if request.Operation == opsTerminalList {
		terminals := pty.ListAuxiliary(ctx, s.root, []core.IdentityID{input.ID})
		return projectAuxiliaryList(input.ID, terminals[input.ID]), nil
	}
	return s.openOpsAuxiliary(ctx, input.ID, *binding)
}

// Only the single-member routes need a fresh host proof. Batch listing uses
// one stored-binding snapshot, then reads only the auxiliary supervisors.
func (s *requestSession) opsAuxiliaryMember(ctx context.Context, id core.IdentityID) (*core.Binding, *Fault) {
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	identity, binding, err := readOpsIdentityBinding(ctx, s.store, id)
	if err != nil {
		return nil, unavailable()
	}
	if identity == nil {
		return nil, &Fault{Code: "NAME_NOT_FOUND", Message: "The selected identity was not found."}
	}
	if binding == nil {
		return nil, noOpsAuxiliaryMember()
	}
	var probe core.EndpointProbe
	switch binding.Server.Host {
	case "pty":
		state, err := pty.ReadTerminalState(ctx, s.root, *identity, *binding)
		if err != nil {
			return nil, noOpsAuxiliaryMember()
		}
		probe = state.Probe
	case "tmux":
		path, err := exec.LookPath("tmux")
		if err != nil {
			return nil, noOpsAuxiliaryMember()
		}
		client := tmux.Client{Path: path, Process: process.Runner{}}
		probe, err = client.ProbeBindings(ctx, binding.Server, []string{binding.PaneID})
		if err != nil {
			return nil, noOpsAuxiliaryMember()
		}
	default:
		probe, err = host.ProbeExternalBinding(ctx, s.root, process.Runner{}, *binding)
		if err != nil {
			return nil, noOpsAuxiliaryMember()
		}
	}
	if evidence, _ := core.EvaluateBinding(*identity, binding, probe); evidence != core.BindingActive {
		return nil, noOpsAuxiliaryMember()
	}
	return binding, nil
}

func noOpsAuxiliaryMember() *Fault {
	return &Fault{Code: "TERMINAL_STREAM_UNAVAILABLE", Message: "The identity has no live member."}
}

func opsAuxiliaryOwner(ctx context.Context, binding core.Binding) (runtime.Incarnation, *Fault) {
	if binding.Server.Host == "pty" {
		return runtime.Incarnation{PID: int(binding.Server.PID), Start: binding.Server.StartTime}, nil
	}
	if binding.PanePID <= math.MaxInt32 {
		seen, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, int(binding.PanePID))
		if err == nil && (seen.State == runtime.Alive || seen.State == runtime.Suspended) {
			if core.IncarnationsDiffer(binding.PaneIncarnation, &seen.Incarnation.Start) {
				return runtime.Incarnation{}, noOpsAuxiliaryMember()
			}
			return seen.Incarnation, nil
		}
	}
	return runtime.Incarnation{}, &Fault{Code: "TERMINAL_OPEN_FAILED",
		Message: "Nothing was started: the member's pane process could not be observed."}
}

func (s *requestSession) openOpsAuxiliary(ctx context.Context, id core.IdentityID, binding core.Binding) (any, *Fault) {
	executable, err := opsTerminalExecutable()
	if err != nil {
		return nil, &Fault{Code: "TERMINAL_OPEN_FAILED", Message: "Nothing was started: the Core executable could not be located."}
	}
	member, fault := opsAuxiliaryOwner(ctx, binding)
	if fault != nil {
		return nil, fault
	}
	directory, ok := sys.ProcessCwd(member.PID)
	if !ok {
		directory = invoke.Getenv("HOME")
		if directory == "" || !utf8.ValidString(directory) {
			directory = "/"
		}
	}
	shell, _ := opsRelaunchProgram(id, ptyprotocol.RelaunchShell, false)
	terminal, err := pty.OpenAuxiliary(ctx, s.root, executable, pty.AuxiliaryOwner{Identity: id, Member: member}, directory, shell)
	var unconfirmed *pty.AuxiliaryOpenUnconfirmed
	switch {
	case errors.Is(err, pty.ErrAuxiliaryLimit):
		return nil, &Fault{Code: "TERMINAL_LIMIT",
			Message: fmt.Sprintf("The member already has %d terminals; close one first.", pty.AuxiliaryLimit)}
	case errors.As(err, &unconfirmed):
		return nil, &Fault{Code: "TERMINAL_OPEN_UNCONFIRMED", TerminalID: unconfirmed.ID,
			Message: fmt.Sprintf("Terminal %s was not confirmed and may be running; list or close it, do not open again to retry: %v", unconfirmed.ID, unconfirmed.Cause)}
	case err != nil:
		return nil, &Fault{Code: "TERMINAL_OPEN_FAILED", Message: fmt.Sprintf("Nothing was started: no terminal was opened: %v.", err)}
	}
	return opsTerminalOpened{TerminalID: terminal.ID, Socket: terminal.Socket, Pane: terminal.ID, Directory: directory,
		IdentityID: id}, nil
}

// opsTerminalOpened is native api/terminal.rs open's answer: terminal_json
// (terminalId, socket, pane, busy, createdMs, shell), then identityId and
// directory appended, then busy, createdMs, shell and program removed. With
// serde_json's preserve_order, Map::remove is swap_remove, which leaves this
// order.
type opsTerminalOpened struct {
	TerminalID string          `json:"terminalId"`
	Socket     string          `json:"socket"`
	Pane       string          `json:"pane"`
	Directory  string          `json:"directory"`
	IdentityID core.IdentityID `json:"identityId"`
}

func (s *requestSession) listOpsAuxiliaryMany(ctx context.Context, ids []core.IdentityID) (any, *Fault) {
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	bound := make([]core.IdentityID, 0, len(ids))
	err := s.store.Read(ctx, func(tx ports.StoreTx) error {
		for _, id := range ids {
			identity, err := tx.Identities().FindByID(id)
			if err != nil {
				return err
			}
			if identity == nil {
				continue
			}
			binding, err := tx.Bindings().FindByIdentity(id)
			if err != nil {
				return err
			}
			if binding != nil {
				bound = append(bound, id)
			}
		}
		return nil
	})
	if err != nil {
		return nil, unavailable()
	}
	terminals := pty.ListAuxiliary(ctx, s.root, bound)
	lists := make([]opsAuxiliaryList, 0, len(bound))
	for _, id := range bound {
		lists = append(lists, projectAuxiliaryList(id, terminals[id]))
	}
	return map[string]any{"lists": lists}, nil
}

func projectAuxiliaryList(id core.IdentityID, terminals []pty.AuxiliaryTerminal) opsAuxiliaryList {
	out := opsAuxiliaryList{IdentityID: id, Terminals: make([]opsAuxiliaryTerminal, 0, len(terminals))}
	for _, terminal := range terminals {
		out.Terminals = append(out.Terminals, opsAuxiliaryTerminal{
			TerminalID: terminal.ID, Socket: terminal.Socket, Pane: terminal.ID, Busy: terminal.Busy,
			CreatedMs: terminal.CreatedMs, Shell: terminal.Shell, Program: terminal.Program, Name: terminal.Name,
		})
	}
	return out
}
