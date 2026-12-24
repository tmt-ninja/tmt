package cli

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// startPatience is how long one start waits for a busy store in all, until its
// agent runs. With the last try it ends before a restore gives the start up,
// which is after 30 s without a change (#9066).
const startPatience = 20 * time.Second

// waitForStore gives a start its patience. A stop, unbind or removal of the
// member meanwhile calls the start off, until done or agentStarted removes the
// start's mark.
func waitForStore(ctx context.Context, root home.Root, selector string) (_ context.Context, done func()) {
	var wanted func() bool
	done = func() {}
	if selector != "" {
		if mark, err := workspace.MarkWaitingStart(root, selector); err == nil {
			var over atomic.Bool
			wanted = func() bool { return over.Load() || mark.Wanted() }
			done = func() { over.Store(true); mark.Done() }
		}
	}
	ctx = context.WithValue(ctx, startMarkKey{}, done)
	return storage.WithPatience(ctx, time.Now().Add(startPatience), wanted), done
}

type startMarkKey struct{}

// personAnswered gives a start its patience anew: the time that a person took to
// answer a question is not a wait for the store.
func personAnswered(ctx context.Context) {
	storage.RenewPatience(ctx, time.Now().Add(startPatience))
}

// agentStarted ends the wait: the start's mark goes, and no write waits longer.
func agentStarted(ctx context.Context) context.Context {
	if done, ok := ctx.Value(startMarkKey{}).(func()); ok {
		done()
	}
	return storage.WithoutPatience(ctx)
}

// calledOff replaces the refusal of a start that a person has called off.
func calledOff(ctx context.Context, failure *output.Failure) *output.Failure {
	if storage.StillWanted(ctx) {
		return failure
	}
	return bindingFailure("START_CALLED_OFF",
		"This member was stopped, unbound or removed while the start waited, so no agent was launched.", 5)
}

// stillThisStart is the last look before the agent runs.
func stillThisStart(ctx context.Context, store ports.Store, binding core.Binding, owner *core.ProcessIncarnation, nowMs uint64) *output.Failure {
	if !storage.StillWanted(ctx) {
		return calledOff(ctx, nil)
	}
	same := false
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		same, err = ownsStart(tx, binding, owner, nowMs)
		return err
	}); err != nil {
		return bindingFailure("RUN_LAUNCH_FAILED", "Could not check whether this member is still to be started here. No agent was launched.", 1)
	}
	if !same {
		return bindingFailure("RUNTIME_CONFLICT",
			"The member was unbound or started by another command before launch. No agent was launched; inspect the member and rerun this command.", 1)
	}
	return nil
}

// ownsStart says that the member has the same binding, and that no newer start
// has taken it. owner is nil for a plain program, which records no launch.
func ownsStart(tx ports.StoreTx, binding core.Binding, owner *core.ProcessIncarnation, nowMs uint64) (bool, error) {
	current, err := tx.Bindings().FindByIdentity(binding.IdentityID)
	if err != nil || current == nil || current.ID != binding.ID {
		return false, err
	}
	if owner == nil {
		return true, nil
	}
	starting, err := tx.Bindings().FindStartingLaunch(binding.ID, nowMs)
	return err == nil && starting != nil && *starting == *owner, err
}
