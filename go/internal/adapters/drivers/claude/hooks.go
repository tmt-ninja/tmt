package claude

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const settingsLimit = 1024 * 1024

type hookCommand struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

// hookGroup encodes like native's observer entry: "hooks" first, and a
// matcher added after it (drivers/claude/digest.rs).
type hookGroup struct {
	Hooks   []hookCommand `json:"hooks"`
	Matcher string        `json:"matcher,omitempty"`
}

// AddLaunchHooks attaches lifecycle hooks to a prepared foreground command.
func AddLaunchHooks(command ports.ProcessSpec, executable string) (ports.ProcessSpec, error) {
	args, err := withHooks(command.Args, executable)
	if err != nil {
		return ports.ProcessSpec{}, err
	}
	command.Args = args
	return command, nil
}

// StartsAtPrompt mirrors Claude's native empty-prompt launch check. Positional
// text, unknown options and explicit end-of-options do not prove readiness.
func StartsAtPrompt(command ports.ProcessSpec) bool {
	for i := 0; i < len(command.Args); i++ {
		flag, _, inline := strings.Cut(command.Args[i], "=")
		switch flag {
		case "--session-id", "--resume", "-r", "--model", "--effort", "--permission-mode", "--add-dir", "--agent":
			if !inline {
				i++
				if i == len(command.Args) {
					return false
				}
			}
		case "--continue", "-c", "--dangerously-skip-permissions", "--allow-dangerously-skip-permissions", "--verbose":
			if inline {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// withHooks adds the native lifecycle observations to Claude's invocation-only
// settings layer. The caller supplies the current build’s executable with a wired __hook handler.
func withHooks(args []string, executable string) ([]string, error) {
	return composeLaunchHooks(args, executable, nil)
}

func composeLaunchHooks(args []string, executable string, digest *digestLaunchSettings) ([]string, error) {
	if !filepath.IsAbs(executable) || filepath.Base(executable) != flavor.Binary ||
		strings.IndexFunc(executable, unicode.IsControl) >= 0 || !invoke.IsExecutable(executable) {
		return nil, errors.New("Claude hooks require an absolute " + flavor.Binary + " callback executable")
	}
	boundary := slices.Index(args, "--")
	if boundary < 0 {
		boundary = len(args)
	}
	insert, remove := boundary, 0
	input := "{}"
	includeUser := true
	var sourcesSeen bool
	for i := 0; i < boundary; i++ {
		word := args[i]
		if word == "--bare" || word == "--safe-mode" {
			return nil, errors.New("the Claude launch disables hooks")
		}
		value, inline := strings.CutPrefix(word, "--setting-sources=")
		if word == "--setting-sources" || inline {
			if sourcesSeen {
				return nil, errClaudeSettings
			}
			sourcesSeen = true
			if !inline {
				i++
				if i >= boundary {
					return nil, errClaudeSettings
				}
				value = args[i]
			}
			includeUser = false
			for source := range strings.SplitSeq(value, ",") {
				switch source {
				case "user":
					includeUser = true
				case "", "project", "local":
				default:
					return nil, errClaudeSettings
				}
			}
			continue
		}
		value, inline = strings.CutPrefix(word, "--settings=")
		if word == "--settings" || inline {
			if remove != 0 {
				return nil, errors.New("multiple Claude --settings values cannot be composed")
			}
			insert, remove = i, 1
			if !inline {
				if i+1 >= boundary {
					return nil, errors.New("Claude --settings requires inline JSON")
				}
				i++
				value = args[i]
				remove++
			}
			input = value
		}
	}
	if digest != nil && !strings.HasPrefix(strings.TrimSpace(input), "{") {
		value, exists, err := readClaudeSettings(claudeAbsolutePath(digest.dir, input))
		if err != nil || !exists {
			return nil, errClaudeSettings
		}
		input = value
	}
	_, hooks, err := decodeClaudeSettings(input)
	if err != nil {
		return nil, err
	}
	// Native setup/document.rs compose_launch_hooks splices the raw text:
	// every byte of the caller's settings stays, and each new event is
	// appended in observation order.
	hooksText, found, err := rawField(input, "hooks")
	if err != nil {
		return nil, errClaudeSettings
	}
	if !found {
		hooksText = "{}"
	}
	var global claudeHookSettings
	if digest != nil {
		global, err = digest.global(includeUser)
		if err != nil {
			return nil, err
		}
	}
	launcher := quoteHookWord(executable)
	for _, event := range []string{"SessionStart", "SessionEnd", "UserPromptSubmit", "Stop",
		"Notification", "PostToolUse", "PostToolUseFailure", "PreToolUse", "PermissionRequest"} {
		command := launcher + " __hook claude"
		matcher := ""
		if event == "Stop" {
			command += " --activity-only"
		}
		if event == "PreToolUse" {
			matcher = "AskUserQuestion|ExitPlanMode"
		}
		localGroups, err := hooks.groups(event)
		if err != nil {
			return nil, err
		}
		if digest != nil {
			localOwned, err := claudeSetupOwnsEvent(localGroups, matcher)
			if err != nil {
				return nil, err
			}
			globalGroups, err := global.groups(event)
			if err != nil {
				return nil, err
			}
			globalOwned, err := claudeSetupOwnsEvent(globalGroups, matcher)
			if err != nil {
				return nil, err
			}
			if localOwned || globalOwned {
				continue
			}
		}
		group := hookGroup{Matcher: matcher, Hooks: []hookCommand{{Type: "command", Command: command, Timeout: 3}}}
		encoded, err := json.Marshal(group)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(localGroups, func(existing jsontext.Value) bool {
			var group hookGroup
			return json.Unmarshal(existing, &group) == nil && group.Matcher == matcher &&
				slices.Contains(group.Hooks, hookCommand{Type: "command", Command: command, Timeout: 3})
		}) {
			continue
		}
		if hooksText, err = appendRawEvent(hooksText, event, string(encoded)); err != nil {
			return nil, err
		}
	}
	if digest != nil {
		scope, err := json.Marshal(digest.launch)
		if err != nil {
			return nil, err
		}
		entry, err := json.Marshal(hookGroup{Hooks: []hookCommand{{Type: "command", Timeout: 3,
			Command: launcher + " __digest-hook claude --launch " + quoteHookWord(string(scope)),
		}}})
		if err != nil {
			return nil, err
		}
		if hooksText, err = appendRawEvent(hooksText, "Stop", string(entry)); err != nil {
			return nil, err
		}
	}
	data, err := setRawField(input, "hooks", hooksText)
	if err != nil {
		return nil, errClaudeSettings
	}
	if len(data) > settingsLimit {
		return nil, errors.New("Claude launch settings exceed 1 MiB")
	}
	args = slices.Clone(args)
	return slices.Replace(args, insert, insert+remove, "--settings", data), nil
}

// rawField is native setup/document.rs field: the raw text of the first
// top-level member named key in the JSON object text.
func rawField(text, key string) (string, bool, error) {
	start, end, found, err := rawFieldSpan(text, key)
	if err != nil || !found {
		return "", found, err
	}
	return text[start:end], true, nil
}

func rawFieldSpan(text, key string) (start, end int, found bool, err error) {
	decoder := jsontext.NewDecoder(strings.NewReader(text))
	if token, err := decoder.ReadToken(); err != nil || token.Kind() != '{' {
		return 0, 0, false, errClaudeSettings
	}
	for decoder.PeekKind() != '}' {
		token, err := decoder.ReadToken()
		if err != nil || token.Kind() != '"' {
			return 0, 0, false, errClaudeSettings
		}
		name := token.String()
		value, err := decoder.ReadValue()
		if err != nil {
			return 0, 0, false, errClaudeSettings
		}
		if !found && name == key {
			end = int(decoder.InputOffset())
			start, found = end-len(value), true
		}
	}
	if _, err := decoder.ReadToken(); err != nil {
		return 0, 0, false, errClaudeSettings
	}
	return start, end, found, nil
}

// setRawField is native set: an existing member's value is replaced in
// place; a new member goes before the closing brace as
// "{comma}\n  {key}: {value}\n".
func setRawField(text, key, value string) (string, error) {
	start, end, found, err := rawFieldSpan(text, key)
	if err != nil {
		return "", err
	}
	if found {
		return text[:start] + value + text[end:], nil
	}
	closing := strings.LastIndexByte(text, '}')
	if closing < 0 {
		return "", errClaudeSettings
	}
	var members map[string]jsontext.Value
	if json.Unmarshal([]byte(text), &members) != nil {
		return "", errClaudeSettings
	}
	comma := ""
	if len(members) > 0 {
		comma = ","
	}
	name, err := json.Marshal(key)
	if err != nil {
		return "", err
	}
	return text[:closing] + comma + "\n  " + string(name) + ": " + value + "\n" + text[closing:], nil
}

// appendRawEvent is native append_event: the event's existing entries keep
// their raw text and the new entry is appended.
func appendRawEvent(hooks, event, entry string) (string, error) {
	current, found, err := rawField(hooks, event)
	if err != nil {
		return "", errClaudeSettings
	}
	if !found {
		current = "[]"
	}
	var entries []jsontext.Value
	if json.Unmarshal([]byte(current), &entries) != nil {
		return "", errClaudeSettings
	}
	values := make([]string, 0, len(entries)+1)
	for _, raw := range entries {
		values = append(values, string(raw))
	}
	values = append(values, entry)
	return setRawField(hooks, event, "["+strings.Join(values, ",")+"]")
}
