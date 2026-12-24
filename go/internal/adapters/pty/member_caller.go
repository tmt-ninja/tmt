//go:build darwin || linux

package pty

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

// MemberCallerEvidence names a running launcher and its actual supervisor.
// Server UUID assignment and binding selection are done by the caller.
type MemberCallerEvidence struct {
	PaneID     string
	Socket     string
	Supervisor core.ProcessIncarnation
	Program    core.ProcessIncarnation
	Depth      int
	Marker     *core.BindingMarker
	// Relaunching is visible only to the exact, in-member launcher process.
	Relaunching bool
	// Shell: Program is the shell of a kept terminal, and Marker still names
	// the member's last program.
	Shell     bool
	processID int
}

func exactMemberPath(root home.Root, id, socket string) bool {
	host, valid := (core.HostTargets{}).PaneIDHost(id)
	return valid && host == "pty" && filepath.IsAbs(root.Dir) && len(socket) <= 100 &&
		socket == filepath.Join(root.Dir, "pty", id+".sock")
}

// ObserveMemberCaller checks a supplied socket and pane claim against the
// kernel peer, the supervisor's state and the caller's pinned process chain.
// In the shell of a kept terminal, Program is that shell. A terminal whose
// program ended, or one that is not the process's ancestor, yields nil.
func ObserveMemberCaller(ctx context.Context, root home.Root, id, socket string, processID int) (*MemberCallerEvidence, error) {
	if !exactMemberPath(root, id, socket) || processID <= 0 {
		return nil, ErrTerminalUnverified
	}
	ctx, cancel := context.WithTimeout(ctx, terminalBudget)
	defer cancel()
	client, err := dialMember(ctx, socket, 0)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	var evidence *MemberCallerEvidence
	err = client.withDeadline(ctx, func() error {
		if err := client.hello(); err != nil {
			return err
		}
		proof, err := client.observeCaller(ctx, id, socket, processID)
		evidence = proof
		return err
	})
	if err != nil {
		return nil, err
	}
	return evidence, nil
}

func (c *TerminalConnection) observeCaller(ctx context.Context, id, socket string, processID int) (*MemberCallerEvidence, error) {
	inspect := ptyprotocol.Control{Tag: ptyprotocol.ControlInspect}
	first, err := c.control(inspect)
	if err != nil {
		return nil, err
	}
	if first.Tag != ptyprotocol.ReplyState || uint64(first.SupervisorPID) != c.peerPID {
		return nil, ErrTerminalUnverified
	}
	if first.Ended != nil {
		return nil, nil
	}
	// Native host/pty.rs::snapshot_from exposes a pending replacement
	// only to the launcher itself. A parent or descendant cannot act on it.
	if first.Relaunching && (processID != os.Getpid() || uint64(processID) != uint64(first.PanePID) || first.Marker != nil) {
		return nil, ErrTerminalUnverified
	}
	observer := runtime.Observer{Process: process.Runner{}}
	chain, err := observer.CallerAncestryTo(ctx, processID, int(first.SupervisorPID))
	if err != nil {
		return nil, err
	}
	program := int(first.PanePID)
	if first.Shell {
		if program, err = c.shellProcess(); err != nil {
			return nil, err
		}
	}
	depth := slices.Index(chain, program)
	if depth < 0 {
		return nil, nil
	}
	if depth+1 >= len(chain) || chain[depth+1] != int(first.SupervisorPID) {
		return nil, ErrTerminalUnverified
	}

	segment := chain[:depth+2]
	initial, err := observer.ObserveStarts(ctx, segment)
	if err != nil {
		return nil, err
	}
	fresh, err := c.control(inspect)
	if err != nil {
		return nil, err
	}
	if fresh.Tag != ptyprotocol.ReplyState || fresh.SupervisorPID != first.SupervisorPID ||
		fresh.PanePID != first.PanePID || fresh.Ended != nil || fresh.Shell != first.Shell ||
		fresh.Relaunching != first.Relaunching || fresh.Relaunching && (depth != 0 || fresh.Marker != nil) {
		return nil, ErrTerminalUnverified
	}
	if fresh.Shell {
		if again, err := c.shellProcess(); err != nil || again != program {
			return nil, ErrTerminalUnverified
		}
	}
	current, err := observer.ObserveStarts(ctx, segment)
	if err != nil {
		return nil, err
	}
	for _, pid := range segment {
		start, ok := initial[pid]
		if !ok || start.Start == "" || !current[pid].Same(start) {
			return nil, ErrTerminalUnverified
		}
	}
	marker, err := terminalMarker(fresh.Marker)
	if err != nil {
		return nil, err
	}
	return &MemberCallerEvidence{
		PaneID: id, Socket: socket, Depth: depth, Marker: marker, Relaunching: fresh.Relaunching, Shell: fresh.Shell, processID: processID,
		Supervisor: core.ProcessIncarnation{PID: c.peerPID, StartIdentity: current[int(first.SupervisorPID)].Start},
		Program:    core.ProcessIncarnation{PID: uint64(program), StartIdentity: current[program].Start},
	}, nil
}

// ErrShellUnreported: a supervisor of an older version cannot name the shell
// it runs, so nobody in that shell can be proven.
var ErrShellUnreported = errors.New("the terminal's supervisor is older and cannot name its shell")

// shellProcess asks the supervisor which process its shell is.
func (c *TerminalConnection) shellProcess() (int, error) {
	features, err := c.control(ptyprotocol.Control{Tag: ptyprotocol.ControlFeatures})
	if err != nil || features.Tag != ptyprotocol.ReplyFeatures || features.Features&ptyprotocol.FeatureShellProcess == 0 {
		return 0, ErrShellUnreported
	}
	reply, err := c.control(ptyprotocol.Control{Tag: ptyprotocol.ControlShellProcess})
	if err != nil {
		return 0, err
	}
	if reply.Tag != ptyprotocol.ReplyShellProcess || reply.PanePID == 0 {
		return 0, ErrTerminalUnverified
	}
	return int(reply.PanePID), nil
}

// WaitLauncher waits until the parent launcher is listening for the result.
func (e MemberCallerEvidence) WaitLauncher(ctx context.Context, root home.Root) error {
	return e.withCurrentCaller(ctx, root, func(connection *TerminalConnection, _ *MemberCallerEvidence) error {
		reply, err := connection.control(ptyprotocol.Control{Tag: ptyprotocol.ControlWaitLauncher})
		if err != nil {
			return err
		}
		if reply.Tag != ptyprotocol.ReplyApplied || !reply.Applied {
			return ErrTerminalUnverified
		}
		return nil
	})
}

// PublishBinding conditionally installs the marker for the current launcher
// after Core reserves the binding. It uses the same authenticated socket as
// its final process proof, and the supervisor rechecks the program PID and key.
func (e MemberCallerEvidence) PublishBinding(ctx context.Context, root home.Root, binding core.Binding, identity core.Identity, expected *core.BindingID) (bool, error) {
	name, err := core.ValidateExistingName(string(identity.Name))
	if err != nil || name.CanonicalName() != identity.CanonicalName || binding.IdentityID != identity.ID ||
		identity.ID == "" || binding.ID == "" || !core.ValidUUID(binding.Server.ID) ||
		!e.matchesBindingEndpoint(binding) ||
		expected != nil && *expected == "" ||
		e.Shell && (expected == nil || e.Marker == nil || e.Marker.IdentityID != identity.ID) {
		return false, ErrTerminalUnverified
	}
	marker, err := output.Marshal(driverprotocol.Marker{
		Name: string(identity.Name), CanonicalName: identity.CanonicalName, IdentityID: string(identity.ID),
		BindingID: string(binding.ID), ServerID: binding.Server.ID, PanePID: binding.PanePID,
	})
	if err != nil || len(marker) > 2048 {
		return false, ErrTerminalUnverified
	}
	request := ptyprotocol.Control{Tag: ptyprotocol.ControlPublishIf, PanePID: uint32(binding.PanePID),
		Key: string(binding.ID), Marker: string(marker)}
	if expected != nil {
		key := string(*expected)
		request.ExpectedKey = &key
	}
	var applied bool
	err = e.withCurrentCaller(ctx, root, func(connection *TerminalConnection, _ *MemberCallerEvidence) error {
		reply, err := connection.control(request)
		if err != nil {
			return err
		}
		if reply.Tag != ptyprotocol.ReplyApplied {
			return ErrTerminalUnverified
		}
		applied = reply.Applied
		return nil
	})
	return applied, err
}

// ClearBinding compensates publication only while the authenticated member
// still advertises the exact binding. The supervisor compares the key again.
func (e MemberCallerEvidence) ClearBinding(ctx context.Context, root home.Root, binding core.Binding) (bool, error) {
	if e.Relaunching || binding.ID == "" || binding.IdentityID == "" || !core.ValidUUID(binding.Server.ID) ||
		!e.matchesBindingEndpoint(binding) && !e.matchesKeptBinding(binding) {
		return false, ErrTerminalUnverified
	}
	var applied bool
	err := e.withCurrentCaller(ctx, root, func(connection *TerminalConnection, current *MemberCallerEvidence) error {
		marker := current.Marker
		if marker == nil || marker.BindingID != binding.ID || marker.IdentityID != binding.IdentityID ||
			marker.ServerID != binding.Server.ID || marker.PanePID != binding.PanePID {
			return nil
		}
		reply, err := connection.control(ptyprotocol.Control{Tag: ptyprotocol.ControlClear, Key: string(binding.ID)})
		if err != nil {
			return err
		}
		if reply.Tag != ptyprotocol.ReplyApplied {
			return ErrTerminalUnverified
		}
		applied = reply.Applied
		return nil
	})
	return applied, err
}

func (e MemberCallerEvidence) matchesServer(binding core.Binding) bool {
	return binding.Server.Host == "pty" && binding.PaneID == e.PaneID && binding.Server.Socket == e.Socket &&
		binding.Server.PID == e.Supervisor.PID && binding.Server.StartTime == e.Supervisor.StartIdentity
}

// matchesKeptBinding is the binding a kept terminal keeps while its shell runs.
func (e MemberCallerEvidence) matchesKeptBinding(binding core.Binding) bool {
	return e.Shell && e.matchesServer(binding) && e.Marker != nil && binding.PanePID == e.Marker.PanePID
}

func (e MemberCallerEvidence) matchesBindingEndpoint(binding core.Binding) bool {
	return e.matchesServer(binding) &&
		binding.PanePID == e.Program.PID && binding.PaneIncarnation != nil && *binding.PaneIncarnation == e.Program.StartIdentity
}

func (e MemberCallerEvidence) withCurrentCaller(ctx context.Context, root home.Root, action func(*TerminalConnection, *MemberCallerEvidence) error) error {
	if !exactMemberPath(root, e.PaneID, e.Socket) || e.Supervisor.PID == 0 || e.processID <= 0 {
		return ErrTerminalUnverified
	}
	ctx, cancel := context.WithTimeout(ctx, terminalBudget)
	defer cancel()
	client, err := dialMember(ctx, e.Socket, e.Supervisor.PID)
	if err != nil {
		return err
	}
	defer client.Close()
	return client.withDeadline(ctx, func() error {
		if err := client.hello(); err != nil {
			return err
		}
		current, err := client.observeCaller(ctx, e.PaneID, e.Socket, e.processID)
		if err != nil {
			return err
		}
		if current == nil || current.Supervisor != e.Supervisor || current.Program != e.Program ||
			current.Relaunching != e.Relaunching || current.Shell != e.Shell {
			return ErrTerminalUnverified
		}
		return action(client, current)
	})
}
