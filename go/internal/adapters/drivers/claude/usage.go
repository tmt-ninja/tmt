//go:build darwin || linux

package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// CollectUsage samples main-conversation Claude usage without scanning for a
// missing locator or returning source text. The caller owns storage CAS.
func CollectUsage(ctx context.Context, root home.Root, runner ports.Process, identity core.Identity,
	target core.RuntimeUsageTarget, probe func(context.Context, core.Binding) (core.EndpointProbe, error), observedAtMs uint64,
) (*core.RuntimeUsageObservation, error) {
	if target.Driver != core.DriverClaude || target.Mode != "default" || !filepath.IsAbs(root.Dir) ||
		!runtime.UsageTargetEligible(identity, target) || target.Locator == nil || !usage.ValidLocator(*target.Locator) {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	location, consented := consentedClaudeUsage(root)
	if !consented {
		return nil, nil
	}
	input, project := location.input(ctx, target, target.Locator, observedAtMs)
	observation, err := runtime.CollectAppendedUsage(ctx, runner, identity, target, probe, observedAtMs, input)
	project(observation)
	return observation, err
}

// CollectQueuedUsage reads only the admitted Stop coordinate. It never falls
// back to a live sampler locator or reads final text from the transcript.
func CollectQueuedUsage(ctx context.Context, root home.Root, target core.RuntimeUsageTarget, sourcePath *string,
	observedAtMs uint64) (*core.RuntimeUsageObservation, error) {
	if target.Driver != core.DriverClaude || target.Mode != "default" || !filepath.IsAbs(root.Dir) ||
		!runtime.QueuedUsageEligible(target, observedAtMs) {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	location, consented := consentedClaudeUsage(root)
	if !consented {
		return nil, nil
	}
	return location.collect(ctx, target, usage.RelativeLocator(location.projects, sourcePath), observedAtMs)
}

func (loc claudeUsageLocation) collect(ctx context.Context, target core.RuntimeUsageTarget, locator *string,
	observedAtMs uint64) (*core.RuntimeUsageObservation, error) {
	input, project := loc.input(ctx, target, locator, observedAtMs)
	observation, err := runtime.CollectQueuedAppendedUsage(ctx, target, locator, observedAtMs, input)
	project(observation)
	return observation, err
}

// CollectStoredUsage reads the source the target's stored locator names,
// for a prompt whose payload carries no path (native
// provider_hook_command.rs :2847-2859). As sampling::located
// (runtime/sampling.rs :49-57), the path is the projects root joined with
// the locator and is taken only when it gives that same locator back; any
// other locator, or none, reads nothing. Consent is checked as for the
// payload's own path.
func CollectStoredUsage(ctx context.Context, root home.Root, target core.RuntimeUsageTarget,
	observedAtMs uint64) (*core.RuntimeUsageObservation, error) {
	if target.Locator == nil || target.Driver != core.DriverClaude || target.Mode != "default" || !filepath.IsAbs(root.Dir) ||
		!runtime.QueuedUsageEligible(target, observedAtMs) {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	location, consented := consentedClaudeUsage(root)
	if !consented {
		return nil, nil
	}
	path := filepath.Join(location.projects, *target.Locator)
	locator := usage.RelativeLocator(location.projects, &path)
	if locator == nil || *locator != *target.Locator {
		return nil, nil
	}
	return location.collect(ctx, target, locator, observedAtMs)
}

// CompactBoundary identifies a verified compact start using only the
// session's main transcript. A transcript alone never triggers a reminder.
func CompactBoundary(ctx context.Context, root home.Root, session, path string) uint64 {
	if filepath.Base(path) != session+".jsonl" {
		return 0
	}
	location, ok := consentedClaudeUsage(root)
	if !ok {
		return 0
	}
	return usage.LatestRecordEnd(ctx, location.projects, path, func(line []byte) bool {
		if !bytes.Contains(line, []byte(`"compact_boundary"`)) {
			return false
		}
		var record struct {
			Type      string `json:"type"`
			Subtype   string `json:"subtype"`
			Sidechain bool   `json:"isSidechain"`
		}
		return jsonv2.Unmarshal(line, &record) == nil && record.Type == "system" && record.Subtype == "compact_boundary" && !record.Sidechain
	})
}

// StartupUsageLocator projects only the consented lexical source coordinate
// from an admitted startup. The source may not exist yet.
func StartupUsageLocator(root home.Root, payload []byte) (*string, bool) {
	if len(payload) > hookInputLimit || !filepath.IsAbs(root.Dir) {
		return nil, false
	}
	var event struct {
		Transcript *string `json:"transcript_path"`
	}
	// A missing or unreadable coordinate is a consented no-locator observation.
	if err := jsonv2.Unmarshal(payload, &event, jsontext.AllowDuplicateNames(true)); err != nil {
		event.Transcript = nil
	}
	location, consented := consentedClaudeUsage(root)
	if !consented {
		return nil, false
	}
	return usage.RelativeLocator(location.projects, event.Transcript), true
}

type claudeUsageLocation struct {
	projects, accountConfig, label, root string
}

// UsageConsented is native setup::usage_consented for Claude
// (setup/mod.rs:179-200): the owned Stop entry is installed and the setup
// record does not opt that settings file out. It reads what the queued
// collector reads and nothing else.
func UsageConsented(root home.Root) bool {
	_, consented := consentedClaudeUsage(root)
	return consented
}

func consentedClaudeUsage(root home.Root) (claudeUsageLocation, bool) {
	dir, err := sys.PhysicalWorkingDirectory()
	if err != nil {
		return claudeUsageLocation{}, false
	}
	paths := digestLaunchSettings{dir: dir, env: os.Environ()}
	config, err := paths.configRoot()
	if err != nil {
		return claudeUsageLocation{}, false
	}
	hooks, err := paths.global(true)
	if err != nil {
		return claudeUsageLocation{}, false
	}
	stops, err := hooks.groups("Stop")
	if err != nil {
		return claudeUsageLocation{}, false
	}
	owned, err := claudeSetupOwnsEvent(stops, "")
	if err != nil || !owned || !usage.SettingsAllowed(root, "claude", filepath.Join(config, "settings.json")) {
		return claudeUsageLocation{}, false
	}
	accountDir := config
	if override, _ := invoke.EnvValue(paths.env, "CLAUDE_CONFIG_DIR"); override == "" {
		// Native allowance.rs config_path :92-97: the home's .claude.json.
		// configRoot above has already resolved this home.
		accountDir, _ = paths.home()
	}
	return claudeUsageLocation{projects: filepath.Join(config, "projects"), accountConfig: filepath.Join(accountDir, ".claude.json"),
		label: filepath.Base(config), root: root.Dir}, true
}

func (loc claudeUsageLocation) input(ctx context.Context, target core.RuntimeUsageTarget, locator *string,
	now uint64,
) (runtime.AppendUsageInput, func(*core.RuntimeUsageObservation)) {
	previous := usage.Previous(usage.Document(target.State)["consumption"])
	var account *core.UsageRateAccount
	project := func(observation *core.RuntimeUsageObservation) {
		if observation == nil || observation.Reading == nil || observation.Reading.RateLimits == nil {
			return
		}
		limits := *observation.Reading.RateLimits
		limits.Account = account
		observation.Reading.RateLimits = &limits
	}
	return runtime.AppendUsageInput{
		Read: func(ctx context.Context) (*usage.Source, error) {
			if locator == nil {
				return nil, nil
			}
			return usage.ReadScopedSource(ctx, loc.projects, *locator)
		},
		Parse: claudeUsageMessage, Context: claudeUsageContext, TracksCacheWrite: true,
		ScanBudget: func(ctx context.Context) (context.Context, context.CancelFunc) {
			if deadline, ok := ctx.Deadline(); ok {
				return context.WithTimeout(ctx, max(0, time.Until(deadline)/2))
			}
			return context.WithCancel(ctx)
		},
		Adjust: func(state *core.UsageCounterState) *core.UsageCounterState {
			var next *core.UsageRateLimits
			var observed bool
			if ctx.Err() == nil {
				next, account, observed = sampledAllowance(loc.root, loc.accountConfig, loc.label, now)
			}
			if !observed && previous != nil {
				next = previous.Value.RateLimits
			}
			if next != nil {
				legacy := *next
				legacy.Account = nil
				legacy.Windows = slices.Clone(next.Windows)
				for i := range legacy.Windows {
					legacy.Windows[i].ObservedAtMs = nil
				}
				next = &legacy
			}
			if !reflect.DeepEqual(state.Value.RateLimits, next) && previous != nil && previous.Value.Sequence == state.Value.Sequence {
				if state.Value.Sequence >= usage.MaxInteger || now < state.Value.ObservedAtMs {
					return nil
				}
				state.Value.Sequence++
				state.Value.ObservedAtMs = now
				state.Value.DeltaByModel = []core.UsageModel{}
			}
			state.Value.RateLimits = next
			return state
		},
	}, project
}

type claudeUsageEvent struct {
	Type      string          `json:"type"`
	Sidechain json.RawMessage `json:"isSidechain"`
	Request   json.RawMessage `json:"requestId"`
	Message   json.RawMessage `json:"message"`
}

type claudeUsageAssistant struct {
	ID    json.RawMessage `json:"id"`
	Model json.RawMessage `json:"model"`
	Usage json.RawMessage `json:"usage"`
}

func readClaudeUsageEvent(line []byte) (claudeUsageEvent, *claudeUsageAssistant, bool) {
	var event claudeUsageEvent
	if !json.Valid(line) {
		return event, nil, false
	}
	if json.Unmarshal(line, &event) != nil || event.Type != "assistant" || bytes.Equal(bytes.TrimSpace(event.Sidechain), []byte("true")) {
		return event, nil, true
	}
	var assistant claudeUsageAssistant
	if json.Unmarshal(event.Message, &assistant) != nil {
		return event, nil, false
	}
	if bytes.Equal(bytes.TrimSpace(assistant.Model), []byte(`"<synthetic>"`)) {
		return event, nil, true
	}
	return event, &assistant, true
}

func claudeUsageContext(line []byte) (uint64, bool) {
	_, assistant, valid := readClaudeUsageEvent(line)
	if !valid || assistant == nil {
		return 0, false
	}
	counts, _, _, ok := claudeUsageCounts(assistant.Usage)
	return counts.Input, ok
}

func claudeUsageMessage(line []byte) (*usage.Message, bool) {
	event, assistant, valid := readClaudeUsageEvent(line)
	if !valid || assistant == nil {
		return nil, valid
	}
	counts, output, cache, ok := claudeUsageCounts(assistant.Usage)
	if !ok || output == nil {
		return nil, false
	}
	long := claudeOneHourWrites(assistant.Usage, cache)
	counts.Output = *output
	var rawID string
	_ = json.Unmarshal(assistant.ID, &rawID)
	id := usage.HashID(rawID)
	var request string
	if event.Request != nil {
		var value string
		if json.Unmarshal(event.Request, &value) != nil {
			return nil, false
		}
		request = usage.HashID(value)
		if request == "" {
			return nil, false
		}
	}
	if id == "" || !usage.ValidTotals(counts.Tokens()) {
		return nil, false
	}
	var model *string
	var modelID string
	if json.Unmarshal(assistant.Model, &modelID) == nil && usage.ValidModel(modelID) {
		model = &modelID
	}
	return &usage.Message{ID: id, Request: request, Counts: counts, CacheWrite: cache, CacheWrite1h: long, Model: model}, true
}

// claudeOneHourWrites is native's read of the TTL split
// (runtime/consumption.rs:428-435): optional evidence. A missing, malformed
// or oversized cache_creation.ephemeral_1h_input_tokens, or one without a
// known write count, counts no one-hour writes.
func claudeOneHourWrites(data json.RawMessage, write *uint64) core.OneHourTokens {
	var fields struct {
		Split struct {
			Long *uint64 `json:"ephemeral_1h_input_tokens"`
		} `json:"cache_creation"`
	}
	if write == nil || json.Unmarshal(data, &fields) != nil || fields.Split.Long == nil || *fields.Split.Long > *write {
		return 0
	}
	return core.OneHourTokens(*fields.Split.Long)
}

func claudeUsageCounts(data json.RawMessage) (core.UsageCounts, *uint64, *uint64, bool) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || fields == nil {
		return core.UsageCounts{}, nil, nil, false
	}
	read := func(key string) (*uint64, bool) {
		var value *uint64
		raw, exists := fields[key]
		if !exists {
			return nil, true
		}
		if json.Unmarshal(raw, &value) != nil || value == nil {
			return nil, false
		}
		return value, true
	}
	input, validInput := read("input_tokens")
	cached, validCached := read("cache_read_input_tokens")
	write, validWrite := read("cache_creation_input_tokens")
	output, _ := read("output_tokens")
	if input == nil || !validInput || !validCached || !validWrite || *input > usage.MaxInteger {
		return core.UsageCounts{}, nil, nil, false
	}
	counts := core.UsageCounts{Input: *input}
	if cached != nil {
		if *cached > usage.MaxInteger-counts.Input {
			return core.UsageCounts{}, nil, nil, false
		}
		counts.Cached = *cached
		counts.Input += *cached
	}
	if write != nil {
		if *write > usage.MaxInteger-counts.Input {
			return core.UsageCounts{}, nil, nil, false
		}
		counts.Input += *write
	}
	return counts, output, write, true
}
