//go:build darwin || linux

package codex

import (
	"context"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// CollectUsage observes one admitted Codex sample outside the store writer.
// A nil sample means no eligible source. A sample whose Reading is nil is
// known to have reached a readable source without admitted counters.
func CollectUsage(ctx context.Context, root home.Root, runner ports.Process, identity core.Identity,
	target core.RuntimeUsageTarget, probe func(context.Context, core.Binding) (core.EndpointProbe, error),
	observedAtMs uint64,
) (*core.RuntimeUsageObservation, error) {
	binding := target.Binding
	if runner == nil || probe == nil || !filepath.IsAbs(root.Dir) || target.Driver != core.DriverCodex ||
		target.Mode != core.ResumeRuntimeEmbedded && target.Mode != core.ResumeRuntimeShared ||
		!runtime.UsageTargetEligible(identity, target) ||
		observedAtMs == 0 || observedAtMs > usage.MaxInteger {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	paths, err := currentProviderPaths()
	if err != nil || !codexUsageConsented(root, paths) {
		return nil, nil
	}
	alive, err := runtime.VerifyUsageProcesses(ctx, runner, target)
	if err != nil || !alive {
		return nil, err
	}
	endpoint, err := probe(ctx, binding)
	if err != nil {
		return nil, err
	}
	if state, pane := core.EvaluateBinding(identity, &binding, endpoint); state != core.BindingActive || pane == nil || pane.Incarnation == nil {
		return nil, nil
	}
	source, err := readUsageSource(ctx, filepath.Join(paths.home, "sessions"), target.Locator, target.Session)
	if err != nil || source == nil {
		return nil, err
	}
	fields := usage.Document(target.State)
	previous := usage.Previous(fields["consumption"])
	contextUsage := latestUsageContext(source.Tail, observedAtMs)
	var reading *usage.State
	if contextUsage != nil || previous != nil {
		reading = nextUsageCounter(source, previous, target.State != nil && previous == nil, observedAtMs)
	}
	next, counter := usage.Encode(fields, contextUsage, reading)
	alive, err = runtime.VerifyUsageProcesses(ctx, runner, target)
	if err != nil || !alive {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &core.RuntimeUsageObservation{
		Expected: target, NextState: next, Reading: counter, Locator: &source.Locator, ObservedAtMs: observedAtMs,
	}, nil
}

func codexUsageConsented(root home.Root, paths providerPaths) bool {
	hooks, err := readSettings(paths.home, "hooks.json")
	if err != nil || hooks == nil {
		return false
	}
	doc, err := decodeHookDocument(hooks)
	if err != nil {
		return false
	}
	count, err := ownedHookCount(doc, "Stop")
	if err != nil || count != 1 {
		return false
	}
	return usage.SettingsAllowed(root, "codex", filepath.Join(paths.home, "hooks.json"))
}
