package install

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

var invalidSetupSettings = errors.New("Provider settings must be valid JSON with unambiguous hook objects and arrays.")
var editedSetupHook = errors.New("A TMT hook was edited or duplicated; preserve it and resolve the conflict before setup.")

type setupHookEvent struct {
	name, matcher string
}

var setupLifecycle = []setupHookEvent{{name: "SessionStart"}, {name: "SessionEnd"}, {name: "UserPromptSubmit"}}

func inspectSetupSettings(body []byte, provider string) (bool, error) {
	_, stop, err := planSetupDocument(body, provider, "/", false, true)
	return stop, err
}

func setupHookEvents(provider string) (string, []setupHookEvent) {
	switch provider {
	case "claude":
		return "hooks", append(slices.Clone(setupLifecycle),
			setupHookEvent{name: "Notification"}, setupHookEvent{name: "PostToolUse"},
			setupHookEvent{name: "PostToolUseFailure"},
			setupHookEvent{name: "PreToolUse", matcher: "AskUserQuestion|ExitPlanMode"},
			setupHookEvent{name: "PermissionRequest"})
	case "codex":
		return "hooks", append(slices.Clone(setupLifecycle), setupHookEvent{name: "Interrupt"})
	case "agy":
		return "tmt", []setupHookEvent{
			{name: "SessionStart"}, {name: "PreInvocation"},
			{name: "PreToolUse", matcher: "ask_question"}, {name: "PostToolUse", matcher: "ask_question"},
		}
	default:
		return "", nil
	}
}

func setupHookObject(body []byte) (map[string]jsontext.Value, error) {
	layout, err := setupObjectSpans(body)
	if err != nil {
		return nil, err
	}
	fields := make(map[string]jsontext.Value, len(layout.fields))
	for key, span := range layout.fields {
		fields[key] = body[span.start:span.end]
	}
	return fields, nil
}

func setupEventOwned(body []byte, provider, matcher string) (bool, error) {
	launcher, err := setupEventLauncher(body, provider, matcher)
	return launcher != "", err
}

func setupEventLauncher(body []byte, provider, matcher string) (string, error) {
	if body == nil {
		return "", nil
	}
	var entries []jsontext.Value
	if json.Unmarshal(body, &entries, jsontext.AllowDuplicateNames(true)) != nil || entries == nil {
		return "", invalidSetupSettings
	}
	var seen string
	owned := 0
	for _, entry := range entries {
		launcher, err := setupEntryLauncher(entry, provider, matcher)
		if err != nil {
			return "", err
		}
		if launcher == "" {
			continue
		}
		owned++
		seen = launcher
	}
	// Native document.rs counts after reading every entry (:147-153), so an
	// unparsable later entry is invalid settings before two owned ones are
	// an edited hook.
	if owned > 1 {
		return "", editedSetupHook
	}
	return seen, nil
}

func setupEntryLauncher(body []byte, provider, matcher string) (string, error) {
	entry, err := setupHookObject(body)
	if err != nil {
		return "", err
	}
	grouped := provider != "agy" || matcher != ""
	handlers := []jsontext.Value{body}
	if grouped && (json.Unmarshal(entry["hooks"], &handlers, jsontext.AllowDuplicateNames(true)) != nil || handlers == nil) {
		return "", invalidSetupSettings
	}
	suffix := " __hook " + provider
	var owned map[string]jsontext.Value
	var ownedCommand string
	candidates := 0
	for _, handler := range handlers {
		fields, err := setupHookObject(handler)
		if err != nil {
			return "", err
		}
		if fields["command"] == nil {
			continue
		}
		var command string
		if json.Unmarshal(fields["command"], &command) != nil || bytes.Equal(bytes.TrimSpace(fields["command"]), []byte("null")) {
			return "", invalidSetupSettings
		}
		if strings.Contains(command, "__hook "+provider) {
			candidates++
			owned, ownedCommand = fields, command
		}
	}
	if owned == nil {
		return "", nil
	}
	// Native owned reads every handler before it counts the candidates
	// (document.rs :171-190).
	if candidates != 1 {
		return "", editedSetupHook
	}
	quoted, exact := strings.CutSuffix(ownedCommand, suffix)
	if !exact || len(quoted) < 2 || quoted[0] != '\'' || quoted[len(quoted)-1] != '\'' {
		return "", editedSetupHook
	}
	launcher := strings.ReplaceAll(quoted[1:len(quoted)-1], "'\\''", "'")
	if !filepath.IsAbs(launcher) || core.CommandWord(launcher) != quoted ||
		len(owned) != 3 || !setupStringEquals(owned["type"], "command") ||
		!bytes.Equal(bytes.TrimSpace(owned["timeout"]), []byte("3")) {
		return "", editedSetupHook
	}
	if grouped {
		fieldCount := 1
		if matcher != "" {
			fieldCount++
		}
		if len(handlers) != 1 || len(entry) != fieldCount ||
			matcher != "" && !setupStringEquals(entry["matcher"], matcher) {
			return "", editedSetupHook
		}
	}
	return launcher, nil
}

func setupStringEquals(body []byte, expected string) bool {
	var value string
	return json.Unmarshal(body, &value) == nil && value == expected
}
