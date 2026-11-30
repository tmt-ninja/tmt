package cli

import (
	"context"
	"reflect"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Native provider_hook_command.rs::observe_bound_lifecycle_event_with seeds
// the consented source after the lifecycle commit and an exact reread. The
// frozen capture distinguishes an already-running hook from a staged startup.
func rememberClaudeStartupSource(ctx context.Context, root home.Root, store ports.Store, payload []byte, capture claude.StartupCapture) {
	prior := capture.Binding.Session
	if prior.RuntimeState != "running" || prior.Runtime == nil || prior.LaunchOwner == nil ||
		*prior.LaunchOwner != capture.Owner || prior.PlainProgram != nil ||
		ctx.Err() != nil || !commitWindowOpen(ctx, time.Now()) {
		return
	}
	session := claude.StartupSession(payload)
	if session == "" || prior.ProviderSessionID != nil && *prior.ProviderSessionID != session {
		return
	}
	usageStore, ok := store.(ports.RuntimeUsageStore)
	if !ok {
		return
	}
	deadline, _ := ctx.Deadline()
	// Keep the lifecycle's commit reserve and leave its output state alone.
	work, cancel := context.WithDeadline(ctx, deadline.Add(-hookCommitReserve))
	defer cancel()
	target, err := usageStore.ReadRuntimeUsageTarget(work, capture.Identity.ID)
	if err != nil || target == nil || target.Driver != core.DriverClaude || target.Mode != "default" || target.Session != session {
		return
	}
	current := target.Binding.Session
	if current.RuntimeState != "running" || current.Runtime == nil || *current.Runtime != *prior.Runtime ||
		current.LaunchOwner == nil || *current.LaunchOwner != capture.Owner || current.PlainProgram != nil ||
		current.ProviderSessionID == nil || *current.ProviderSessionID != session {
		return
	}
	expected, observed := capture.Binding, target.Binding
	expected.Session, observed.Session = core.BindingSessionState{}, core.BindingSessionState{}
	if !reflect.DeepEqual(expected, observed) || work.Err() != nil {
		return
	}
	locator, consented := claude.StartupUsageLocator(root, payload)
	if !consented || work.Err() != nil || !commitWindowOpen(ctx, time.Now()) {
		return
	}
	_, _ = usageStore.RememberRuntimeUsageSource(work, *target, locator)
}
