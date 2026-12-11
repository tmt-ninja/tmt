package host

import (
	"context"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// OffersAgentNames is native host.rs offers_agent_names for a binding on an
// approved external host: only when its approved driver declares
// name-agent. It runs no driver; tmux and the built-in host have none.
func (a ExternalApprovals) OffersAgentNames(host string) bool {
	if host == "tmux" || host == "pty" {
		return false
	}
	for _, approval := range a.records {
		if approval.reason == "" && approval.record.Name == host &&
			slices.Contains(approval.caps.Ops, driverprotocol.OpNameAgent.String()) {
			return true
		}
	}
	return false
}

// ProbeExternalAgentName is native run_command/agent_name.rs
// Effects::probe: one scoped snapshot of the binding's pane. active is
// whether the binding is still the pane's (evaluate_binding Active), and
// name is the agent name the host reports there, or nil.
func ProbeExternalAgentName(ctx context.Context, root home.Root, runner ports.Process, identity core.Identity,
	binding core.Binding,
) (active bool, name *string, err error) {
	driver, err := externalBindingDriver(ctx, root, runner, binding, driverprotocol.OpSnapshot)
	if err != nil {
		return false, nil, err
	}
	probe, err := driver.observeScopedPanes(ctx, binding.Server, []string{binding.PaneID}, nil, dropUnsampled,
		func(pane driverprotocol.Pane) {
			if pane.ID == binding.PaneID {
				name = pane.AgentName
			}
		})
	if err != nil {
		return false, nil, err
	}
	state, _ := core.EvaluateBinding(identity, &binding, probe)
	return state == core.BindingActive, name, nil
}

// NameExternalAgent is native host.rs name_agent on an approved external
// host (external/session.rs call_name_agent): one name-agent call with the
// identity's name and no probe first. set is false when the driver offers
// no agent names (AgentNaming::NotLinked).
func NameExternalAgent(ctx context.Context, root home.Root, runner ports.Process, binding core.Binding,
	identity core.Identity,
) (set bool, err error) {
	if identity.ID != binding.IdentityID {
		return false, nil
	}
	driver, _, err := externalDriverFor(ctx, root, runner, binding.Server.Host)
	if err != nil {
		return false, err
	}
	if driver == nil {
		return false, ErrDriverUnavailable
	}
	if !driver.supports(driverprotocol.OpNameAgent) {
		return false, nil
	}
	name := string(identity.Name)
	err = driver.deliver(ctx, driverprotocol.OpNameAgent, driverprotocol.NameAgentRequest{
		Socket: binding.Server.Socket, PaneID: binding.PaneID, PanePID: binding.PanePID, BindingID: string(binding.ID), Name: &name,
	})
	return err == nil, err
}
