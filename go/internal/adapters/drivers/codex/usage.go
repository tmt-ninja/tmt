//go:build darwin || linux

package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const usageSetupRecordLimit = 65_536
const usageSetupEntryLimit = 64

// CollectUsage observes one admitted Codex sample outside the store writer.
// A nil sample means no eligible source. A sample whose Reading is nil is
// known to have reached a readable source without admitted counters.
func CollectUsage(ctx context.Context, root home.Root, runner ports.Process, identity core.Identity,
	target core.RuntimeUsageTarget, probe func(context.Context, core.Binding) (core.EndpointProbe, error),
	observedAtMs uint64,
) (*core.RuntimeUsageObservation, error) {
	binding := target.Binding
	session := binding.Session
	if runner == nil || probe == nil || !filepath.IsAbs(root.Dir) || target.Driver != core.DriverCodex ||
		target.Mode != core.ResumeRuntimeEmbedded && target.Mode != core.ResumeRuntimeShared ||
		identity.ID == "" || binding.ID == "" || binding.IdentityID != identity.ID || target.Fence == "" ||
		session.RuntimeState != "running" || session.PlainProgram != nil || session.ProviderSessionID == nil ||
		*session.ProviderSessionID != target.Session || target.Session == "" ||
		session.LaunchOwner == nil || session.Runtime == nil ||
		observedAtMs == 0 || observedAtMs > maxUsageInteger {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	paths, err := currentProviderPaths()
	if err != nil || !codexUsageConsented(root, paths) {
		return nil, nil
	}
	observer := runtime.Observer{Process: runner}
	alive, err := exactUsageProcesses(ctx, observer, *session.LaunchOwner, *session.Runtime)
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
	fields := resumeUsageDocument(target.State)
	previous := readPreviousUsage(fields["consumption"])
	contextUsage := latestUsageContext(source.tail, observedAtMs)
	var reading *usageCounterState
	if contextUsage != nil || previous != nil {
		reading = nextUsageCounter(source, previous, target.State != nil && previous == nil, observedAtMs)
	}
	next, counter := encodeNextUsage(fields, contextUsage, reading)
	alive, err = exactUsageProcesses(ctx, observer, *session.LaunchOwner, *session.Runtime)
	if err != nil || !alive {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &core.RuntimeUsageObservation{
		Expected: target, NextState: next, Reading: counter, Locator: &source.locator, ObservedAtMs: observedAtMs,
	}, nil
}

func exactUsageProcesses(ctx context.Context, observer runtime.Observer, owner, program core.ProcessIncarnation) (bool, error) {
	for _, process := range []core.ProcessIncarnation{owner, program} {
		if process.PID == 0 || process.PID > 1<<31-1 {
			return false, nil
		}
		expected := runtime.Incarnation{PID: int(process.PID), Start: process.StartIdentity}
		if !expected.Valid() {
			return false, nil
		}
		seen, err := observer.Observe(ctx, expected.PID)
		if err != nil || seen.Match(expected) != runtime.Alive {
			return false, err
		}
	}
	return true, nil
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
	record, err := readCodexFile(root.Dir, "setup-record.json", usageSetupRecordLimit)
	if err != nil {
		return false
	}
	if record == nil {
		return true
	}
	return setupUsageAllowed(record, filepath.Join(paths.home, "hooks.json"))
}

// setupUsageAllowed mirrors setup/record.rs: any malformed record fails
// closed, and an exact provider/settings opt-out wins over an owned Stop.
func setupUsageAllowed(data []byte, settings string) bool {
	top, err := decodeHookDocument(data)
	if err != nil || len(top) < 2 || len(top) > 3 ||
		len(top) == 3 && top["perLaunch"] == nil || !bytes.Equal(top["version"], []byte("1")) {
		return false
	}
	hooks, ok := setupUsageEntries(top["hooks"])
	if !ok {
		return false
	}
	for _, fields := range hooks {
		var driver, path, launcher string
		if len(fields) < 3 || len(fields) > 4 || len(fields) == 4 && fields["usage"] == nil ||
			json.Unmarshal(fields["driver"], &driver) != nil || bytes.Equal(fields["driver"], []byte("null")) ||
			json.Unmarshal(fields["settings"], &path) != nil || !filepath.IsAbs(path) ||
			json.Unmarshal(fields["launcher"], &launcher) != nil || !filepath.IsAbs(launcher) {
			return false
		}
		if raw, set := fields["usage"]; set {
			if !slices.Contains([]string{"true", "false"}, string(raw)) ||
				driver == "codex" && path == settings && string(raw) == "false" {
				return false
			}
		}
	}
	if raw, set := top["perLaunch"]; set {
		rows, ok := setupUsageEntries(raw)
		if !ok {
			return false
		}
		for _, fields := range rows {
			var name string
			if len(fields) != 2 || json.Unmarshal(fields["driver"], &name) != nil || name == "" ||
				!slices.Contains([]string{"true", "false"}, string(fields["usage"])) {
				return false
			}
		}
	}
	return true
}

func setupUsageEntries(raw json.RawMessage) ([]hookDocument, bool) {
	var rows []json.RawMessage
	if json.Unmarshal(raw, &rows) != nil || rows == nil || len(rows) > usageSetupEntryLimit {
		return nil, false
	}
	entries := make([]hookDocument, 0, len(rows))
	for _, data := range rows {
		doc, err := decodeHookDocument(data)
		if err != nil {
			return nil, false
		}
		entries = append(entries, doc)
	}
	return entries, true
}
