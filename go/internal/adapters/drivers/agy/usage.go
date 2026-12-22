//go:build darwin || linux

package agy

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// CollectUsage observes the admitted Antigravity conversation beneath its
// brain root and returns only normalized usage metadata.
func CollectUsage(ctx context.Context, root home.Root, runner ports.Process, identity core.Identity,
	target core.RuntimeUsageTarget, probe func(context.Context, core.Binding) (core.EndpointProbe, error), observedAtMs uint64,
) (*core.RuntimeUsageObservation, error) {
	if target.Driver != "agy" || target.Mode != "default" || !filepath.IsAbs(root.Dir) ||
		!runtime.UsageTargetEligible(identity, target) {
		return nil, nil
	}
	brain, consented := agyUsageRoot(root)
	if !consented {
		return nil, nil
	}
	locator := ""
	if target.Locator != nil && usage.ValidLocator(*target.Locator) {
		locator = *target.Locator
	} else {
		locator = agySessionLocator(target.Session)
	}
	return runtime.CollectAppendedUsage(ctx, runner, identity, target, probe, observedAtMs, agyUsageInput(brain, locator, target, observedAtMs))
}

// CollectQueuedUsage reads the admitted Stop path or the native canonical
// Antigravity transcript for that session, without live-process evidence.
func CollectQueuedUsage(ctx context.Context, root home.Root, target core.RuntimeUsageTarget, sourcePath *string,
	observedAtMs uint64) (*core.RuntimeUsageObservation, error) {
	if target.Driver != "agy" || target.Mode != "default" || !filepath.IsAbs(root.Dir) ||
		!runtime.QueuedUsageEligible(target, observedAtMs) {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	brain, consented := agyUsageRoot(root)
	if !consented {
		return nil, nil
	}
	locator := usage.RelativeLocator(brain, sourcePath)
	readPath := ""
	if sourcePath == nil {
		readPath = agySessionLocator(target.Session)
	} else if locator != nil {
		readPath = *locator
	}
	return runtime.CollectQueuedAppendedUsage(ctx, target, locator, observedAtMs, agyUsageInput(brain, readPath, target, observedAtMs))
}

// StopUsageConsented reports native usage consent for the installed Agy Stop.
func StopUsageConsented(root home.Root) bool {
	_, consented := agyUsageRoot(root)
	return consented
}

// ResolveStopFinal supplies native turn_observation's bounded final
// for an already-admitted ordinary Stop. The decoded payload wins before
// filesystem access. The caller owns the binding and capture fences.
func ResolveStopFinal(ctx context.Context, root home.Root, stop StopCapture) (*core.HookFinalText, error) {
	result, err := ReadStopTranscript(ctx, root, stop, nil)
	return result.Final, err
}

// StopTranscript retains the user step number, never the user's text.
type StopTranscript struct {
	Final     *core.HookFinalText
	InputStep *uint64
}

// ReadStopTranscript reads one bounded tail. A delayed read must find the
// original USER_INPUT and cannot use a response from a later queued turn.
func ReadStopTranscript(ctx context.Context, root home.Root, stop StopCapture, inputStep *uint64) (StopTranscript, error) {
	if stop.Interrupted {
		return StopTranscript{}, nil
	}
	if stop.Final != nil {
		return StopTranscript{Final: stop.Final}, nil
	}
	if err := ctx.Err(); err != nil {
		return StopTranscript{}, err
	}
	if stop.Session == "" || !filepath.IsAbs(root.Dir) {
		return StopTranscript{}, nil
	}
	brain, consented := agyUsageRoot(root)
	if !consented {
		return StopTranscript{}, nil
	}
	locator := agySessionLocator(stop.Session)
	if stop.Transcript != nil {
		supplied := usage.RelativeLocator(brain, stop.Transcript)
		if supplied == nil {
			return StopTranscript{}, nil
		}
		locator = *supplied
	}
	source, err := usage.ReadScopedSource(ctx, brain, locator)
	if err != nil || source == nil {
		return StopTranscript{}, err
	}
	return stopTranscript(source.Tail, inputStep), nil
}

func stopTranscript(tail []byte, inputStep *uint64) StopTranscript {
	var result StopTranscript
	var modelSeen bool
	for len(tail) > 0 {
		end := bytes.LastIndexByte(tail, '\n')
		line := tail[end+1:]
		tail = tail[:max(end, 0)]
		if !jsontext.Value(line).IsValid(jsontext.AllowDuplicateNames(true)) {
			continue
		}
		var step struct {
			Type    string
			Source  string
			Status  string
			Index   *uint64 `json:"step_index"`
			Content json.RawMessage
		}
		if json.Unmarshal(line, &step) != nil {
			continue
		}
		if step.Type == "USER_INPUT" {
			if inputStep == nil || step.Index != nil && *step.Index == *inputStep {
				result.InputStep = step.Index
				return result
			}
			// Walking backwards across another input discards its whole turn.
			result = StopTranscript{}
			modelSeen = false
			continue
		}
		if modelSeen || step.Type != "PLANNER_RESPONSE" || step.Source != "MODEL" {
			continue
		}
		// A tool-only or unfinished step masks any earlier model text.
		modelSeen = true
		var content string
		if (step.Status == "" || step.Status == "DONE") && json.Unmarshal(step.Content, &content) == nil {
			result.Final = stopFinalText(content)
		}
		if inputStep == nil && result.Final != nil {
			return result
		}
	}
	if inputStep != nil {
		return StopTranscript{}
	}
	return result
}

// processHome is the home native's ProviderEnvironment captures
// (skill_installation/providers.rs :29-47): Rust's env::home_dir.
var processHome = invoke.HomeDir

func agyUsageRoot(root home.Root) (string, bool) {
	homeDir, err := processHome()
	if err != nil {
		return "", false
	}
	// Check the opened hook target as setup does, but look up consent
	// under the configured path even when hooks.json is a link. A profile's
	// hooks are TMT's own file, so the person's choice stays the consent.
	settings := filepath.Join(homeDir, ".gemini", "config", "hooks.json")
	observed := settings
	if profile := profileRoot(); profile != "" {
		observed = filepath.Join(profile, "config", "hooks.json")
	}
	if !hasSetupAgyObserverAt(observed, "Stop", 0o022) || !usage.SettingsAllowed(root, "agy", settings) {
		return "", false
	}
	appData := invoke.Getenv("ANTIGRAVITY_APP_DATA_DIR")
	if appData == "" {
		appData = filepath.Join(homeDir, ".gemini", "antigravity-cli")
	}
	brain, err := filepath.Abs(filepath.Join(appData, "brain"))
	if err != nil {
		return "", false
	}
	return brain, true
}

func agySessionLocator(session string) string {
	if strings.ContainsAny(session, "/\\") || session == "." || session == ".." {
		return ""
	}
	return filepath.Join(session, ".system_generated", "logs", "transcript.jsonl")
}

func agyUsageInput(brain, locator string, target core.RuntimeUsageTarget, observedAtMs uint64) runtime.AppendUsageInput {
	fields := usage.Document(target.State)
	previous := usage.Previous(fields["consumption"])
	observed := agyObservedModel(fields["observed"], observedAtMs)
	fallback := ""
	if previous != nil {
		fallback = observed
	}
	return runtime.AppendUsageInput{
		Read: func(ctx context.Context) (*usage.Source, error) {
			return usage.ReadScopedSource(ctx, brain, locator)
		},
		Parse:   func(line []byte) (*usage.Message, bool) { return agyUsageMessage(line, fallback) },
		Context: agyUsageContext,
		Adjust: func(state *core.UsageCounterState) *core.UsageCounterState {
			adjustAgyReading(state, previous, observed)
			return state
		},
	}
}

func adjustAgyReading(state, previous *core.UsageCounterState, observed string) {
	if state.Value.UsageTokens == (core.UsageTokens{}) && state.Value.Complete {
		reason := "no-token-source"
		state.Value.Complete, state.Value.IncompleteReason = false, &reason
	}
	absorbed := previous == nil && state.Cursor != nil && state.Cursor.Counts != nil
	if !absorbed && len(state.Value.DeltaByModel) == 0 && observed != "" {
		state.Value.DeltaByModel = []core.UsageModel{{ModelID: observed}}
	}
}

// HasSetupStopObserver reports whether the native TMT turn-end hook is installed.
func HasSetupStopObserver() bool {
	return hasSetupAgyObserver("Stop")
}

// LaunchHasStartObserver reports native start_hook_installed for the root
// that this launch selects.
func LaunchHasStartObserver(args []string) bool {
	// A profile launch puts its root first.
	if len(args) > 0 {
		if root, selected := strings.CutPrefix(args[0], "--gemini_dir="); selected {
			return hasSetupAgyObserverAt(filepath.Join(root, "config", "hooks.json"), "SessionStart", 0)
		}
	}
	return hasSetupAgyObserver("SessionStart")
}

// SeatHasStopObserver reports the turn-end hook another seat runs with. Its
// profile root is "" for the person's own setup, whatever the caller runs in.
func SeatHasStopObserver(profile string) bool {
	if profile != "" {
		return hasSetupAgyObserverAt(filepath.Join(profile, "config", "hooks.json"), "Stop", 0)
	}
	return userHasSetupAgyObserver("Stop")
}

// profileRoot is the isolated profile this process was launched in, "" for
// none: `run --profile` places agy's data at
// <data root>/profiles/<name>/agy/antigravity-cli.
func profileRoot() string {
	root, leaf := filepath.Split(invoke.Getenv("ANTIGRAVITY_APP_DATA_DIR"))
	root = filepath.Clean(root)
	if leaf != "antigravity-cli" || !filepath.IsAbs(root) || filepath.Base(root) != "agy" ||
		filepath.Base(filepath.Dir(filepath.Dir(root))) != home.ProfilesDirectory {
		return ""
	}
	return root
}

func hasSetupAgyObserver(event string) bool {
	if profile := profileRoot(); profile != "" {
		return hasSetupAgyObserverAt(filepath.Join(profile, "config", "hooks.json"), event, 0)
	}
	return userHasSetupAgyObserver(event)
}

func userHasSetupAgyObserver(event string) bool {
	homeDir, err := processHome()
	if err != nil {
		return false
	}
	return hasSetupAgyObserverAt(filepath.Join(homeDir, ".gemini", "config", "hooks.json"), event, 0)
}

func hasSetupAgyObserverAt(path, event string, forbiddenLinkMode os.FileMode) bool {
	info, err := os.Lstat(path)
	if err != nil {
		return false
	}
	// Native read_provider_settings allows named hook files to link to an
	// effective-user-owned regular file. Check ownership on the opened file.
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := filepath.EvalSymlinks(path)
		return err == nil && ownedAgyHookAt(target, event, true, forbiddenLinkMode)
	}
	return ownedAgyHookAt(path, event, false, 0)
}

func ownedAgyHookAt(path, event string, requireOwner bool, forbiddenMode os.FileMode) bool {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return false
	}
	defer root.Close()
	fd, err := root.Open(".")
	if err != nil {
		return false
	}
	defer fd.Close()
	file, err := sys.OpenEntryNoFollow(fd, filepath.Base(path), os.O_RDONLY, 0)
	if err != nil {
		return false
	}
	defer file.Close()
	const limit = 1024 * 1024
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return false
	}
	if requireOwner && (!sys.FileOwnedByEffectiveUser(info) || info.Mode().Perm()&forbiddenMode != 0) {
		return false
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || len(data) > limit || !utf8.Valid(data) {
		return false
	}
	return ownedAgyHookDocument(data, event)
}

func ownedAgyHookDocument(data []byte, event string) bool {
	var top map[string]jsontext.Value
	var hooks map[string]jsontext.Value
	var entries []map[string]jsontext.Value
	if jsonv2.Unmarshal(data, &top) != nil || jsonv2.Unmarshal(top["tmt"], &hooks) != nil ||
		jsonv2.Unmarshal(hooks[event], &entries) != nil || entries == nil {
		return false
	}
	count := 0
	for _, entry := range entries {
		if entry == nil {
			return false
		}
		var command *string
		var kind string
		var timeout int
		if entry["command"] == nil {
			continue
		}
		if json.Unmarshal(entry["command"], &command) != nil || command == nil {
			return false
		}
		if !strings.Contains(*command, "__hook agy") {
			continue
		}
		quoted, ok := strings.CutSuffix(*command, " __hook agy")
		if !ok || len(quoted) < 2 || quoted[0] != '\'' || quoted[len(quoted)-1] != '\'' {
			return false
		}
		launcher := strings.ReplaceAll(quoted[1:len(quoted)-1], "'\\''", "'")
		if !filepath.IsAbs(launcher) || "'"+strings.ReplaceAll(launcher, "'", "'\\''")+"'" != quoted ||
			len(entry) != 3 || json.Unmarshal(entry["type"], &kind) != nil || kind != "command" ||
			json.Unmarshal(entry["timeout"], &timeout) != nil || timeout != 3 {
			return false
		}
		count++
	}
	return count == 1
}

func agyObservedModel(raw json.RawMessage, now uint64) string {
	var record struct {
		Model        string `json:"model"`
		ObservedAtMs uint64 `json:"observedAtMs"`
	}
	if json.Unmarshal(raw, &record) != nil || record.ObservedAtMs == 0 || record.ObservedAtMs > now ||
		!usage.ValidModel(record.Model) || strings.EqualFold(record.Model, "auto") {
		return ""
	}
	return record.Model
}

func agyUsageFields(line []byte) (map[string]json.RawMessage, bool) {
	var fields map[string]json.RawMessage
	if !json.Valid(line) {
		return nil, false
	}
	if json.Unmarshal(line, &fields) != nil {
		return nil, true
	}
	var kind, source string
	if json.Unmarshal(fields["type"], &kind) != nil || kind != "PLANNER_RESPONSE" ||
		json.Unmarshal(fields["source"], &source) != nil || source != "MODEL" {
		return nil, true
	}
	return fields, true
}

func agyUsageContext(line []byte) (uint64, bool) {
	fields, valid := agyUsageFields(line)
	if !valid || fields == nil {
		return 0, false
	}
	c, ok := agyInput(fields)
	return c.Input, ok
}

func agyUsageMessage(line []byte, fallback string) (*usage.Message, bool) {
	fields, valid := agyUsageFields(line)
	if !valid || fields == nil {
		return nil, valid
	}
	if fields["input_tokens"] == nil && fields["output_tokens"] == nil {
		return nil, true
	}
	counts, ok := agyInput(fields)
	output, step := agyCount(fields["output_tokens"]), agyCount(fields["step_index"])
	if !ok || output == nil || step == nil {
		return nil, false
	}
	counts.Output = *output
	if !usage.ValidTotals(counts.Tokens()) {
		return nil, false
	}
	name := fallback
	if model, exists := fields["model"]; exists {
		name = ""
		_ = json.Unmarshal(model, &name)
	}
	var model *string
	if usage.ValidModel(name) && !strings.EqualFold(name, "auto") {
		model = &name
	}
	return &usage.Message{ID: usage.HashID(strconv.FormatUint(*step, 10)), Counts: counts, Model: model}, true
}

func agyInput(fields map[string]json.RawMessage) (core.UsageCounts, bool) {
	input, cached := agyCount(fields["input_tokens"]), agyCount(fields["cache_read_tokens"])
	if input == nil || *input > usage.MaxInteger || fields["cache_read_tokens"] != nil && cached == nil {
		return core.UsageCounts{}, false
	}
	counts := core.UsageCounts{Input: *input}
	if cached != nil {
		if *cached > usage.MaxInteger-counts.Input {
			return core.UsageCounts{}, false
		}
		counts.Cached = *cached
		counts.Input += *cached
	}
	return counts, true
}

func agyCount(raw json.RawMessage) *uint64 {
	var value *uint64
	if json.Unmarshal(raw, &value) != nil {
		return nil
	}
	return value
}
