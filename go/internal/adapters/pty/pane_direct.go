//go:build darwin || linux

package pty

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

// ErrPaneNotFound means no supervisor socket exists for the built-in pane.
var ErrPaneNotFound = errors.New("the built-in pane was not found")

// PaneEvidence is one built-in pane addressed by its pane ID, as native
// host/pty.rs resolve and snapshot_from observe it. Pane is zero while the
// supervisor keeps a terminal whose program has ended.
type PaneEvidence struct {
	// ReportedPanePID is the supervisor's pane PID, including for a kept pane
	// whose process has exited. Use Pane for a verified running incarnation.
	ReportedPanePID uint64
	Socket          string
	PaneID          string
	Supervisor      core.ProcessIncarnation
	Pane            core.ProcessIncarnation
	Running         bool
	Marker          *core.BindingMarker
}

// ObservePane reads the supervisor's state for paneID under root and verifies
// the supervisor owns the running pane process.
func ObservePane(ctx context.Context, root home.Root, paneID string) (PaneEvidence, error) {
	if !filepath.IsAbs(root.Dir) || !validMember(paneID) {
		return PaneEvidence{}, ErrTerminalUnverified
	}
	path := filepath.Join(root.Dir, "pty", paneID+".sock")
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return PaneEvidence{}, ErrPaneNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, terminalBudget)
	defer cancel()
	client, err := dialMember(ctx, path, 0)
	if err != nil {
		return PaneEvidence{}, err
	}
	defer client.Close()
	var evidence PaneEvidence
	err = client.withDeadline(ctx, func() error {
		var err error
		evidence, err = inspectPane(ctx, client, path, paneID)
		return err
	})
	return evidence, exchangeFailure(err)
}

// DeliverPane is native host/pty.rs input for an explicit pane: paste on one
// connection, drop it, wait, then Enter on a fresh connection. A failure
// before the paste is sent is unsent; any later failure is uncertain.
func DeliverPane(ctx context.Context, root home.Root, pane PaneEvidence, text string, beforeSubmit time.Duration, asWritten bool) (ports.DeliveryOutcome, error) {
	if len(text) > ptyprotocol.MaxPayload {
		return ports.DeliveryNotStarted, errors.New("the message exceeds the paste byte bound")
	}
	path := filepath.Join(root.Dir, "pty", pane.PaneID+".sock")
	if !filepath.IsAbs(root.Dir) || !validMember(pane.PaneID) || path != pane.Socket {
		return ports.DeliveryNotStarted, ErrTerminalUnverified
	}
	refuse := func() error {
		if asWritten {
			return nil
		}
		return runtime.RefuseShell(ctx, pane.Pane.PID)
	}
	if text != "" {
		if err := refuse(); err != nil {
			return ports.DeliveryNotStarted, err
		}
		if outcome, err := paneInput(ctx, root, pane.PaneID, ptyprotocol.Control{Tag: ptyprotocol.ControlPaste, Data: []byte(text)}); err != nil || outcome == ports.DeliveryDelivered {
			if outcome == ports.DeliveryUncertain {
				err = delivery.AtStage(delivery.StagePaste, err)
			}
			return outcome, err
		}
	}
	// Native host/pty.rs input: the pause and Enter fail in Submit.
	if err := delivery.WaitBeforeSubmit(ctx, beforeSubmit); err != nil {
		return ports.DeliveryUncertain, delivery.AtStage(delivery.StageSubmit, err)
	}
	if err := refuse(); err != nil {
		return ports.DeliveryUncertain, delivery.AtStage(delivery.StageSubmit, err)
	}
	if _, err := paneInput(ctx, root, pane.PaneID, ptyprotocol.Control{Tag: ptyprotocol.ControlEnter}); err != nil {
		return ports.DeliveryUncertain, delivery.AtStage(delivery.StageSubmit, err)
	}
	return ports.DeliveryDelivered, nil
}

// paneInput is native host/pty.rs connection then one control: a connection
// failure is unsent. Only a whole-paste refusal proves the same after submission.
// A headless member gets pasted text as a message, which is then delivered.
func paneInput(ctx context.Context, root home.Root, pane string, control ptyprotocol.Control) (ports.DeliveryOutcome, error) {
	path, whole := filepath.Join(root.Dir, "pty", pane+".sock"), ctx
	ctx, cancel := context.WithTimeout(ctx, terminalBudget)
	defer cancel()
	client, err := dialMember(ctx, path, 0)
	if err != nil {
		return ports.DeliveryNotStarted, err
	}
	defer client.Close()
	if err := client.withDeadline(ctx, client.hello); err != nil {
		return ports.DeliveryNotStarted, err
	}
	if control.Tag == ptyprotocol.ControlPaste {
		if headless, err := client.headless(ctx); err != nil {
			return ports.DeliveryNotStarted, err
		} else if headless {
			return messageHeadless(whole, root, pane, string(control.Data))
		}
		return sendPaste(ctx, client, control)
	}
	return ports.DeliveryUncertain, sendMemberInput(ctx, client, control)
}

func inspectPane(ctx context.Context, client *TerminalConnection, path, paneID string) (PaneEvidence, error) {
	if err := client.hello(); err != nil {
		return PaneEvidence{}, err
	}
	state, err := client.control(ptyprotocol.Control{Tag: ptyprotocol.ControlInspect})
	if err != nil {
		return PaneEvidence{}, err
	}
	return paneEvidenceFromState(ctx, state, client.peerPID, path, paneID, process.Runner{})
}

// paneEvidenceFromState is native host/pty.rs resolve (:491-534) of a pane
// named directly: the supervisor's state, the pair it reports, and both
// starts, each refusal with native's reason. Two refusals are Go's own and
// stay bare: a supervisor that is not the connection's peer, and a
// relaunched launcher that has not bound (native's resolve does not ask;
// its snapshot does).
func paneEvidenceFromState(ctx context.Context, state ptyprotocol.ControlReply, peerPID uint64, path, paneID string, runner ports.Process) (PaneEvidence, error) {
	if state.Tag != ptyprotocol.ReplyState {
		return PaneEvidence{}, hostEvidence("the supervisor did not return state")
	}
	marker, err := terminalMarker(state.Marker)
	if err != nil {
		return PaneEvidence{}, hostEvidence("the supervisor returned an invalid marker")
	}
	if state.Relaunching || uint64(state.SupervisorPID) != peerPID {
		return PaneEvidence{}, ErrTerminalUnverified
	}
	running := state.Ended == nil && !state.Shell
	observer := runtime.Observer{Process: runner}
	pids := []int{int(state.SupervisorPID)}
	if running {
		if err := verifyPanePair(ctx, observer, state.PanePID, state.SupervisorPID); err != nil {
			return PaneEvidence{}, err
		}
		pids = append(pids, int(state.PanePID))
	}
	starts, err := observer.ObserveStarts(ctx, pids)
	if err != nil {
		if failure := process.RunFailure(err); failure != nil {
			return PaneEvidence{}, &HostFailure{Process: failure}
		}
		return PaneEvidence{}, ErrTerminalUnverified
	}
	if starts[pids[0]].Start == "" {
		return PaneEvidence{}, hostEvidence("the supervisor process is unverified")
	}
	evidence := PaneEvidence{Socket: path, PaneID: paneID, Running: running, Marker: marker, ReportedPanePID: uint64(state.PanePID),
		Supervisor: core.ProcessIncarnation{PID: uint64(state.SupervisorPID), StartIdentity: starts[pids[0]].Start}}
	if running {
		if starts[pids[1]].Start == "" {
			return PaneEvidence{}, hostEvidence("the pane process is unverified")
		}
		evidence.Pane = core.ProcessIncarnation{PID: uint64(state.PanePID), StartIdentity: starts[pids[1]].Start}
	}
	return evidence, nil
}
