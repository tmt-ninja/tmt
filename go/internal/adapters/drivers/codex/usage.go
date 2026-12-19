//go:build darwin || linux

package codex

import (
	"context"
	"os"
	"path/filepath"
	"time"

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
	var family *familyContribution
	var familyWrite *core.UsageFamilyWrite
	var scan func(*os.Root, string)
	if deadline, ok := ctx.Deadline(); ok && target.Family != nil {
		scan = func(sessions *os.Root, name string) {
			// Native gives family half the remaining worker time before reading
			// the primary source. The worker still owns the final write reserve.
			scanCtx, cancel := context.WithTimeout(ctx, time.Until(deadline)/2)
			defer cancel()
			family, familyWrite = advanceCodexFamily(scanCtx, familyFiles(sessions), name, target.Session, observedAtMs, *target.Family)
		}
	}
	plan, credit := scanFor(target)
	source, err := readUsageSource(ctx, filepath.Join(paths.home, "sessions"), target.Locator, target.Session, plan, scan)
	if err != nil || source == nil {
		return nil, err
	}
	next, counter, observed := sampleCodexUsage(source, target, family, credit, observedAtMs)
	if next == nil || !observed {
		familyWrite = nil
	}
	alive, err = runtime.VerifyUsageProcesses(ctx, runner, target)
	if err != nil || !alive {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &core.RuntimeUsageObservation{
		Expected: target, NextState: next, Reading: counter, Locator: &source.Locator, ObservedAtMs: observedAtMs, Family: familyWrite,
	}, nil
}

// UsageConsented is native setup::usage_consented for Codex
// (setup/mod.rs:179-200), on the same files the queued collector reads.
func UsageConsented(root home.Root) bool {
	paths, err := currentProviderPaths()
	return err == nil && codexUsageConsented(root, paths)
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

// CollectQueuedUsage samples the exact admitted Stop path. Native queued
// observation does not discover a session file when no path was supplied.
func CollectQueuedUsage(ctx context.Context, root home.Root, target core.RuntimeUsageTarget, sourcePath *string,
	observedAtMs uint64) (*core.RuntimeUsageObservation, error) {
	if target.Driver != core.DriverCodex || target.Mode != core.ResumeRuntimeEmbedded && target.Mode != core.ResumeRuntimeShared ||
		!filepath.IsAbs(root.Dir) || !runtime.QueuedUsageEligible(target, observedAtMs) {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	paths, err := currentProviderPaths()
	if err != nil || !codexUsageConsented(root, paths) {
		return nil, nil
	}
	sessions := filepath.Join(paths.home, "sessions")
	locator := usage.RelativeLocator(sessions, sourcePath)
	result := &core.RuntimeUsageObservation{Expected: target, Locator: locator, ObservedAtMs: observedAtMs}
	if locator == nil {
		return result, nil
	}
	plan, credit := scanFor(target)
	source, err := usage.ReadScopedSourceFrom(ctx, sessions, *locator, plan.from, attributionKeep(plan.startMs))
	if err != nil {
		return nil, err
	}
	if source != nil {
		result.NextState, result.Reading, _ = sampleCodexUsage(source, target, nil, credit, observedAtMs)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func sampleCodexUsage(source *usage.Source, target core.RuntimeUsageTarget, family *familyContribution, credit *creditRequest, observedAtMs uint64) (*core.ResumeDriverState, *core.ConsumptionReading, bool) {
	fields := usage.Document(target.State)
	previous := usage.Previous(fields["consumption"])
	contextUsage := latestUsageContext(source.Tail, observedAtMs)
	var reading *core.UsageCounterState
	if contextUsage != nil || previous != nil {
		reading = readUsageCounter(source, previous, counterOptions{family: family, legacy: target.State != nil && previous == nil, credit: credit}, observedAtMs)
	}
	next, counter := usage.Encode(fields, contextUsage, reading)
	return next, counter, contextUsage != nil || counter != nil
}
