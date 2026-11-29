//go:build darwin || linux

package pi

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// CollectUsage reads Pi's admitted session metadata only when per-launch
// setup explicitly enabled usage.
func CollectUsage(ctx context.Context, root home.Root, runner ports.Process, identity core.Identity,
	target core.RuntimeUsageTarget, probe func(context.Context, core.Binding) (core.EndpointProbe, error), observedAtMs uint64,
) (*core.RuntimeUsageObservation, error) {
	if target.Driver != "pi" || target.Mode != "default" || !filepath.IsAbs(root.Dir) ||
		!runtime.UsageTargetEligible(identity, target) || !usage.PerLaunchAllowed(root, "pi") {
		return nil, nil
	}
	paths, err := piSessionsRoot()
	if err != nil {
		return nil, nil
	}
	return runtime.CollectAppendedUsage(ctx, runner, identity, target, probe, observedAtMs, runtime.AppendUsageInput{
		Read: func(ctx context.Context) (*usage.Source, error) {
			return piUsageSource(ctx, paths, target.Locator, target.Session)
		},
		Parse: piUsageMessage, Context: piUsageContext, TracksCacheWrite: true,
	})
}

// CollectQueuedUsage reads the supplied Stop path or Pi's native
// exact-session fallback. A supplied invalid coordinate cannot select fallback.
func CollectQueuedUsage(ctx context.Context, root home.Root, target core.RuntimeUsageTarget, sourcePath *string,
	observedAtMs uint64) (*core.RuntimeUsageObservation, error) {
	if target.Driver != "pi" || target.Mode != "default" || !filepath.IsAbs(root.Dir) ||
		!runtime.QueuedUsageEligible(target, observedAtMs) {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !usage.PerLaunchAllowed(root, "pi") {
		return nil, nil
	}
	sessions, err := piSessionsRoot()
	if err != nil {
		return &core.RuntimeUsageObservation{Expected: target, ObservedAtMs: observedAtMs}, nil
	}
	locator := usage.RelativeLocator(sessions, sourcePath)
	return runtime.CollectQueuedAppendedUsage(ctx, target, locator, observedAtMs, runtime.AppendUsageInput{
		Read: func(ctx context.Context) (*usage.Source, error) {
			if sourcePath == nil {
				return piUsageSource(ctx, sessions, nil, target.Session)
			}
			if locator == nil {
				return nil, nil
			}
			return usage.ReadScopedSource(ctx, sessions, *locator)
		},
		Parse: piUsageMessage, Context: piUsageContext, TracksCacheWrite: true,
	})
}

func piSessionsRoot() (string, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	path := os.Getenv("PI_CODING_AGENT_DIR")
	switch {
	case path == "":
		path = filepath.Join(homeDir, ".pi", "agent")
	case path == "~":
		path = homeDir
	case strings.HasPrefix(path, "~/"):
		path = filepath.Join(homeDir, path[2:])
	}
	return filepath.Abs(filepath.Join(path, "sessions"))
}

func piUsageSource(ctx context.Context, path string, locator *string, session string) (*usage.Source, error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, nil
	}
	defer root.Close()
	name := ""
	if locator != nil && usage.ValidLocator(*locator) {
		name = *locator
	} else {
		name = findPiSession(ctx, root, session)
	}
	return usage.ReadSource(ctx, root, name)
}

// Native selects the newest regular exact-session JSONL in a project directory.
// Directory enumeration remains cancelable and does not open other sources.
func findPiSession(ctx context.Context, root *os.Root, session string) string {
	dir, err := root.Open(".")
	if err != nil {
		return ""
	}
	defer dir.Close()
	suffix := "_" + session + ".jsonl"
	var best time.Time
	name := ""
	for ctx.Err() == nil {
		rows, err := dir.ReadDir(64)
		for _, entry := range rows {
			if ctx.Err() != nil {
				return ""
			}
			if !entry.IsDir() {
				continue
			}
			project, openErr := usage.OpenDir(root, entry.Name())
			if openErr != nil {
				continue
			}
			projectName, modified := newestPiProject(ctx, root, project, entry.Name(), suffix)
			_ = project.Close()
			if projectName != "" && (name == "" || modified.After(best)) {
				name, best = filepath.Join(entry.Name(), projectName), modified
			}
		}
		if err != nil {
			if err != io.EOF {
				return ""
			}
			break
		}
	}
	if ctx.Err() != nil {
		return ""
	}
	return name
}

func newestPiProject(ctx context.Context, root *os.Root, dir *os.File, project, suffix string) (string, time.Time) {
	name := ""
	var best time.Time
	for ctx.Err() == nil {
		rows, err := dir.ReadDir(64)
		for _, row := range rows {
			if ctx.Err() != nil {
				return "", time.Time{}
			}
			if !row.Type().IsRegular() || !utf8.ValidString(row.Name()) || !strings.HasSuffix(row.Name(), suffix) {
				continue
			}
			info, err := root.Lstat(filepath.Join(project, row.Name()))
			if err == nil && info.Mode().IsRegular() && (name == "" || info.ModTime().After(best)) {
				name, best = row.Name(), info.ModTime()
			}
		}
		if err != nil {
			break
		}
	}
	return name, best
}

type piUsageEvent struct {
	ID, Model string
	Fields    map[string]json.RawMessage
}

func readPiUsageEvent(line []byte) (*piUsageEvent, bool) {
	var event struct {
		Type    *string         `json:"type"`
		ID      json.RawMessage `json:"id"`
		Model   json.RawMessage `json:"model"`
		Usage   json.RawMessage `json:"usage"`
		Message json.RawMessage `json:"message"`
	}
	if json.Unmarshal(line, &event) != nil || event.Type == nil {
		return nil, false
	}
	data, model := event.Usage, event.Model
	switch *event.Type {
	case "message":
		var message *struct {
			Role  json.RawMessage `json:"role"`
			Model json.RawMessage `json:"model"`
			Usage json.RawMessage `json:"usage"`
		}
		if json.Unmarshal(event.Message, &message) != nil || message == nil {
			return nil, false
		}
		var role string
		if json.Unmarshal(message.Role, &role) != nil || role != "assistant" || message.Usage == nil {
			return nil, true
		}
		data, model = message.Usage, message.Model
	case "usage":
	default:
		return nil, true
	}
	var result piUsageEvent
	if json.Unmarshal(data, &result.Fields) != nil || result.Fields == nil {
		return nil, false
	}
	_ = json.Unmarshal(model, &result.Model)
	_ = json.Unmarshal(event.ID, &result.ID)
	return &result, true
}

func piUsageContext(line []byte) (uint64, bool) {
	event, ok := readPiUsageEvent(line)
	if !ok || event == nil {
		return 0, false
	}
	if total := piCount(event.Fields["totalTokens"]); total != nil {
		return *total, true
	}
	input, output := piCount(event.Fields["input"]), piCount(event.Fields["output"])
	if input == nil || output == nil {
		return 0, false
	}
	total, ok := sumPiUsage(input, output, piCount(event.Fields["cacheRead"]), piCount(event.Fields["cacheWrite"]))
	return total, ok
}

func piUsageMessage(line []byte) (*usage.Message, bool) {
	event, ok := readPiUsageEvent(line)
	if !ok || event == nil {
		return nil, ok
	}
	input, output := piCount(event.Fields["input"]), piCount(event.Fields["output"])
	cached, write := piCount(event.Fields["cacheRead"]), piCount(event.Fields["cacheWrite"])
	if input == nil || output == nil || event.Fields["cacheRead"] != nil && cached == nil ||
		event.Fields["cacheWrite"] != nil && write == nil {
		return nil, false
	}
	total, ok := sumPiUsage(input, cached, write)
	id := usage.HashID(event.ID)
	if !ok || id == "" {
		return nil, false
	}
	counts := usage.Counts{Input: total, Output: *output}
	if cached != nil {
		counts.Cached = *cached
	}
	if !usage.ValidTotals(counts.Tokens()) {
		return nil, false
	}
	var model *string
	if usage.ValidModel(event.Model) {
		model = &event.Model
	}
	return &usage.Message{ID: id, Counts: counts, CacheWrite: write, Model: model}, true
}

func piCount(raw json.RawMessage) *uint64 {
	var value *uint64
	if json.Unmarshal(raw, &value) != nil {
		return nil
	}
	return value
}

func sumPiUsage(values ...*uint64) (uint64, bool) {
	var total uint64
	for _, value := range values {
		if value == nil {
			continue
		}
		if *value > usage.MaxInteger-total {
			return 0, false
		}
		total += *value
	}
	return total, true
}
