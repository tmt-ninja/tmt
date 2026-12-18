package claude

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// errClaudeSettings is a refusal with no native sentence: a settings file
// that cannot be opened or read, a credential file name, a HOME that is not
// absolute.
var errClaudeSettings = errors.New("Claude launch settings cannot be composed safely")

// The reasons native prints after "session-only Digest hooks unavailable for
// this launch: ", word for word. drivers/claude/digest.rs prepare (:18-136)
// has its own; setup/mod.rs PlanError (:112-121) are composition's; the
// UTF-8 one is setup/publication.rs read_regular_settings (:117-119).
var (
	errHookLauncher         = errors.New("Invalid hook launcher.")
	errLaunchCoordinates    = errors.New("Invalid hook launch coordinates.")
	errLaunchDisablesHooks  = errors.New("The provider launch explicitly disables hooks.")
	errSettingSourcesValue  = errors.New("--setting-sources requires a UTF-8 value.")
	errSettingSources       = errors.New("Ambiguous or unknown --setting-sources selection.")
	errSettingsValue        = errors.New("--settings requires UTF-8 settings.")
	errMultipleSettings     = errors.New("Multiple --settings values cannot be composed safely.")
	errSettingsFileMissing  = errors.New("The explicit settings file does not exist.")
	errSettingsNotUTF8      = errors.New("Provider settings must be UTF-8 JSON.")
	errLaunchSettingsLarge  = errors.New("Launch settings exceed 1 MiB.")
	errInvalidSettings      = errors.New("Provider settings must be valid JSON with unambiguous hook objects and arrays.")
	errEditedHook           = errors.New("A TMT hook was edited or duplicated; preserve it and resolve the conflict before setup.")
	errSettingsTooLarge     = errors.New("Provider settings exceed the 1 MiB setup limit.")
	errUnsupportedLifecycle = errors.New("This provider does not support lifecycle setup.")
)

type digestLaunchSettings struct {
	launch       core.HookCaptureLaunch
	includeRules bool
	dir          string
	env          []string
}

// AddDigestLaunchHooks composes the currently selected settings for one
// verified launch. Native setup hooks remain the only persistent observers.
func AddDigestLaunchHooks(command ports.ProcessSpec, executable string, launch core.HookCaptureLaunch, includeRules bool) (ports.ProcessSpec, error) {
	if !core.ValidUUID(string(launch.IdentityID)) || !core.ValidUUID(string(launch.BindingID)) ||
		launch.OwnerPID == 0 || launch.OwnerStart == "" {
		return ports.ProcessSpec{}, errLaunchCoordinates
	}
	dir := command.Dir
	if dir == "" {
		var err error
		dir, err = os.Getwd()
		if err != nil {
			return ports.ProcessSpec{}, err
		}
	}
	args, err := composeLaunchHooks(command.Args, executable, &digestLaunchSettings{launch: launch, includeRules: includeRules, dir: dir, env: command.Env})
	if err != nil {
		return ports.ProcessSpec{}, err
	}
	command.Args = args
	return command, nil
}

// HasSetupStopObserver checks whether the active provider config has an exact
// setup-owned full Stop observer. Missing, edited and unreadable settings
// do not grant reply or transcript capture.
func HasSetupStopObserver() bool {
	dir, err := os.Getwd()
	if err != nil {
		return false
	}
	settings := digestLaunchSettings{dir: dir, env: os.Environ()}
	hooks, err := settings.global(true)
	if err != nil {
		return false
	}
	stops, err := hooks.groups("Stop")
	if err != nil {
		return false
	}
	owned, err := claudeSetupOwnsEvent(stops, "")
	return owned && err == nil
}

func (plan *digestLaunchSettings) global(includeUser bool) (claudeHookSettings, error) {
	if !includeUser {
		return nil, nil
	}
	config, err := plan.configRoot()
	if err != nil {
		return nil, err
	}
	value, exists, err := readClaudeSettings(filepath.Join(config, "settings.json"))
	if err != nil || !exists {
		return nil, err
	}
	_, hooks, err := decodeClaudeSettings(value)
	return hooks, err
}

// globalText is the user's settings text for a launch, "{}" when the launch
// leaves the user source out or the file is absent (native digest.rs
// :104-112).
func (plan *digestLaunchSettings) globalText(includeUser bool) (string, error) {
	if !includeUser {
		return "{}", nil
	}
	config, err := plan.configRoot()
	if err != nil {
		return "", err
	}
	value, exists, err := readClaudeSettings(filepath.Join(config, "settings.json"))
	if err != nil || !exists {
		return "{}", err
	}
	return value, nil
}

// claudeProcessHome is the home native falls back to when the prepared
// environment names none: Rust's env::home_dir (ProviderEnvironment::capture,
// skill_installation/providers.rs :30-47), HOME else the account's entry.
var claudeProcessHome = invoke.HomeDir

func (plan *digestLaunchSettings) configRoot() (string, error) {
	if config, _ := invoke.EnvValue(plan.env, "CLAUDE_CONFIG_DIR"); config != "" {
		return claudeAbsolutePath(plan.dir, config), nil
	}
	home, err := plan.home()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude"), nil
}

// home is native ProviderEnvironment's home: the prepared environment's HOME
// when it is not empty (with_child_overrides, providers.rs :74), else the
// process home. Go-only: it must be absolute.
func (plan *digestLaunchSettings) home() (string, error) {
	home, _ := invoke.EnvValue(plan.env, "HOME")
	if home == "" {
		var err error
		if home, err = claudeProcessHome(); err != nil {
			return "", errClaudeSettings
		}
	}
	if !filepath.IsAbs(home) {
		return "", errClaudeSettings
	}
	return home, nil
}

func claudeAbsolutePath(dir, value string) string {
	if filepath.IsAbs(value) {
		return filepath.Clean(value)
	}
	return filepath.Join(dir, value)
}

func readClaudeSettings(path string) (string, bool, error) {
	name := filepath.Base(path)
	switch strings.ToLower(name) {
	case "auth.json", ".credentials.json", "credentials.json", "owner.key":
		return "", false, errClaudeSettings
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, errClaudeSettings
	}
	defer root.Close()
	dir, err := root.Open(".")
	if err != nil {
		return "", false, errClaudeSettings
	}
	defer dir.Close()
	file, err := sys.OpenEntryNoFollow(dir, name, os.O_RDONLY, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, errClaudeSettings
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > settingsLimit {
		return "", false, errClaudeSettings
	}
	data, err := io.ReadAll(io.LimitReader(file, settingsLimit+1))
	if err != nil || len(data) > settingsLimit {
		return "", false, errClaudeSettings
	}
	if !utf8.Valid(data) {
		return "", false, errSettingsNotUTF8
	}
	return string(data), true, nil
}

type claudeHookSettings map[string]jsontext.Value

func (settings claudeHookSettings) groups(event string) ([]jsontext.Value, error) {
	raw, ok := settings[event]
	if !ok {
		return nil, nil
	}
	var groups []jsontext.Value
	if json.Unmarshal(raw, &groups) != nil || groups == nil {
		return nil, errInvalidSettings
	}
	return groups, nil
}

// decodeClaudeSettings is the two checks below on one settings text.
func decodeClaudeSettings(input string) (map[string]jsontext.Value, claudeHookSettings, error) {
	settings, err := decodeClaudeSwitches(input)
	if err != nil {
		return nil, nil, err
	}
	hooks, err := decodeClaudeHooks(settings)
	return settings, hooks, err
}

// decodeClaudeSwitches is native setup/document.rs compose_launch_hooks
// :90-101 on one document: an object without repeated names, whose two
// switches are booleans (else invalid settings) and are not on (else the
// provider does not support lifecycle setup).
func decodeClaudeSwitches(input string) (map[string]jsontext.Value, error) {
	var settings map[string]jsontext.Value
	if len(input) > settingsLimit || json.Unmarshal([]byte(input), &settings) != nil || settings == nil {
		return nil, errInvalidSettings
	}
	for _, key := range []string{"disableAllHooks", "allowManagedHooksOnly"} {
		raw, ok := settings[key]
		if !ok {
			continue
		}
		switch raw.Kind() {
		case 'f':
		case 't':
			return nil, errUnsupportedLifecycle
		default:
			return nil, errInvalidSettings
		}
	}
	return settings, nil
}

func decodeClaudeHooks(settings map[string]jsontext.Value) (claudeHookSettings, error) {
	hooks := make(claudeHookSettings)
	if raw, ok := settings["hooks"]; ok && (json.Unmarshal(raw, &hooks) != nil || hooks == nil) {
		return nil, errInvalidSettings
	}
	return hooks, nil
}

// claudeSetupOwnsEvent is native setup/document.rs owned_event (:132-154)
// and owned (:158-213) over one event's entries: every handler of an entry
// is read before its candidates are counted, and every entry before the
// owned ones are, so what cannot be read is invalid settings before an
// edited or duplicated hook is.
func claudeSetupOwnsEvent(groups []jsontext.Value, matcher string) (bool, error) {
	owned := 0
	for _, raw := range groups {
		var group map[string]jsontext.Value
		var hooks []jsontext.Value
		if json.Unmarshal(raw, &group) != nil || json.Unmarshal(group["hooks"], &hooks) != nil || hooks == nil {
			return false, errInvalidSettings
		}
		var candidates []string
		for _, item := range hooks {
			var fields map[string]jsontext.Value
			if json.Unmarshal(item, &fields) != nil || fields == nil {
				return false, errInvalidSettings
			}
			value, present := fields["command"]
			if !present {
				continue
			}
			var command string
			if value.Kind() != '"' || json.Unmarshal(value, &command) != nil {
				return false, errInvalidSettings
			}
			if !strings.Contains(command, "__hook claude") || foreignHookLauncher(command) {
				continue
			}
			candidates = append(candidates, command)
		}
		if len(candidates) == 0 {
			continue
		}
		if len(candidates) != 1 {
			return false, errEditedHook
		}
		command := candidates[0]
		quoted, exact := strings.CutSuffix(command, " __hook claude")
		if !exact || len(quoted) < 2 || quoted[0] != '\'' || quoted[len(quoted)-1] != '\'' {
			return false, errEditedHook
		}
		launcher := strings.ReplaceAll(quoted[1:len(quoted)-1], "'\\''", "'")
		var strict hookGroup
		_, hasMatcher := group["matcher"]
		if !filepath.IsAbs(launcher) || quoteHookWord(launcher) != quoted ||
			json.Unmarshal(raw, &strict, json.RejectUnknownMembers(true)) != nil ||
			hasMatcher != (matcher != "") || strict.Matcher != matcher ||
			!slices.Equal(strict.Hooks, []hookCommand{{Type: "command", Command: command, Timeout: 3}}) {
			return false, errEditedHook
		}
		owned++
	}
	if owned > 1 {
		return false, errEditedHook
	}
	return owned == 1, nil
}

// foreignHookLauncher is Go only: the isolated build needs its own observer
// and data root, so a well-formed hook of another launcher name is not a
// candidate there.
func foreignHookLauncher(command string) bool {
	if flavor.NativeCompatible {
		return false
	}
	quoted, exact := strings.CutSuffix(command, " __hook claude")
	if !exact || len(quoted) < 2 || quoted[0] != '\'' || quoted[len(quoted)-1] != '\'' {
		return false
	}
	return filepath.Base(strings.ReplaceAll(quoted[1:len(quoted)-1], "'\\''", "'")) != flavor.Binary
}

func quoteHookWord(word string) string {
	return "'" + strings.ReplaceAll(word, "'", "'\\''") + "'"
}
