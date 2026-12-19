package storage

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var _ ports.RuntimeUsageStore = (*Storage)(nil)

func (s *Storage) ReadRuntimeUsageTarget(ctx context.Context, id core.IdentityID) (*core.RuntimeUsageTarget, error) {
	var target *core.RuntimeUsageTarget
	err := s.transact(ctx, true, func(r records) error {
		var err error
		target, err = readRuntimeUsageTarget(r, id)
		if err != nil || target == nil || target.Driver != core.DriverCodex {
			return err
		}
		target.Family, err = readUsageFamilySnapshot(r, id)
		return err
	})
	return target, err
}

// HandoverPending is the read beside the prompt's write: both select with
// handoverPendingFrom.
func (s *Storage) HandoverPending(ctx context.Context, id core.IdentityID, nowMs uint64) (bool, error) {
	var pending bool
	err := s.transact(ctx, true, func(r records) (err error) {
		pending, err = handoverPending(r, id, nowMs)
		return err
	})
	return err == nil && pending, err
}

func readRuntimeUsageTarget(r records, id core.IdentityID) (*core.RuntimeUsageTarget, error) {
	repo := bindingRows{r}
	binding, err := repo.FindByIdentity(id)
	if err != nil || binding == nil {
		return nil, err
	}
	run := binding.Session
	if run.RuntimeState != "running" || run.Runtime == nil || run.LaunchOwner == nil || run.ProviderSessionID == nil || run.PlainProgram != nil {
		return nil, nil
	}
	target, err := readBoundRuntimeUsage(r, *binding)
	if err != nil || target == nil || !target.Driver.HasNativeResumeRuntime() {
		return nil, err
	}
	return target, nil
}

// readBoundRuntimeUsage projects preferences for an already admitted binding.
func readBoundRuntimeUsage(r records, binding core.Binding) (*core.RuntimeUsageTarget, error) {
	id := binding.IdentityID
	preferences, err := (bindingRows{r}).readResumeSelection(core.Identity{ID: id})
	if err != nil {
		return nil, err
	}
	session := preferences.Selected
	if session == nil || binding.Session.ProviderSessionID == nil || session.ProviderSession != *binding.Session.ProviderSessionID {
		return nil, nil
	}
	target := &core.RuntimeUsageTarget{Binding: binding, Driver: session.Driver, Mode: session.Mode, Session: session.ProviderSession, State: session.State}
	err = r.one(`SELECT locator FROM consumption_sources WHERE identity_id=? AND binding_id=? AND driver=? AND session=?`,
		id, binding.ID, target.Driver, target.Session).Scan(&target.Locator)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	target.Fence, err = launchPreferencesFingerprint(r, binding.ID)
	return target, err
}

func (s *Storage) CommitRuntimeUsage(ctx context.Context, o core.RuntimeUsageObservation) (bool, error) {
	var committed bool
	err := s.transact(ctx, false, func(r records) error {
		current, err := matchRuntimeUsageTarget(r, o.Expected)
		if err != nil || current == nil {
			return err
		}
		if o.Family != nil && current.Driver != core.DriverCodex {
			return errUsageFamily
		}
		if err := writeRuntimeUsageSample(r, current, o); err != nil {
			return err
		}
		if o.Family != nil {
			if err := applyUsageFamily(r, current.Binding.IdentityID, *o.Family); err != nil {
				return err
			}
		}
		committed = true
		return ctx.Err()
	})
	return committed && err == nil, err
}

// usageSampleEvidence admits one sample's members before anything is
// written, and returns the latest reading it records (nil for a no-counter
// gap).
func usageSampleEvidence(driver core.DriverName, session string, state *core.ResumeDriverState,
	reading *core.ConsumptionReading, locator *string, observedAtMs uint64,
) (*core.ConsumptionLatest, error) {
	if !safeTime(observedAtMs) || !validRuntimeUsageLocator(locator) {
		return nil, errUsageEvidence
	}
	var latest *core.ConsumptionLatest
	if reading != nil {
		latest = &core.ConsumptionLatest{Driver: driver, Session: session, Consumption: *reading}
		if !validConsumptionReading(latest) {
			return nil, errUsageEvidence
		}
	}
	if state != nil && (state.Version == 0 || len(state.JSON) == 0 || len(state.JSON) > 4096 || !utf8.ValidString(state.JSON) ||
		strings.ContainsFunc(state.JSON, unicode.IsControl)) {
		return nil, errUsageEvidence
	}
	return latest, nil
}

func writeRuntimeUsageSample(r records, current *core.RuntimeUsageTarget, o core.RuntimeUsageObservation) error {
	latest, err := usageSampleEvidence(current.Driver, current.Session, o.NextState, o.Reading, o.Locator, o.ObservedAtMs)
	if err != nil {
		return err
	}
	id := current.Binding.IdentityID
	if state := o.NextState; state != nil {
		if _, err := r.exec("UPDATE identity_session_preferences SET driver_state=?, driver_state_version=? WHERE identity_id=?",
			state.JSON, state.Version, id); err != nil {
			return err
		}
	}
	if err := rememberRuntimeUsageSource(r, current, o.Locator); err != nil {
		return err
	}
	return recordUsageSample(r, id, latest, o.ObservedAtMs)
}

func (s *Storage) RememberRuntimeUsageSource(ctx context.Context, expected core.RuntimeUsageTarget, locator *string) (bool, error) {
	var committed bool
	err := s.transact(ctx, false, func(r records) error {
		current, err := matchRuntimeUsageTarget(r, expected)
		if err != nil || current == nil {
			return err
		}
		if !validRuntimeUsageLocator(locator) {
			return errUsageEvidence
		}
		if err := rememberRuntimeUsageSource(r, current, locator); err != nil {
			return err
		}
		committed = true
		return ctx.Err()
	})
	return committed && err == nil, err
}

func matchRuntimeUsageTarget(r records, expected core.RuntimeUsageTarget) (*core.RuntimeUsageTarget, error) {
	current, err := readRuntimeUsageTarget(r, expected.Binding.IdentityID)
	if err != nil || current == nil || !matchBinding(&current.Binding, &expected.Binding, false) ||
		current.Fence != expected.Fence || current.Driver != expected.Driver ||
		current.Mode != expected.Mode || current.Session != expected.Session ||
		!reflect.DeepEqual(current.State, expected.State) {
		return nil, err
	}
	return current, nil
}

func validRuntimeUsageLocator(locator *string) bool {
	return locator == nil || len(*locator) > 0 && len(*locator) <= 4096 && utf8.ValidString(*locator)
}

// The native source upsert leaves the last sample intact even when coordinates change.
func rememberRuntimeUsageSource(r records, current *core.RuntimeUsageTarget, locator *string) error {
	_, err := r.exec(`INSERT INTO consumption_sources(identity_id,binding_id,driver,session,locator) VALUES(?,?,?,?,?)
		ON CONFLICT(identity_id) DO UPDATE SET binding_id=excluded.binding_id,driver=excluded.driver,session=excluded.session,
		locator=CASE WHEN consumption_sources.binding_id=excluded.binding_id AND consumption_sources.driver=excluded.driver
			AND consumption_sources.session=excluded.session THEN COALESCE(excluded.locator, consumption_sources.locator)
			ELSE excluded.locator END`, current.Binding.IdentityID, current.Binding.ID, current.Driver, current.Session, locator)
	return err
}

func recordUsageSample(r records, id core.IdentityID, next *core.ConsumptionLatest, now uint64) error {
	var oldAt *uint64
	var raw []byte
	if err := r.one("SELECT sampled_at_ms,latest FROM consumption_sources WHERE identity_id=?", id).Scan(&oldAt, &raw); err != nil {
		return err
	}
	if oldAt != nil && (!safeTime(*oldAt) || *oldAt > now) {
		return errUsageEvidence
	}
	var previous *core.ConsumptionLatest
	if raw != nil {
		var old core.ConsumptionLatest
		if err := decodeUsageJSON(raw, &old); err != nil || !validConsumptionReading(&old) {
			return errUsageEvidence
		}
		previous = &old
	}
	met := false
	if next != nil {
		var known int
		if err := r.one("SELECT COUNT(*) FROM consumption_sessions WHERE identity_id=? AND driver=? AND session=?", id, next.Driver, next.Session).Scan(&known); err != nil {
			return err
		}
		met = known > 0
		if !met {
			if _, err := r.exec("INSERT INTO consumption_sessions(identity_id,driver,session) VALUES(?,?,?)", id, next.Driver, next.Session); err != nil {
				return err
			}
		}
	}
	delta := usageSampleDelta(previous, next, met)
	snapshot, err := encodeUsageValue(next)
	if err != nil {
		return err
	}
	fine, err := readUsageWriteBucket(r, id, now, false)
	if err != nil {
		return err
	}
	fine.snapshot, fine.sampled = snapshot, &now
	fine.absorbUsageSample(previous, next, delta)
	if err := writeUsageBucket(r, id, fine, false); err != nil {
		return err
	}
	rollup, err := readUsageWriteBucket(r, id, now, true)
	if err != nil {
		return err
	}
	if err := rollup.updateUsageRollup(next, delta, now); err != nil {
		return err
	}
	rollup.absorbUsageSample(previous, next, delta)
	if err := writeUsageBucket(r, id, rollup, true); err != nil {
		return err
	}
	if delta != nil && previous != nil && previous.Session == next.Session && previous.Driver == next.Driver &&
		previous.Consumption.Complete && next.Consumption.Complete && oldAt != nil &&
		(now-*oldAt <= 2*usageFineWidth || *oldAt/usageRollupWidth == now/usageRollupWidth) {
		if err := coverUsageSampleInterval(r, id, *oldAt, now); err != nil {
			return err
		}
	}
	if _, err := r.exec("UPDATE consumption_sources SET sampled_at_ms=?,latest=? WHERE identity_id=?", now, nullableUsageJSON(snapshot), id); err != nil {
		return err
	}
	if oldAt == nil || *oldAt/usageRollupWidth != now/usageRollupWidth {
		return pruneUsageSampleHistory(r, id, now)
	}
	return nil
}

// Native consumption_history.rs::prune removes this identity's expired rows
// before applying the per-tier batch across other identities.
func pruneUsageSampleHistory(r records, id core.IdentityID, now uint64) error {
	cutoff := subtractUsageMs(now/usageFineWidth*usageFineWidth, usageFineRetention)
	if _, err := r.exec("DELETE FROM consumption_buckets WHERE identity_id=? AND from_ms<?", id, cutoff); err != nil {
		return fmt.Errorf("prune identity consumption history: %w", err)
	}
	if _, err := r.exec("DELETE FROM consumption_buckets WHERE rowid IN (SELECT rowid FROM consumption_buckets WHERE from_ms<? ORDER BY from_ms LIMIT 256)", cutoff); err != nil {
		return fmt.Errorf("prune inactive consumption history: %w", err)
	}
	rolledCutoff := subtractUsageMs(now/usageRollupWidth*usageRollupWidth, usageRollupRetention)
	if _, err := r.exec("DELETE FROM consumption_tier5m WHERE identity_id=? AND from_ms<?", id, rolledCutoff); err != nil {
		return fmt.Errorf("prune identity consumption rollup: %w", err)
	}
	if _, err := r.exec("DELETE FROM consumption_tier5m WHERE (identity_id,from_ms) IN (SELECT identity_id,from_ms FROM consumption_tier5m WHERE from_ms<? ORDER BY from_ms LIMIT 256)", rolledCutoff); err != nil {
		return fmt.Errorf("prune inactive consumption rollup: %w", err)
	}
	return nil
}

func encodeUsageValue[T any](value *T) ([]byte, error) {
	if value == nil {
		return nil, nil
	}
	return json.Marshal(value)
}

func nullableUsageJSON(raw []byte) *string {
	if raw == nil {
		return nil
	}
	return new(string(raw))
}

type usageIncrement struct {
	core.UsageTokens
	usageDetails
}

// usageSampleDelta turns two consecutive readings into the tokens between
// them. met says the ledger already knew next's session before this sample: a
// start credit is given once per session, whatever came between.
func usageSampleDelta(previous, next *core.ConsumptionLatest, met bool) *usageIncrement {
	if next != nil && next.Consumption.StartCredit != nil && !met &&
		(previous == nil || previous.Driver != next.Driver || previous.Session != next.Session) {
		return startCreditDelta(next)
	}
	if previous == nil || next == nil || previous.Driver != next.Driver || previous.Session != next.Session {
		return nil
	}
	old, seen := previous.Consumption, next.Consumption
	if old.Epoch != seen.Epoch || seen.Gap || seen.Sequence < old.Sequence ||
		seen.ObservedAtMs < old.ObservedAtMs || seen.InputTokens < old.InputTokens ||
		seen.OutputTokens < old.OutputTokens || seen.CachedInputTokens < old.CachedInputTokens ||
		seen.Sequence == old.Sequence && !sameSampleEvidence(old, seen) {
		return nil
	}
	delta := &usageIncrement{UsageTokens: core.UsageTokens{
		InputTokens: seen.InputTokens - old.InputTokens, OutputTokens: seen.OutputTokens - old.OutputTokens,
		CachedInputTokens: seen.CachedInputTokens - old.CachedInputTokens,
	}}
	if !validUsageTokens(delta.UsageTokens) {
		return nil
	}
	if old.CacheWriteTokens != nil && seen.CacheWriteTokens != nil && *seen.CacheWriteTokens >= *old.CacheWriteTokens {
		count := *seen.CacheWriteTokens - *old.CacheWriteTokens
		if count <= delta.InputTokens {
			delta.CacheWriteTokens = &count
		}
	}
	if seen.Sequence != old.Sequence && validUsageModels(seen.DeltaByModel, delta.UsageTokens) {
		delta.ByModel = slices.Clone(seen.DeltaByModel)
	}
	if delta.InputTokens != 0 || delta.OutputTokens != 0 {
		delta.ByDriver = []core.UsageDriver{{Driver: next.Driver, UsageTokens: delta.UsageTokens}}
	}
	return delta
}

// startCreditDelta is the first sample of a new provider session: the part of
// the counter that belongs to this runtime, measured by the driver against the
// log. It credits the tokens, not the time before the sample.
func startCreditDelta(next *core.ConsumptionLatest) *usageIncrement {
	credit := *next.Consumption.StartCredit
	if !validUsageTokens(credit) {
		return nil
	}
	delta := &usageIncrement{UsageTokens: credit}
	if validUsageModels(next.Consumption.DeltaByModel, credit) {
		delta.ByModel = slices.Clone(next.Consumption.DeltaByModel)
	}
	if credit.InputTokens != 0 || credit.OutputTokens != 0 {
		delta.ByDriver = []core.UsageDriver{{Driver: next.Driver, UsageTokens: credit}}
	}
	return delta
}

func sameSampleEvidence(old, next core.ConsumptionReading) bool {
	// Native treats account labeling as presentation evidence. Adding or
	// removing the label cannot turn a duplicate counter into a gap.
	if old.RateLimits != nil && next.RateLimits != nil {
		oldLimits, nextLimits := *old.RateLimits, *next.RateLimits
		oldLimits.Account, nextLimits.Account = nil, nil
		old.RateLimits, next.RateLimits = &oldLimits, &nextLimits
	}
	return reflect.DeepEqual(old, next)
}

func readUsageWriteBucket(r records, id core.IdentityID, now uint64, rollup bool) (storedUsageBucket, error) {
	width := uint64(usageFineWidth)
	if rollup {
		width = usageRollupWidth
	}
	from := now / width * width
	rows, err := readUsageBuckets(r, id, from, from+width, rollup)
	if err != nil {
		return storedUsageBucket{}, err
	}
	if len(rows) == 0 {
		return storedUsageBucket{ConsumptionBucket: core.ConsumptionBucket{FromMs: from, Complete: true}}, nil
	}
	return rows[0], nil
}

func (b *storedUsageBucket) absorbUsageSample(previous, next *core.ConsumptionLatest, delta *usageIncrement) {
	b.Complete = b.Complete && next != nil && next.Consumption.Complete
	b.Gap = b.Gap || delta == nil
	b.Discontinuous = b.Discontinuous || previous != nil && next != nil &&
		(previous.Driver != next.Driver || previous.Session != next.Session || previous.Consumption.Epoch != next.Consumption.Epoch)
	if delta == nil {
		return
	}
	if b.InputTokens == 0 && b.OutputTokens == 0 {
		b.CacheWriteTokens = delta.CacheWriteTokens
		b.ByModel, b.ByDriver = slices.Clone(delta.ByModel), slices.Clone(delta.ByDriver)
	} else if delta.InputTokens != 0 || delta.OutputTokens != 0 {
		b.CacheWriteTokens = mergeCacheWrite(b.CacheWriteTokens, delta.CacheWriteTokens)
		b.ByModel = mergeUsageModels(b.ByModel, delta.ByModel)
		b.ByDriver = mergeUsageDrivers(b.ByDriver, delta.ByDriver)
	}
	b.UsageTokens = addUsageTokens(b.UsageTokens, delta.UsageTokens)
}

func (b *storedUsageBucket) updateUsageRollup(next *core.ConsumptionLatest, delta *usageIncrement, now uint64) error {
	var limits *core.UsageRateLimits
	var credits *core.UsageCredits
	if next != nil {
		b.sampled = &now
		limits, credits = next.Consumption.RateLimits, next.Consumption.Credits
		if delta != nil && (delta.InputTokens != 0 || delta.OutputTokens != 0) && next.Consumption.ServiceTier != nil {
			b.ServiceTier = next.Consumption.ServiceTier
		}
	}
	var err error
	b.snapshot, err = newestUsageEvidence(b.snapshot, limits, b.FromMs, func(value *core.UsageRateLimits) uint64 { return value.ObservedAtMs }, validUsageLimits)
	if err != nil {
		return err
	}
	b.credits, err = newestUsageEvidence(b.credits, credits, b.FromMs, func(value *core.UsageCredits) uint64 { return value.ObservedAtMs }, validUsageCredits)
	return err
}

func newestUsageEvidence[T any](raw []byte, next *T, from uint64, observed func(*T) uint64, valid func(*T) bool) ([]byte, error) {
	var held *T
	if raw != nil {
		held = new(T)
		if err := decodeUsageJSON(raw, held); err != nil || !valid(held) {
			return nil, errUsageEvidence
		}
	}
	if next != nil && observed(next) >= from && (held == nil || observed(next) >= observed(held)) {
		held = next
	}
	return encodeUsageValue(held)
}

func coverUsageSampleInterval(r records, id core.IdentityID, from, through uint64) error {
	for cursor := from; cursor < through; {
		end := min((cursor/usageFineWidth+1)*usageFineWidth, through)
		for _, rollup := range []bool{false, true} {
			bucket, err := readUsageWriteBucket(r, id, cursor, rollup)
			if err != nil {
				return err
			}
			bucket.CoveredMs += end - cursor
			if err := writeUsageBucket(r, id, bucket, rollup); err != nil {
				return err
			}
		}
		cursor = end
	}
	return nil
}

func writeUsageBucket(r records, id core.IdentityID, bucket storedUsageBucket, rollup bool) error {
	table, snapshot, width := "consumption_buckets", "latest", uint64(usageFineWidth)
	var columns, marks, accountUpdates string
	if rollup {
		table, snapshot, width = "consumption_tier5m", "limits", usageRollupWidth
		columns, marks = ",credits,service_tier", ",?,?"
		accountUpdates = ",credits=excluded.credits,service_tier=excluded.service_tier"
	}
	if !validUsageTokens(bucket.UsageTokens) || bucket.CoveredMs > width ||
		!validCacheWrite(bucket.CacheWriteTokens, bucket.InputTokens) ||
		!validUsageModels(bucket.ByModel, bucket.UsageTokens) || !validUsageDrivers(bucket.ByDriver, bucket.UsageTokens) {
		return errUsageEvidence
	}
	details, err := json.Marshal(usageDetails{CacheWriteTokens: bucket.CacheWriteTokens, ByModel: bucket.ByModel, ByDriver: bucket.ByDriver})
	if err != nil {
		return err
	}
	args := []any{id, bucket.FromMs, bucket.InputTokens, bucket.OutputTokens, bucket.CachedInputTokens, bucket.CoveredMs,
		bucket.Complete, bucket.Gap, bucket.Discontinuous, bucket.sampled, nullableUsageJSON(bucket.snapshot), string(details)}
	if rollup {
		args = append(args, nullableUsageJSON(bucket.credits), bucket.ServiceTier)
	}
	_, err = r.exec(fmt.Sprintf(`INSERT INTO %s(identity_id,from_ms,input_tokens,output_tokens,cached_input_tokens,
		covered_ms,complete,gap,discontinuous,sampled_at_ms,%s,details%s) VALUES(?,?,?,?,?,?,?,?,?,?,?,?%s)
		ON CONFLICT(identity_id,from_ms) DO UPDATE SET input_tokens=excluded.input_tokens,
		output_tokens=excluded.output_tokens,cached_input_tokens=excluded.cached_input_tokens,covered_ms=excluded.covered_ms,
		complete=excluded.complete,gap=excluded.gap,discontinuous=excluded.discontinuous,sampled_at_ms=excluded.sampled_at_ms,
		%s=excluded.%s,details=excluded.details%s`, table, snapshot, columns, marks, snapshot, snapshot, accountUpdates), args...)
	return err
}
