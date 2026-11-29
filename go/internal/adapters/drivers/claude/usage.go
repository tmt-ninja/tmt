//go:build darwin || linux

package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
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
	projects, consented := claudeUsageProjects(root)
	if !consented {
		return nil, nil
	}
	return runtime.CollectAppendedUsage(ctx, runner, identity, target, probe, observedAtMs, claudeUsageInput(projects, target.Locator))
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
	projects, consented := claudeUsageProjects(root)
	if !consented {
		return nil, nil
	}
	locator := usage.RelativeLocator(projects, sourcePath)
	return runtime.CollectQueuedAppendedUsage(ctx, target, locator, observedAtMs, claudeUsageInput(projects, locator))
}

func claudeUsageProjects(root home.Root) (string, bool) {
	dir, err := os.Getwd()
	if err != nil {
		return "", false
	}
	paths := digestLaunchSettings{dir: dir, env: os.Environ()}
	config, err := paths.configRoot()
	if err != nil {
		return "", false
	}
	hooks, err := paths.global(true)
	if err != nil {
		return "", false
	}
	stops, err := hooks.groups("Stop")
	if err != nil {
		return "", false
	}
	owned, err := claudeSetupOwnsEvent(stops, "")
	if err != nil || !owned || !usage.SettingsAllowed(root, "claude", filepath.Join(config, "settings.json")) {
		return "", false
	}
	return filepath.Join(config, "projects"), true
}

func claudeUsageInput(projects string, locator *string) runtime.AppendUsageInput {

	return runtime.AppendUsageInput{
		Read: func(ctx context.Context) (*usage.Source, error) {
			if locator == nil {
				return nil, nil
			}
			return usage.ReadScopedSource(ctx, projects, *locator)
		},
		Parse: claudeUsageMessage, Context: claudeUsageContext, TracksCacheWrite: true,
		ScanBudget: func(ctx context.Context) (context.Context, context.CancelFunc) {
			if deadline, ok := ctx.Deadline(); ok {
				return context.WithTimeout(ctx, max(0, time.Until(deadline)/2))
			}
			return context.WithCancel(ctx)
		},
	}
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
	return &usage.Message{ID: id, Request: request, Counts: counts, CacheWrite: cache, Model: model}, true
}

func claudeUsageCounts(data json.RawMessage) (usage.Counts, *uint64, *uint64, bool) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || fields == nil {
		return usage.Counts{}, nil, nil, false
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
		return usage.Counts{}, nil, nil, false
	}
	counts := usage.Counts{Input: *input}
	if cached != nil {
		if *cached > usage.MaxInteger-counts.Input {
			return usage.Counts{}, nil, nil, false
		}
		counts.Cached = *cached
		counts.Input += *cached
	}
	if write != nil {
		if *write > usage.MaxInteger-counts.Input {
			return usage.Counts{}, nil, nil, false
		}
		counts.Input += *write
	}
	return counts, output, write, true
}
