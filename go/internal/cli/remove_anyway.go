package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/tmt-ninja/tmt/go/internal/adapters/api"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func agentOf(binding core.Binding) *api.IdentityAgent {
	agent := &api.IdentityAgent{BindingID: binding.ID, Host: binding.Server.Host, Pane: binding.PaneID}
	if binding.Session.Runtime != nil {
		agent.Process = uint64(binding.Session.Runtime.PID)
	}
	return agent
}

// removeAnywayAPI takes out a member whose agent is not proven ended, after a
// person said so about exactly this agent. It signals no process: only with
// Close does the member's own supervisor end what it started. The member stays
// out, for a start that comes late finds no identity and no restore lists it.
func removeAnywayAPI(ctx context.Context, root home.Root, binder bindingCLI, identity core.Identity,
	asked api.IdentityAnyway, result *identityActionResult,
) (any, *api.Fault) {
	var binding *core.Binding
	// allowed holds while the member still has the agent of the question and
	// nobody starts another one.
	allowed := func(tx ports.StoreTx) error {
		var err error
		if binding, err = tx.Bindings().FindByIdentity(identity.ID); err != nil {
			return err
		}
		if binding == nil || binding.ID != asked.BindingID || agentOf(*binding).Process != asked.Process {
			return bindingFailure("IDENTITY_CONFLICT", fmt.Sprintf("%s got another agent or terminal meanwhile. Nothing was removed.", identity.Name), 5)
		}
		starting, err := tx.Bindings().FindStartingLaunch(binding.ID, binder.now())
		if err != nil {
			return err
		}
		operation, err := readOperation(tx, identity.ID)
		if err != nil {
			return err
		}
		if processAlive(ctx, starting) || operation != nil && operation.Working() && processAlive(ctx, operation.Worker) {
			return bindingFailure("MEMBER_STARTING", fmt.Sprintf("%s is being started. Nothing was removed; delete it once the start has ended.", identity.Name), 5)
		}
		return nil
	}
	fault := func(err error) *api.Fault {
		var failure *output.Failure
		if errors.As(err, &failure) {
			return &api.Fault{Code: failure.Code, Message: failure.Message}
		}
		return identityActionUnavailable(nil)
	}
	if asked.Close {
		if err := binder.store.Read(ctx, allowed); err != nil {
			return nil, fault(err)
		}
		if binding.Server.Host != "pty" || pty.CloseRemovedMember(ctx, root, *binding) != nil {
			return nil, &api.Fault{Code: "AGENT_RUNNING", Agent: agentOf(*binding),
				Message: fmt.Sprintf("%s's terminal did not close. Nothing was removed.", identity.Name)}
		}
	}
	err := binder.store.Write(ctx, func(tx ports.StoreTx) error {
		if err := allowed(tx); err != nil {
			return err
		}
		changed, err := tx.Identities().Retire(identity, binding, true, binder.now())
		if err == nil && !changed {
			err = bindingFailure("IDENTITY_CONFLICT", fmt.Sprintf("%s changed meanwhile. Nothing was removed.", identity.Name), 5)
		}
		return err
	})
	if err != nil {
		return nil, fault(err)
	}
	if !asked.Close {
		// The pane is nobody's now. A host that does not answer keeps its mark,
		// which names no member any more.
		_, _ = binder.clearHostMarker(ctx, *binding, identity)
		result.Agent = agentOf(*binding)
	}
	result.StillListed = takeOut(ctx, root, identity.ID)
	result.Outcome = "removed"
	return result, nil
}
