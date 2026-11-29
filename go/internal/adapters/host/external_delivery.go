//go:build darwin || linux

package host

import (
	"context"
	"errors"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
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
	text string,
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
	text string, beforeSubmit time.Duration,
) (ports.DeliveryOutcome, error) {
	driver, err := prepareExternalDelivery(ctx, root, runner, identity, binding)
	if err != nil {
		return ports.DeliveryNotStarted, err
	}
	if !driver.supports(driverprotocol.OpInput) {
		return ports.DeliveryNotStarted, ErrDriverUnavailable
	}
	request := driverprotocol.InputRequest{Socket: binding.Server.Socket, PaneID: binding.PaneID, Text: text}
	if err := driver.deliver(ctx, driverprotocol.OpInput, request); err != nil {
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
		return ports.DeliveryUncertain, err
	}
	if err := delivery.WaitBeforeSubmit(ctx, beforeSubmit); err != nil {
		return ports.DeliveryUncertain, err
	}
	if err := driver.verifyDelivery(ctx, root, identity, binding); err != nil {
		return ports.DeliveryUncertain, err
	}
	request.Text, request.Enter = "", true
	if err := driver.deliver(ctx, driverprotocol.OpInput, request); err != nil {
		return ports.DeliveryUncertain, err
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
