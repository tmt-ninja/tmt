package cli

import (
	"context"
	"encoding/json"
	"reflect"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// promptUsageCollector is a driver's consent-checked reading of one exact
// source path (claude.CollectQueuedUsage, codex.CollectQueuedUsage): no
// process or endpoint is verified and nothing is discovered.
type promptUsageCollector func(ctx context.Context, root home.Root, target core.RuntimeUsageTarget, source *string,
	observedAtMs uint64) (*core.RuntimeUsageObservation, error)

// storedUsageCollector is a driver's consent-checked reading of the source
// the target's stored locator names (claude.CollectStoredUsage). A driver
// without one passes nil.
type storedUsageCollector func(ctx context.Context, root home.Root, target core.RuntimeUsageTarget,
	observedAtMs uint64) (*core.RuntimeUsageObservation, error)

// promptUsageSample is native's reading at the prompt of a launched session
// (provider_hook_command.rs commit_main_event_turn_with :2836-2884): taken
// before the prompt's write and committed in it, so the sampler's next tick
// records what the turn added. Native's condition has four terms: a payload,
// a launch owner, no consumption remembered yet or a woken turn starting,
// and usage consent (the collector's own check). A woken turn whose payload
// has no path is read from the stored locator (:2847-2859) by the driver's
// stored collector; a driver without one takes no reading there. The source is the payload's own path, and a source
// the collector does not locate gives no reading, as native's sampling_turn
// (drivers/claude.rs :643-655; codex.rs :835-847 for a given locator).
//
// The read is bounded by the hook's deadline less its commit reserve; a
// spent bound, like every other refusal, returns nil and the prompt commits
// as it would without a reading.
func promptUsageSample(ctx context.Context, root home.Root, store ports.Store, binding core.Binding, driver core.DriverName,
	session string, source *string, prompted bool, collect promptUsageCollector, stored storedUsageCollector,
) *core.PromptUsageSample {
	if binding.Session.LaunchOwner == nil {
		return nil
	}
	// Without a path only a woken turn start reads, from the stored
	// locator (:2847-2859); that needs a prompt with text and a driver
	// that can read one.
	havePath := source != nil && *source != ""
	if !havePath && (!prompted || stored == nil) {
		return nil
	}
	usageStore, ok := store.(ports.RuntimeUsageStore)
	if !ok {
		return nil
	}
	work := ctx
	if deadline, bounded := ctx.Deadline(); bounded {
		var cancel context.CancelFunc
		work, cancel = context.WithDeadline(ctx, deadline.Add(-hookCommitReserve))
		defer cancel()
	}
	if work.Err() != nil {
		return nil
	}
	target, err := usageStore.ReadRuntimeUsageTarget(work, binding.IdentityID)
	if err != nil || target == nil || target.Driver != driver || target.Session != session ||
		!reflect.DeepEqual(target.Binding, binding) {
		return nil
	}
	// first_sample || woken_turn_start (:2836-2839): woken_turn_start is a
	// handover no turn has accompanied yet and a prompt that carries text.
	// woken asks the pending handover once, and only for a prompt with text.
	var asked, pending bool
	woken := func() bool {
		if prompted && !asked {
			asked = true
			answer, err := usageStore.HandoverPending(work, binding.IdentityID, hookNowMs())
			pending = err == nil && answer
		}
		return pending
	}
	if (usage.Previous(usage.Document(target.State)["consumption"]) != nil || !havePath) && !woken() {
		return nil
	}
	var observation *core.RuntimeUsageObservation
	if havePath {
		observation, err = collect(work, root, *target, source, hookNowMs())
		// A path the driver does not take as a locator is no locator: a
		// woken turn start then reads the stored one (:2847-2859).
		if err == nil && observation != nil && observation.Locator == nil && stored != nil && target.Locator != nil && woken() {
			observation, err = stored(work, root, *target, hookNowMs())
		}
	} else if target.Locator != nil {
		observation, err = stored(work, root, *target, hookNowMs())
	}
	if err != nil || observation == nil || work.Err() != nil ||
		observation.NextState == nil && observation.Reading == nil {
		return nil
	}
	return &core.PromptUsageSample{NextState: observation.NextState, Reading: observation.Reading,
		Locator: observation.Locator, ObservedAtMs: observation.ObservedAtMs}
}

// promptTranscript is the transcript_path member of a prompt payload.
func promptTranscript(payload []byte) *string {
	var event struct {
		Transcript *string `json:"transcript_path"`
	}
	if json.Unmarshal(payload, &event) != nil {
		return nil
	}
	return event.Transcript
}
