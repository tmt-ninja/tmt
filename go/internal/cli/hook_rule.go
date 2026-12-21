package cli

import (
	"context"
	"os"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// ruleHookBudget bounds the whole callback, from input through both stores.
const ruleHookBudget = 500 * time.Millisecond

// observeRuleHook never learns a session or grants permission. Only an
// already admitted managed process may contribute a rule observation.
func (app application) observeRuleHook(ctx context.Context, root home.Root, inv invocation) {
	if len(inv.operands) != 1 || app.caller.lookup == nil || app.stdin == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, ruleHookBudget)
	defer cancel()
	raw, _ := app.caller.lookup(hookLaunchEnv)
	launch, ok := decodeHookCoordinates(raw)
	if !ok {
		return
	}
	provider := inv.operands[0]
	deadline, _ := ctx.Deadline()
	body, err := process.ReadInputStdinFor(app.stdin, drivers.RuleHookInputLimit, time.Until(deadline))
	if err != nil {
		return
	}
	hook, ok := drivers.DecodeRuleHook(provider, body)
	if !ok {
		return
	}
	if explicit, _ := app.caller.lookup(home.EnvHome); explicit == "" {
		return
	}
	if provider == "codex" && codexChannelHook(app.caller.lookup) {
		return
	}
	store, err := openExistingHookStore(ctx, root)
	if err != nil || store == nil {
		return
	}
	defer store.Close()
	match, err := store.MatchDigestHook(ctx, launch.IdentityID, hook.Event)
	if err != nil || match == nil {
		return
	}
	claim, probe, failure, handled := app.observeVerifiedHookCaller(ctx, root)
	if !handled {
		claim, probe, failure = app.caller.observeHook(ctx)
	}
	if failure != nil {
		return
	}
	capture, ok := readHookCapture(ctx, store, &launch, claim, probe)
	if !ok {
		return
	}
	b := capture.Binding
	s := b.Session
	if s.RuntimeState != "running" || s.Runtime == nil || s.PlainProgram != nil ||
		s.LaunchOwner == nil || *s.LaunchOwner != launch.Owner ||
		s.ProviderSessionID == nil || *s.ProviderSessionID != hook.Session {
		return
	}
	observer := runtime.Observer{Process: process.Runner{}}
	switch provider {
	case "claude":
		main, err := claude.ProveActivityRuntime(ctx, hook.Session, capture, observer)
		if err != nil || main.PID == 0 || main != *s.Runtime {
			return
		}
	case "codex":
		owner := runtime.Incarnation{PID: int(launch.Owner.PID), Start: launch.Owner.StartIdentity}
		main, err := observer.ProveEmbeddedCodexHook(ctx, capture.Identity, b, probe, owner, os.Getpid())
		if err != nil || !main.Valid() || uint64(main.PID) != s.Runtime.PID || main.Start != s.Runtime.StartIdentity {
			return
		}
	default:
		return
	}
	// A lost observation must leave session learning and the provider's
	// permission decision untouched, even on a conflict or timeout.
	_ = store.ObserveDigestHook(ctx, b, match, provider, hookNowMs())
}
