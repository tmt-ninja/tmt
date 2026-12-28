//go:build darwin || linux

package host

import (
	"context"
	"errors"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var (
	ErrExternalPromptUnsupported = errors.New("external host cannot prompt the bound agent")
	ErrExternalAwaitingApproval  = errors.New("the external agent is awaiting approval")
)

// PromptExternal sends one typed prompt after proving the binding and its
// channel fence. Only ErrExternalPromptUnsupported permits raw fallback.
func PromptExternal(ctx context.Context, root home.Root, runner ports.Process, identity core.Identity, binding core.Binding,
	text string, asWritten bool,
) (ports.DeliveryOutcome, error) {
	driver, err := prepareExternalDelivery(ctx, root, runner, identity, binding)
	if err != nil {
		return ports.DeliveryNotStarted, err
	}
	if !driver.supports(driverprotocol.OpInput) {
		return ports.DeliveryNotStarted, ErrDriverUnavailable
	}
	if !driver.supports(driverprotocol.OpPrompt) {
		return ports.DeliveryNotStarted, ErrExternalPromptUnsupported
	}
	if err := driver.checkInput(ctx, binding.Server.Socket, binding.PaneID); err != nil {
		return ports.DeliveryNotStarted, err
	}
	if err := runtime.RefuseShell(ctx, binding.PanePID); !asWritten && err != nil {
		return ports.DeliveryNotStarted, err
	}
	err = driver.deliver(ctx, driverprotocol.OpPrompt, driverprotocol.PromptRequest{
		Socket: binding.Server.Socket, PaneID: binding.PaneID, Text: text,
	})
	if err == nil {
		return ports.DeliveryDelivered, nil
	}
	var refused *driverprotocol.DriverError
	if errors.As(err, &refused) {
		switch refused.Code {
		case driverprotocol.ErrorUnsupported, driverprotocol.ErrorNoAgent:
			return ports.DeliveryNotStarted, errors.Join(ErrExternalPromptUnsupported, err)
		case driverprotocol.ErrorBlocked:
			return ports.DeliveryNotStarted, errors.Join(ErrExternalAwaitingApproval, err)
		case driverprotocol.ErrorNotReady, driverprotocol.ErrorNotFound, driverprotocol.ErrorBadRequest:
			return ports.DeliveryNotStarted, err
		}
	}
	if driverInputDidNotStart(err) {
		return ports.DeliveryNotStarted, err
	}
	return ports.DeliveryUncertain, err
}

// DeliverExternal pastes then submits exactly once through the approved host.
// A failure after a possible paste is uncertain, including cancellation.
func DeliverExternal(ctx context.Context, root home.Root, runner ports.Process, identity core.Identity, binding core.Binding,
	text string, beforeSubmit time.Duration, asWritten bool,
) (ports.DeliveryOutcome, error) {
	driver, err := prepareExternalDelivery(ctx, root, runner, identity, binding)
	if err != nil {
		return ports.DeliveryNotStarted, err
	}
	if !driver.supports(driverprotocol.OpInput) {
		return ports.DeliveryNotStarted, ErrDriverUnavailable
	}
	return driver.inputStaged(ctx, binding.Server.Socket, binding.PaneID, text, beforeSubmit, shellCheck(ctx, binding.PanePID, asWritten), func() error {
		return driver.verifyDelivery(ctx, root, identity, binding)
	})
}

// SendExternal is native ExternalDriver session send to a bound agent
// (host/external/session.rs prompt, then input_at): the driver's prompt
// when it offers one, and the staged input only when prompt is unsupported
// or finds no agent. ready, when set, rechecks the recipient before each
// attempt; false sends nothing.
func SendExternal(ctx context.Context, root home.Root, runner ports.Process, identity core.Identity, binding core.Binding,
	text string, beforeSubmit time.Duration, asWritten bool, ready func(context.Context) bool,
) (ports.DeliveryOutcome, error) {
	if ready != nil && !ready(ctx) {
		return ports.DeliveryNotStarted, nil
	}
	outcome, err := PromptExternal(ctx, root, runner, identity, binding, text, asWritten)
	if outcome != ports.DeliveryNotStarted || !errors.Is(err, ErrExternalPromptUnsupported) {
		return outcome, err
	}
	if ready != nil && !ready(ctx) {
		return ports.DeliveryNotStarted, nil
	}
	return DeliverExternal(ctx, root, runner, identity, binding, text, beforeSubmit, asWritten)
}

// InputExternalPane is native Host::send on an external host for a Pane
// route (host/external/session.rs send -> input_at): the pane was refreshed
// before preparation, so no marker or identity is verified here. A driver
// that is not approved or offers no input sends nothing.
func InputExternalPane(ctx context.Context, root home.Root, runner ports.Process, server core.ServerEvidence, paneID string,
	panePID uint64, text string, beforeSubmit time.Duration, asWritten bool,
) (ports.DeliveryOutcome, error) {
	driver, _, err := externalDriverFor(ctx, root, runner, server.Host)
	if err != nil {
		return ports.DeliveryNotStarted, err
	}
	if driver == nil || !driver.supports(driverprotocol.OpInput) || !driver.grammar.IsPaneID(paneID) {
		return ports.DeliveryNotStarted, ErrDriverUnavailable
	}
	return driver.inputStaged(ctx, server.Socket, paneID, text, beforeSubmit, shellCheck(ctx, panePID, asWritten), nil)
}

// shellCheck refuses a shell in front, unless a person's own text goes there.
func shellCheck(ctx context.Context, panePID uint64, asWritten bool) func() error {
	return func() error {
		if asWritten {
			return nil
		}
		return runtime.RefuseShell(ctx, panePID)
	}
}

// inputStaged is native input_at: paste without Enter, wait, then Enter
// alone. A paste refused as unsupported, not_found or bad_request, or one
// that never ran, sent nothing; any failure after a possible paste is
// uncertain. beforeText runs before the paste and again last before the Enter;
// beforeEnter, when set, re-verifies the recipient first.
func (d *externalDriver) inputStaged(ctx context.Context, socket, paneID, text string, beforeSubmit time.Duration,
	beforeText, beforeEnter func() error,
) (ports.DeliveryOutcome, error) {
	if err := d.checkInput(ctx, socket, paneID); err != nil {
		return ports.DeliveryNotStarted, err
	}
	if err := beforeText(); err != nil {
		return ports.DeliveryNotStarted, err
	}
	request := driverprotocol.InputRequest{Socket: socket, PaneID: paneID, Text: text}
	if err := d.deliver(ctx, driverprotocol.OpInput, request); err != nil {
		if driverInputDidNotStart(err) {
			return ports.DeliveryNotStarted, err
		}
		var refused *driverprotocol.DriverError
		if errors.As(err, &refused) {
			switch refused.Code {
			case driverprotocol.ErrorUnsupported, driverprotocol.ErrorNotFound, driverprotocol.ErrorBadRequest:
				return ports.DeliveryNotStarted, err
			}
		}
		return ports.DeliveryUncertain, delivery.AtStage(delivery.StagePaste, err)
	}
	// Native input_at: everything after the paste fails in Submit.
	if err := delivery.WaitBeforeSubmit(ctx, beforeSubmit); err != nil {
		return ports.DeliveryUncertain, delivery.AtStage(delivery.StageSubmit, err)
	}
	if beforeEnter != nil {
		if err := beforeEnter(); err != nil {
			return ports.DeliveryUncertain, delivery.AtStage(delivery.StageSubmit, err)
		}
	}
	if err := d.checkInput(ctx, socket, paneID); err != nil {
		return ports.DeliveryUncertain, err
	}
	if err := beforeText(); err != nil {
		return ports.DeliveryUncertain, delivery.AtStage(delivery.StageSubmit, err)
	}
	request.Text, request.Enter = "", true
	if err := d.deliver(ctx, driverprotocol.OpInput, request); err != nil {
		return ports.DeliveryUncertain, delivery.AtStage(delivery.StageSubmit, err)
	}
	return ports.DeliveryDelivered, nil
}

func prepareExternalDelivery(ctx context.Context, root home.Root, runner ports.Process, identity core.Identity,
	binding core.Binding,
) (*externalDriver, error) {
	ctx, cancel := context.WithTimeout(ctx, externalFocusBudget)
	defer cancel()
	if !validFocusServer(binding.Server) || binding.PaneIncarnation == nil {
		return nil, ErrExternalFocusChanged
	}
	driver, _, err := externalDriverFor(ctx, root, runner, binding.Server.Host)
	if err != nil {
		return nil, err
	}
	if driver == nil || !driver.supports(driverprotocol.OpSnapshot) || !driver.grammar.IsPaneID(binding.PaneID) {
		return nil, ErrDriverUnavailable
	}
	if err := driver.verifyDelivery(ctx, root, identity, binding); err != nil {
		return nil, err
	}
	return driver, nil
}

func (d *externalDriver) verifyDelivery(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding) error {
	ctx, cancel := context.WithTimeout(ctx, externalFocusBudget)
	defer cancel()
	probe, err := d.observePanes(ctx, binding.Server, []string{binding.PaneID})
	if err != nil {
		return err
	}
	state, _ := core.EvaluateBinding(identity, &binding, probe)
	if state != core.BindingActive {
		return ErrExternalFocusChanged
	}
	_, err = delivery.CheckChannelEvidence(ctx, d.runner, root, channel.PaneAddress{
		Server: probe.Server, PaneID: probe.Panes[0].ID, PanePID: probe.Panes[0].PID,
	}, binding.ID)
	return err
}

func (d *externalDriver) deliver(ctx context.Context, op driverprotocol.Op, request any) error {
	output, err := d.run(ctx, op, request)
	if err != nil {
		return err
	}
	refused, invalid := driverprotocol.DecodeDone(op, output)
	if invalid != nil {
		return invalid
	}
	if refused != nil {
		return refused
	}
	return nil
}

func driverInputDidNotStart(err error) bool {
	return errors.Is(err, ErrDriverUnavailable) || errors.Is(err, errDriverCallNotStarted) || errors.Is(err, process.ErrChildNotStarted)
}

func (d *externalDriver) checkInput(ctx context.Context, socket, paneID string) error {
	return channel.CheckMember(ctx, func() (string, error) {
		if !d.supports(driverprotocol.OpCapture) {
			return "", nil
		}
		reply, err := callExternalDriver[driverprotocol.CaptureRequest, driverprotocol.CaptureResponse](ctx, d, driverprotocol.CaptureRequest{Socket: socket, PaneID: paneID})
		return reply.Text, err
	})
}
