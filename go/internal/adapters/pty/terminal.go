//go:build darwin || linux

package pty

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

var ErrTerminalUnverified = errors.New("could not verify the built-in terminal binding")
var errTerminalProtocol = errors.New("unexpected built-in terminal frame")

const terminalBudget = 3 * time.Second

const startingReason = "a relaunched launcher has not bound yet"

// TerminalStarting reports that a terminal could not be opened because a
// program is being started in it and has not bound yet.
func TerminalStarting(err error) bool {
	var failure *HostFailure
	return errors.As(err, &failure) && failure.Reason == startingReason
}

// ErrHostBusy: the supervisor answered, and this computer took too long to tell
// which processes run there.
var ErrHostBusy = errors.New("the computer took too long to read the terminal's processes")

func terminalUnread(err error) bool {
	var failure *HostFailure
	return errors.Is(err, ErrHostBusy) || errors.As(err, &failure) && errors.Is(failure.IO, ErrHostBusy)
}

// TerminalSilent reports that a supervisor did not answer within its time.
func TerminalSilent(err error) bool {
	var failure *HostFailure
	return errors.Is(err, context.DeadlineExceeded) || errors.As(err, &failure) &&
		(errors.Is(failure.IO, context.DeadlineExceeded) || errors.Is(failure.IO, os.ErrDeadlineExceeded))
}

// TerminalConnection is a single authenticated supervisor connection.
type TerminalConnection struct {
	socket  *net.UnixConn
	decoder *ptyprotocol.Decoder
	peerPID uint64
}

// OpenTerminal inspects the same connection that Attach will take over. It
// accepts only the exact member socket under the resolved Go root.
func OpenTerminal(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding) (*TerminalConnection, error) {
	return openTerminal(ctx, root, identity, binding, false)
}

// OpenTerminalState is OpenTerminal with the supervisor's own answer to
// whether the program runs, is suspended or has ended, or a shell runs there.
func OpenTerminalState(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding) (*TerminalConnection, TerminalState, error) {
	return openTerminalState(ctx, root, identity, binding, false, process.Runner{})
}

func openTerminal(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding, runningOnly bool) (*TerminalConnection, error) {
	client, _, err := openTerminalState(ctx, root, identity, binding, runningOnly, process.Runner{})
	return client, err
}

func openTerminalState(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding, runningOnly bool, runner ports.Process) (*TerminalConnection, TerminalState, error) {
	if identity.ID == "" {
		return nil, TerminalState{}, ErrTerminalUnverified
	}
	return inspectMember(ctx, root, binding, runningOnly, func(ctx context.Context, answer ptyprotocol.ControlReply) (core.EndpointProbe, error) {
		reads := &timedReads{Process: runner}
		probe, err := verifyTerminal(ctx, identity, binding, answer, reads)
		if err != nil && reads.late {
			err = &HostFailure{IO: ErrHostBusy} // The supervisor did answer.
		}
		return probe, err
	})
}

// timedReads notes that a process read came too late. The proofs above it
// answer only "unverified" for that.
type timedReads struct {
	ports.Process
	late bool
}

func (r *timedReads) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	bounded, err := r.Process.Run(ctx, spec)
	r.late = r.late || errors.Is(err, context.DeadlineExceeded)
	return bounded, err
}

// SnapshotMember is native PtyDriver::snapshot (host/pty.rs:545-636) of a
// recorded member: the supervisor's one pane as it is now, with its marker
// whatever it names, for reconcile_observed. Any error is an endpoint
// failure and never evidence that the binding was lost.
func SnapshotMember(ctx context.Context, root home.Root, binding core.Binding) (core.EndpointProbe, error) {
	member, state, err := inspectMember(ctx, root, binding, false, func(ctx context.Context, answer ptyprotocol.ControlReply) (core.EndpointProbe, error) {
		return snapshotFromState(ctx, binding, answer, process.Runner{})
	})
	if err != nil {
		return core.EndpointProbe{}, err
	}
	_ = member.Close()
	return state.Probe, nil
}

// ProbeMember is native PtyDriver::probe (host/pty.rs:812-836) of a
// recorded member for presence: a supervisor that is gone or another
// incarnation is Dead, one that cannot be observed is Unknown, and otherwise
// the supervisor's snapshot is Live, with the running program's working
// directory (display only). A failed snapshot is Unknown, never loss.
func ProbeMember(ctx context.Context, root home.Root, binding core.Binding) (core.EndpointProbe, string, error) {
	if binding.Server.Host != "pty" || binding.Server.PID == 0 || binding.Server.PID > (1<<31)-1 {
		return core.EndpointProbe{}, "", nil
	}
	observed, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, int(binding.Server.PID))
	if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
		return core.EndpointProbe{}, "", err
	}
	switch observed.Match(runtime.Incarnation{PID: int(binding.Server.PID), Start: binding.Server.StartTime}) {
	case runtime.Gone:
		return core.EndpointProbe{State: core.EndpointProbeDead}, "", nil
	case runtime.Unknown:
		return core.EndpointProbe{}, "", nil
	}
	var cwd string
	member, state, err := inspectMember(ctx, root, binding, false, func(ctx context.Context, answer ptyprotocol.ControlReply) (core.EndpointProbe, error) {
		// Native reads the directory before the start observation.
		if answer.Ended == nil && !answer.Shell {
			cwd, _ = sys.ProcessCwd(int(answer.PanePID))
		}
		return snapshotFromState(ctx, binding, answer, process.Runner{})
	})
	if err != nil {
		return core.EndpointProbe{}, "", nil
	}
	_ = member.Close()
	return state.Probe, cwd, nil
}

// inspectMember dials the exact member socket under the resolved root,
// inspects it once and judges the answer with observe.
func inspectMember(ctx context.Context, root home.Root, binding core.Binding, runningOnly bool,
	observe func(context.Context, ptyprotocol.ControlReply) (core.EndpointProbe, error),
) (*TerminalConnection, TerminalState, error) {
	var state TerminalState
	ctx, cancel := context.WithTimeout(ctx, terminalBudget)
	defer cancel()
	pane, server := binding.PaneID, binding.Server
	if !filepath.IsAbs(root.Dir) || server.Host != "pty" || !validMember(pane) ||
		binding.ID == "" || server.ID == "" || server.PID == 0 || server.PID > (1<<31)-1 ||
		binding.PanePID == 0 || binding.PanePID > (1<<31)-1 {
		return nil, state, ErrTerminalUnverified
	}
	dir := filepath.Join(root.Dir, "pty")
	path := filepath.Join(dir, pane+".sock")
	if server.Socket != path || len(path) > 100 {
		return nil, state, ErrTerminalUnverified
	}
	client, err := dialMember(ctx, path, server.PID)
	if err != nil {
		return nil, state, err
	}
	socket := client.socket
	accepted := false
	defer func() {
		if !accepted {
			_ = client.Close()
		}
	}()
	if err := client.withDeadline(ctx, func() error {
		if err := client.hello(); err != nil {
			return err
		}
		answer, err := client.control(ptyprotocol.Control{Tag: ptyprotocol.ControlInspect})
		if err != nil {
			return err
		}
		if runningOnly && (answer.Ended != nil || answer.Shell) {
			return ErrTerminalUnverified
		}
		probe, err := observe(ctx, answer)
		if err != nil {
			return err
		}
		state = TerminalState{Paused: answer.Paused, Ended: answer.Ended, Shell: answer.Shell, KeyIdleMs: answer.KeyIdleMs, Probe: probe}
		return nil
	}); err != nil {
		// A reason of the host's own is kept; so is Go's bare refusal (a
		// kept terminal where a running one was asked for, a frame the
		// protocol does not allow). Anything else failed on the
		// connection: HostError::Pty.
		return nil, TerminalState{}, exchangeFailure(err)
	}
	if socket.SetDeadline(time.Time{}) != nil {
		return nil, TerminalState{}, ErrTerminalUnverified
	}
	accepted = true
	return client, state, nil
}

// dialMember pins a verified peer on the selected root socket.
func dialMember(ctx context.Context, path string, supervisorPID uint64) (*TerminalConnection, error) {
	client, err := dialVerifiedPTY(ctx, path, supervisorPID)
	switch {
	case err == nil:
		return client, nil
	case errors.Is(err, errSocketDirectoryNotPrivate):
		// Native connection (host/pty.rs :75-90).
		return nil, hostEvidence("the socket directory is not private")
	case errors.Is(err, ErrTerminalUnverified), errors.Is(err, errMemberNotSocket):
		// Go's own refusals: the entry's type and mode, the peer's user
		// and process. Native asks none of them and has no reason for one.
		return nil, ErrTerminalUnverified
	default:
		// The look at the socket or the connection failed: HostError::Pty.
		return nil, &HostFailure{IO: err}
	}
}

// exchangeFailure classes what an exchange with a supervisor returned: a
// reason of the host's own is kept, Go's bare refusal and a frame the
// protocol does not allow are the unverified terminal, and anything else
// failed on the connection (HostError::Pty).
func exchangeFailure(err error) error {
	var failure *HostFailure
	switch {
	case err == nil:
		return nil
	case errors.As(err, &failure):
		return failure
	case errors.Is(err, ErrTerminalUnverified), errors.Is(err, errTerminalProtocol):
		return ErrTerminalUnverified
	}
	return &HostFailure{IO: err}
}

var (
	errSocketDirectoryNotPrivate = errors.New("the socket directory is not private")
	errMemberNotSocket           = errors.New("the member path is not a socket")
)

// dialVerifiedPTY retains the connection failure so auxiliary terminal
// submission can distinguish an absent endpoint from unconfirmed admission.
func dialVerifiedPTY(ctx context.Context, path string, supervisorPID uint64) (*TerminalConnection, error) {
	if !privateTerminalPath(filepath.Dir(path), os.ModeDir) {
		return nil, errSocketDirectoryNotPrivate
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode().Type() != os.ModeSocket {
		return nil, errMemberNotSocket
	}
	if !privateMemberEntry(info, os.ModeSocket) {
		return nil, ErrTerminalUnverified
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		return nil, err
	}
	socket := conn.(*net.UnixConn)
	uid, pid, err := sys.UnixPeer(socket)
	if err != nil || uid != uint32(os.Geteuid()) || pid <= 0 || supervisorPID != 0 && uint64(pid) != supervisorPID {
		_ = socket.Close()
		return nil, ErrTerminalUnverified
	}
	return &TerminalConnection{socket: socket, decoder: ptyprotocol.NewDecoder(), peerPID: uint64(pid)}, nil
}

func (c *TerminalConnection) hello() error {
	if err := c.send(ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientHello, Version: ptyprotocol.Version}); err != nil {
		return ErrTerminalUnverified
	}
	answer, err := c.receive()
	if err != nil || answer.Tag != ptyprotocol.ServerWelcome || answer.Version != ptyprotocol.Version {
		return ErrTerminalUnverified
	}
	return nil
}

func (c *TerminalConnection) withDeadline(ctx context.Context, operation func() error) error {
	deadline, _ := ctx.Deadline()
	socket := c.socket
	if err := socket.SetDeadline(deadline); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = socket.SetDeadline(time.Now()) })
	err := operation()
	if !stop() || ctx.Err() != nil {
		return ctx.Err()
	}
	// The socket can time out a moment before ctx does.
	if err != nil && !deadline.IsZero() && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	return err
}

func validMember(id string) bool {
	return id != "" && len(id) <= 40 && !strings.ContainsFunc(id, func(r rune) bool {
		return !('a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9' || r == '_')
	})
}

func privateTerminalPath(path string, kind os.FileMode) bool {
	info, err := os.Lstat(path)
	return err == nil && privateMemberEntry(info, kind)
}

func verifyTerminal(ctx context.Context, identity core.Identity, binding core.Binding, state ptyprotocol.ControlReply, runner ports.Process) (core.EndpointProbe, error) {
	if state.Relaunching {
		return core.EndpointProbe{}, hostEvidence(startingReason)
	}
	if state.Marker == nil || uint64(state.PanePID) != binding.PanePID ||
		state.Ended == nil && !state.Shell && binding.PaneIncarnation == nil {
		return core.EndpointProbe{}, ErrTerminalUnverified
	}
	probe, err := snapshotFromState(ctx, binding, state, runner)
	if err != nil {
		return core.EndpointProbe{}, err
	}
	probe.Server.ID = probe.Panes[0].Marker.ServerID
	if proof, _ := core.EvaluateBinding(identity, &binding, probe); proof != core.BindingActive {
		return core.EndpointProbe{}, ErrTerminalUnverified
	}
	return probe, nil
}

// snapshotFromState is native PtyDriver::snapshot_from: a relaunching
// launcher is inconclusive, a running program must be the supervisor's
// child, and the supervisor must be the recorded incarnation. The one pane
// carries its live incarnation (none for a kept terminal) and the marker
// as the supervisor reports it.
func snapshotFromState(ctx context.Context, binding core.Binding, state ptyprotocol.ControlReply, runner ports.Process) (core.EndpointProbe, error) {
	// The conditions and their reasons are native's, in its order
	// (host/pty.rs decode_state :164-190, snapshot_from :595-642).
	if state.Tag != ptyprotocol.ReplyState {
		return core.EndpointProbe{}, hostEvidence("the supervisor did not return state")
	}
	marker, err := terminalMarker(state.Marker)
	if err != nil {
		return core.EndpointProbe{}, hostEvidence("the supervisor returned an invalid marker")
	}
	// Native lets the launcher itself, the pane process, observe its own
	// pane to bind; no reader here is that process.
	if state.Relaunching {
		return core.EndpointProbe{}, hostEvidence(startingReason)
	}
	pids := []int{int(state.SupervisorPID)}
	running := state.Ended == nil && !state.Shell
	observer := runtime.Observer{Process: runner}
	if running {
		if err := verifyPanePair(ctx, observer, state.PanePID, state.SupervisorPID); err != nil {
			return core.EndpointProbe{}, err
		}
		pids = append(pids, int(state.PanePID))
	}
	starts, err := observer.ObserveStarts(ctx, pids)
	if err != nil {
		// HostError::Process: the command's own failure. An error that
		// is not the runner's has no native form.
		if failure := process.RunFailure(err); failure != nil {
			return core.EndpointProbe{}, &HostFailure{Process: failure}
		}
		return core.EndpointProbe{}, ErrTerminalUnverified
	}
	if uint64(state.SupervisorPID) != binding.Server.PID || starts[pids[0]].Start == "" ||
		starts[pids[0]].Start != binding.Server.StartTime {
		return core.EndpointProbe{}, hostEvidence("the supervisor incarnation changed")
	}
	var paneStart *string
	if running {
		start := starts[pids[1]].Start
		if start == "" {
			return core.EndpointProbe{}, hostEvidence("the pane process is unverified")
		}
		paneStart = &start
	}
	server := binding.Server
	server.PID, server.StartTime = uint64(state.SupervisorPID), starts[pids[0]].Start
	return core.EndpointProbe{State: core.EndpointProbeLive, Server: server,
		Panes: []core.PaneObservation{{ID: binding.PaneID, PID: uint64(state.PanePID), Incarnation: paneStart, Marker: marker}}}, nil
}

func terminalMarker(text *string) (*core.BindingMarker, error) {
	if text == nil {
		return nil, nil
	}
	var wire driverprotocol.Marker
	if json.Unmarshal([]byte(*text), &wire) != nil {
		return nil, ErrTerminalUnverified
	}
	return &core.BindingMarker{Name: core.Name(wire.Name), CanonicalName: wire.CanonicalName,
		IdentityID: core.IdentityID(wire.IdentityID), BindingID: core.BindingID(wire.BindingID),
		ServerID: wire.ServerID, PanePID: wire.PanePID}, nil
}

func (c *TerminalConnection) control(request ptyprotocol.Control) (ptyprotocol.ControlReply, error) {
	if err := c.send(ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientControl, Control: &request}); err != nil {
		return ptyprotocol.ControlReply{}, err
	}
	for {
		frame, err := c.receive()
		if err != nil {
			return ptyprotocol.ControlReply{}, err
		}
		switch frame.Tag {
		case ptyprotocol.ServerOutput, ptyprotocol.ServerResized, ptyprotocol.ServerExited:
			continue
		case ptyprotocol.ServerControl:
			if frame.Control != nil {
				return *frame.Control, nil
			}
		}
		return ptyprotocol.ControlReply{}, errTerminalProtocol
	}
}

func (c *TerminalConnection) receive() (ptyprotocol.ServerMessage, error) {
	for {
		frame, ready, err := c.decoder.NextServer()
		if ready || err != nil {
			return frame, err
		}
		if err := c.read(); err != nil {
			return ptyprotocol.ServerMessage{}, err
		}
	}
}

func (c *TerminalConnection) read() error {
	var buffer [ptyprotocol.MaxOutput]byte
	size, err := c.socket.Read(buffer[:])
	if size > 0 {
		return c.decoder.Push(buffer[:size])
	}
	return err
}

func (c *TerminalConnection) send(message ptyprotocol.ClientMessage) error {
	data := message.Encode()
	n, err := c.socket.Write(data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}

func (c *TerminalConnection) Close() error {
	if c.socket == nil {
		return nil
	}
	err := c.socket.Close()
	c.socket = nil
	return err
}

// verifyPanePair is native host/pty.rs verify_pair (:382-396): the pane
// process's pinned chain must be built (ancestry::pinned_chain, here
// runtime.Observer.PinnedCallerAncestry: every link alive or stopped, read
// with its start, no link older than its parent, no cycle, within the depth
// and the deadline) and its second link must be the supervisor. A chain
// that cannot be built is unverified, whatever the pane's parent is.
func verifyPanePair(ctx context.Context, observer runtime.Observer, pane, supervisor uint32) error {
	chain, err := observer.PinnedCallerAncestry(ctx, int(pane))
	if err != nil {
		return hostEvidence("the pane ancestry is unverified")
	}
	if len(chain) < 2 || chain[1].PID != int(supervisor) {
		return hostEvidence("the supervisor is not the pane process owner")
	}
	return nil
}
