package install

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"path/filepath"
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
	if body == nil {
		return false, nil
	}
	root, err := setupHookObject(body)
	if err != nil {
		return false, err
	}
	container := "hooks"
	var events []setupHookEvent
	switch provider {
	case "claude":
		events = []setupHookEvent{
			{name: "Notification"}, {name: "PostToolUse"}, {name: "PostToolUseFailure"},
			{name: "PreToolUse", matcher: "AskUserQuestion|ExitPlanMode"}, {name: "PermissionRequest"},
		}
	case "codex":
		events = []setupHookEvent{{name: "Interrupt"}}
	case "agy":
		container = "tmt"
		events = []setupHookEvent{
			{name: "SessionStart"}, {name: "PreInvocation"},
			{name: "PreToolUse", matcher: "ask_question"}, {name: "PostToolUse", matcher: "ask_question"},
		}
	}
	if provider != "agy" {
		events = append(append([]setupHookEvent(nil), setupLifecycle...), events...)
	}
	if root[container] == nil {
		return false, nil
	}
	hooks, err := setupHookObject(root[container])
	if err != nil {
		return false, err
	}
	for _, event := range events {
		if _, err := setupEventOwned(hooks[event.name], provider, event.matcher); err != nil {
			return false, err
		}
	}
	// Native Keep skips turn-end entries that did not establish exact ownership.
	stop, _ := setupEventOwned(hooks["Stop"], provider, "")
	return stop, nil
}

func setupHookObject(body []byte) (map[string]jsontext.Value, error) {
	var fields map[string]jsontext.Value
	if json.Unmarshal(body, &fields) != nil || fields == nil {
		return nil, invalidSetupSettings
	}
	return fields, nil
}

func setupEventOwned(body []byte, provider, matcher string) (bool, error) {
	if body == nil {
		return false, nil
	}
	var entries []jsontext.Value
	if json.Unmarshal(body, &entries) != nil || entries == nil {
		return false, invalidSetupSettings
	}
	seen := false
	for _, entry := range entries {
		owned, err := setupEntryOwned(entry, provider, matcher)
		if err != nil {
			return false, err
		}
		if owned && seen {
			return false, editedSetupHook
		}
		seen = seen || owned
	}
	return seen, nil
}

func setupEntryOwned(body []byte, provider, matcher string) (bool, error) {
	entry, err := setupHookObject(body)
	if err != nil {
		return false, err
	}
	grouped := provider != "agy" || matcher != ""
	handlers := []jsontext.Value{body}
	if grouped && (json.Unmarshal(entry["hooks"], &handlers) != nil || handlers == nil) {
		return false, invalidSetupSettings
	}
	suffix := " __hook " + provider
	var owned map[string]jsontext.Value
	var ownedCommand string
	for _, handler := range handlers {
		fields, err := setupHookObject(handler)
		if err != nil {
			return false, err
		}
		if fields["command"] == nil {
			continue
		}
		var command string
		if json.Unmarshal(fields["command"], &command) != nil || bytes.Equal(bytes.TrimSpace(fields["command"]), []byte("null")) {
			return false, invalidSetupSettings
		}
		if strings.Contains(command, "__hook "+provider) {
			if owned != nil {
				return false, editedSetupHook
			}
			owned, ownedCommand = fields, command
		}
	}
	if owned == nil {
		return false, nil
	}
	quoted, exact := strings.CutSuffix(ownedCommand, suffix)
	if !exact || len(quoted) < 2 || quoted[0] != '\'' || quoted[len(quoted)-1] != '\'' {
		return false, editedSetupHook
	}
	launcher := strings.ReplaceAll(quoted[1:len(quoted)-1], "'\\''", "'")
	if !filepath.IsAbs(launcher) || core.CommandWord(launcher) != quoted ||
		len(owned) != 3 || !setupStringEquals(owned["type"], "command") ||
		!bytes.Equal(bytes.TrimSpace(owned["timeout"]), []byte("3")) {
		return false, editedSetupHook
	}
	if grouped {
		fieldCount := 1
		if matcher != "" {
			fieldCount++
		}
		if len(handlers) != 1 || len(entry) != fieldCount ||
			matcher != "" && !setupStringEquals(entry["matcher"], matcher) {
			return false, editedSetupHook
		}
	}
	return true, nil
}

func setupStringEquals(body []byte, expected string) bool {
	var value string
	return json.Unmarshal(body, &value) == nil && value == expected
}
