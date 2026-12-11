//go:build darwin || linux

package runtime

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// UsageTargetEligible checks the stored launch coordinates before any
// provider-specific source admission.
func UsageTargetEligible(identity core.Identity, target core.RuntimeUsageTarget) bool {
	binding := target.Binding
	session := binding.Session
	return identity.ID != "" && binding.ID != "" && binding.IdentityID == identity.ID && target.Fence != "" &&
		session.RuntimeState == "running" && session.PlainProgram == nil && session.ProviderSessionID != nil &&
		*session.ProviderSessionID == target.Session && target.Session != "" &&
		session.LaunchOwner != nil && session.Runtime != nil
}

// VerifyUsageProcesses admits only the exact live owner and runtime.
func VerifyUsageProcesses(ctx context.Context, runner ports.Process, target core.RuntimeUsageTarget) (bool, error) {
	if runner == nil {
		return false, nil
	}
	observer := Observer{Process: runner}
	session := target.Binding.Session
	for _, process := range []*core.ProcessIncarnation{session.LaunchOwner, session.Runtime} {
		if process == nil || process.PID == 0 || process.PID > 1<<31-1 {
			return false, nil
		}
		expected := Incarnation{PID: int(process.PID), Start: process.StartIdentity}
		if !expected.Valid() {
			return false, nil
		}
		seen, err := observer.Observe(ctx, expected.PID)
		if err != nil || seen.Match(expected) != Alive {
			return false, err
		}
	}
	return true, nil
}

// AppendUsageInput is the provider-specific source and metadata parser for a
// first-party runtime that reports per-request records.
type AppendUsageInput struct {
	Read             func(context.Context) (*usage.Source, error)
	Parse            func([]byte) (*usage.Message, bool)
	Context          func([]byte) (uint64, bool)
	TracksCacheWrite bool
	ScanBudget       func(context.Context) (context.Context, context.CancelFunc)
	Adjust           func(*core.UsageCounterState) *core.UsageCounterState
}

// CollectAppendedUsage surrounds one admitted source read with exact process
// verification and returns the existing store observation shape.
func CollectAppendedUsage(ctx context.Context, runner ports.Process, identity core.Identity, target core.RuntimeUsageTarget,
	probe func(context.Context, core.Binding) (core.EndpointProbe, error), observedAtMs uint64, input AppendUsageInput,
) (*core.RuntimeUsageObservation, error) {
	if probe == nil || runner == nil || !UsageTargetEligible(identity, target) || observedAtMs == 0 || observedAtMs > usage.MaxInteger {
		return nil, nil
	}
	alive, err := VerifyUsageProcesses(ctx, runner, target)
	if err != nil || !alive {
		return nil, err
	}
	endpoint, err := probe(ctx, target.Binding)
	if err != nil {
		return nil, err
	}
	if state, pane := core.EvaluateBinding(identity, &target.Binding, endpoint); state != core.BindingActive || pane == nil || pane.Incarnation == nil {
		return nil, nil
	}
	source, err := input.Read(ctx)
	if err != nil || source == nil {
		return nil, err
	}
	next, counter := appendedUsage(ctx, source, target, observedAtMs, input)
	alive, err = VerifyUsageProcesses(ctx, runner, target)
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

// QueuedUsageEligible checks the durable coordinates supplied by the worker's
// exact Stop snapshot. Queued observation does not depend on a live process.
func QueuedUsageEligible(target core.RuntimeUsageTarget, observedAtMs uint64) bool {
	return target.Binding.ID != "" && target.Binding.IdentityID != "" && target.Fence != "" &&
		target.Session != "" && observedAtMs != 0 && observedAtMs <= usage.MaxInteger
}

// CollectQueuedAppendedUsage shares the metadata scan without the live
// sampler's endpoint checks. An admitted but unreadable source is a gap.
func CollectQueuedAppendedUsage(ctx context.Context, target core.RuntimeUsageTarget, locator *string,
	observedAtMs uint64, input AppendUsageInput) (*core.RuntimeUsageObservation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	source, err := input.Read(ctx)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	result := &core.RuntimeUsageObservation{Expected: target, Locator: locator, ObservedAtMs: observedAtMs}
	if err == nil && source != nil {
		result.NextState, result.Reading = appendedUsage(ctx, source, target, observedAtMs, input)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func appendedUsage(ctx context.Context, source *usage.Source, target core.RuntimeUsageTarget, observedAtMs uint64,
	input AppendUsageInput) (*core.ResumeDriverState, *core.ConsumptionReading) {
	fields := usage.Document(target.State)
	previous := usage.Previous(fields["consumption"])
	contextReading := usage.LatestContext(source, observedAtMs, input.Context)
	scan := ctx
	if input.ScanBudget != nil {
		var cancel context.CancelFunc
		scan, cancel = input.ScanBudget(ctx)
		defer cancel()
	}
	reading := usage.Appended(scan, source, previous, observedAtMs, input.Parse, input.TracksCacheWrite)
	if reading != nil && previous == nil && target.State != nil {
		reading.Value.Gap, reading.Value.Complete = true, false
	}
	if reading != nil && input.Adjust != nil {
		adjusted := *reading
		reading = input.Adjust(&adjusted)
	}
	return usage.Encode(fields, contextReading, reading)

}
