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

// composeLaunchHooks adds the native lifecycle observations and the scoped
// Digest Stop to Claude's invocation-only settings layer (native
// drivers/claude/digest.rs). The executable is the current build with its
// __hook and __digest-hook handlers wired.
func composeLaunchHooks(args []string, executable string, digest *digestLaunchSettings) ([]string, error) {
	// Native digest.rs prepare :19-23.
	if !filepath.IsAbs(executable) || strings.IndexFunc(executable, unicode.IsControl) >= 0 {
		return nil, errHookLauncher
	}
	// Go only: the callback must be this build's own executable.
	if filepath.Base(executable) != flavor.Binary || !invoke.IsExecutable(executable) {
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
	// Native reads an option's value from the next argument whatever it is
	// (:43-48, :69-74), and only then refuses a second selection.
	for i := 0; i < boundary; i++ {
		word := args[i]
		if word == "--bare" || word == "--safe-mode" {
			return nil, errLaunchDisablesHooks
		}
		value, inline := strings.CutPrefix(word, "--setting-sources=")
		if word == "--setting-sources" || inline {
			if !inline {
				i++
				if i >= len(args) {
					return nil, errSettingSourcesValue
				}
				value = args[i]
			}
			if sourcesSeen {
				return nil, errSettingSources
			}
			sourcesSeen = true
			includeUser = false
			for source := range strings.SplitSeq(value, ",") {
				switch source {
				case "user":
					includeUser = true
				case "", "project", "local":
				default:
					return nil, errSettingSources
				}
			}
			continue
		}
		value, inline = strings.CutPrefix(word, "--settings=")
		if word == "--settings" || inline {
			at, count := i, 1
			if !inline {
				if i+1 >= len(args) {
					return nil, errSettingsValue
				}
				i++
				value = args[i]
				count++
			}
			if remove != 0 {
				return nil, errMultipleSettings
			}
			insert, remove = at, count
			input = value
		}
	}
	if !strings.HasPrefix(strings.TrimSpace(input), "{") {
		value, exists, err := readClaudeSettings(claudeAbsolutePath(digest.dir, input))
		if err != nil {
			return nil, err
		}
		if !exists {
			return nil, errSettingsFileMissing
		}
		input = value
	}
	if len(input) > settingsLimit {
		return nil, errLaunchSettingsLarge
	}
	// The user's settings are read before anything is validated (:104-112).
	globalText, err := digest.globalText(includeUser)
	if err != nil {
		return nil, err
	}
	// Native setup/document.rs compose_launch_hooks (:90-104): both
	// documents' switches, then the launch settings' hooks.
	settings, err := decodeClaudeSwitches(input)
	if err != nil {
		return nil, err
	}
	globalSettings, err := decodeClaudeSwitches(globalText)
	if err != nil {
		return nil, err
	}
	hooks, err := decodeClaudeHooks(settings)
	if err != nil {
		return nil, err
	}
	// It splices the raw text: every byte of the caller's settings stays,
	// and each new event is appended in observation order.
	hooksText, found, err := rawField(input, "hooks")
	if err != nil {
		return nil, errInvalidSettings
	}
	if !found {
		hooksText = "{}"
	}
	global, err := decodeClaudeHooks(globalSettings)
	if err != nil {
		return nil, err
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
		group := hookGroup{Matcher: matcher, Hooks: []hookCommand{{Type: "command", Command: command, Timeout: 3}}}
		encoded, err := json.Marshal(group)
		if err != nil {
			return nil, err
		}
		if hooksText, err = appendRawEvent(hooksText, event, string(encoded)); err != nil {
			return nil, err
		}
	}
	if digest.includeRules {
		// A Bash-only matcher makes Claude disguise Monitor commands as
		// Bash. Include Monitor so DecodeRuleHook can exclude it by name.
		group := hookGroup{Matcher: "Bash|Monitor", Hooks: []hookCommand{{
			Type: "command", Command: launcher + " __rule-hook claude", Timeout: 1,
		}}}
		encoded, err := json.Marshal(group)
		if err != nil {
			return nil, err
		}
		if hooksText, err = appendRawEvent(hooksText, "PreToolUse", string(encoded)); err != nil {
			return nil, err
		}
	}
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
	data, err := setRawField(input, "hooks", hooksText)
	if err != nil {
		return nil, errInvalidSettings
	}
	if len(data) > settingsLimit {
		return nil, errSettingsTooLarge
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
		return 0, 0, false, errInvalidSettings
	}
	for decoder.PeekKind() != '}' {
		token, err := decoder.ReadToken()
		if err != nil || token.Kind() != '"' {
			return 0, 0, false, errInvalidSettings
		}
		name := token.String()
		value, err := decoder.ReadValue()
		if err != nil {
			return 0, 0, false, errInvalidSettings
		}
		if !found && name == key {
			end = int(decoder.InputOffset())
			start, found = end-len(value), true
		}
	}
	if _, err := decoder.ReadToken(); err != nil {
		return 0, 0, false, errInvalidSettings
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
		return "", errInvalidSettings
	}
	var members map[string]jsontext.Value
	if json.Unmarshal([]byte(text), &members) != nil {
		return "", errInvalidSettings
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
		return "", errInvalidSettings
	}
	if !found {
		current = "[]"
	}
	var entries []jsontext.Value
	if json.Unmarshal([]byte(current), &entries) != nil {
		return "", errInvalidSettings
	}
	values := make([]string, 0, len(entries)+1)
	for _, raw := range entries {
		values = append(values, string(raw))
	}
	values = append(values, entry)
	return setRawField(hooks, event, "["+strings.Join(values, ",")+"]")
}
