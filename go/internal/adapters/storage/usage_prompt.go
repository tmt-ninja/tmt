package storage

import (
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// promptUsage is a prompt hook's own usage reading, validated and held in
// memory until the prompt is admitted. Native takes the reading before it
// opens the writer and commits it with the prompt
// (provider_hook_command.rs commit_main_event_turn_with :2836-2897); inside
// the writer a source or sample that cannot be written fails the whole
// observation (consumption_history.rs :403-427, :542-556).
type promptUsage struct {
	sample core.PromptUsageSample
	latest *core.ConsumptionLatest
}

// stagePromptUsage admits a supplied sample or refuses it with
// errUsageEvidence. It writes nothing. A nil sample stages nothing.
func stagePromptUsage(sample *core.PromptUsageSample, driver core.DriverName, session string) (*promptUsage, error) {
	if sample == nil {
		return nil, nil
	}
	latest, err := usageSampleEvidence(driver, session, sample.NextState, sample.Reading, sample.Locator, sample.ObservedAtMs)
	if err != nil {
		return nil, err
	}
	// The prompt's activity is derived from this document, so one the
	// activity reader cannot load is refused here: read later it would
	// decline the prompt silently instead of failing it.
	if state := sample.NextState; state != nil {
		if _, _, valid := loadActivityDocument(&state.JSON, &state.Version); !valid {
			return nil, errUsageEvidence
		}
		// The Codex turn start makes this check of the stored state.
		if driver == core.DriverCodex && readDriverState(state) == nil {
			return nil, errUsageEvidence
		}
	}
	return &promptUsage{sample: *sample, latest: latest}, nil
}

// state is the remembered driver state the prompt's activity is derived
// from: the sample's next state when it carries one, else the stored one.
func (u *promptUsage) state(raw *string, version *uint16) (*string, *uint16) {
	if u == nil || u.sample.NextState == nil {
		return raw, version
	}
	return &u.sample.NextState.JSON, &u.sample.NextState.Version
}

// record writes the source and the sample after the prompt's state is
// stored. It returns when a reading that holds a consumption was taken: a
// wake turn opened by this prompt is measured from the bucket as that
// reading left it (consumption_history.rs :455-456).
func (u *promptUsage) record(r records, binding core.Binding, driver core.DriverName, session string) (*uint64, error) {
	if u == nil {
		return nil, nil
	}
	target := &core.RuntimeUsageTarget{Binding: binding, Driver: driver, Session: session}
	if err := rememberRuntimeUsageSource(r, target, u.sample.Locator); err != nil {
		return nil, err
	}
	if err := recordUsageSample(r, binding.IdentityID, u.latest, u.sample.ObservedAtMs); err != nil {
		return nil, err
	}
	if u.latest == nil {
		return nil, nil
	}
	return &u.sample.ObservedAtMs, nil
}

// openWakeTurn matches native wake_turns::open: a turn still open lost its
// end and closes unmeasured; with a start read the baseline is that read's
// bucket after it, and without one it is NULL.
func openWakeTurn(r records, id core.IdentityID, now uint64, read *uint64) error {
	if _, err := r.exec(`UPDATE wake_turns SET ended_ms=MAX(?2,started_ms),measured=0
		WHERE identity_id=?1 AND ended_ms IS NULL`, id, now); err != nil {
		return err
	}
	var baseline *string
	if read != nil {
		bucket, err := readUsageWriteBucket(r, id, *read, false)
		if err != nil {
			return err
		}
		encoded, err := output.Marshal(wakeUsageBaseline{
			InputTokens: &bucket.InputTokens, OutputTokens: &bucket.OutputTokens, CachedInputTokens: &bucket.CachedInputTokens,
			CoveredMs: &bucket.CoveredMs, ReadAtMs: read, Models: bucket.ByModel,
		})
		if err != nil {
			return err
		}
		baseline = new(string(encoded))
	}
	_, err := r.exec(`INSERT INTO wake_turns(identity_id,started_ms,baseline) VALUES(?,?,?) ON CONFLICT DO NOTHING`, id, now, baseline)
	return err
}
