package remotestore

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"os"
	"strconv"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Remote's user settings are one small JSON object in the Remote state
// directory. "open" controls whether pair opens the browser (default on);
// "sessionsPerDevice" limits sessions at open (absent or null: unlimited);
// "remoteName" names this Remote; "enabled" false turns every door off (see
// CheckAccess). Unknown keys are ignored, so a newer file
// never breaks an older executable.
const (
	settingsLeaf     = "settings.json"
	settingsLockLeaf = "settings.lock"
	enabledSetting   = "enabled"
	// settingsLimit: a larger file is not ours and reads as malformed.
	settingsLimit    = 4096
	settingsLockWait = time.Second
	// SettingsUnreadable is what a person is told when the file is damaged.
	SettingsUnreadable = "settings.json could not be read; defaults apply"
)

// Settings is one read of the settings file.
type Settings struct {
	open    *bool
	enabled *bool
	// accessUnknown: the file does not say whether Remote is on.
	accessUnknown     bool
	remoteName        string
	sessionsPerDevice *uint64
	sessionsSet       bool
	// Malformed: the file exists but could not be read; defaults apply.
	Malformed bool
}

// Open is whether pair opens the browser.
func (s Settings) Open() bool { return s.open == nil || *s.open }

// Source names where Open comes from.
func (s Settings) Source() string {
	if s.open != nil {
		return settingsLeaf
	}
	return "default"
}

// RemoteName is the configured name, when it is a valid device name.
func (s Settings) RemoteName() (string, bool) { return s.remoteName, s.remoteName != "" }

// ConfiguredSessionLimit preserves the full unsigned value in CLI output.
// The live session counter uses SessionsPerDevice to fit the host int range.
func (s Settings) ConfiguredSessionLimit() *uint64 {
	if s.sessionsPerDevice == nil {
		return nil
	}
	value := *s.sessionsPerDevice
	return &value
}

// SessionsPerDevice is the per-device session cap, or nil for unlimited.
func (s Settings) SessionsPerDevice() *int {
	if !s.sessionsSet {
		return nil
	}
	if s.sessionsPerDevice == nil {
		return nil
	}
	// A count above the host int range cannot be reached by a live slice.
	limit := int(min(*s.sessionsPerDevice, uint64(^uint(0)>>1)))
	return &limit
}

// SessionsSource names where SessionsPerDevice comes from.
func (s Settings) SessionsSource() string {
	if s.sessionsSet {
		return settingsLeaf
	}
	return "default"
}

func malformedSettings() Settings { return Settings{Malformed: true, accessUnknown: true} }

func parseSettings(data []byte) Settings {
	members, ok := objectMembers(data)
	if !ok {
		return malformedSettings()
	}
	var settings Settings
	for _, member := range members {
		switch member.name {
		case "open":
			switch member.value.Kind() {
			case 't', 'f':
				value := member.value.Kind() == 't'
				settings.open = &value
			case 'n':
			default:
				settings.Malformed = true
			}
		case enabledSetting:
			switch member.value.Kind() {
			case 't', 'f':
				value := member.value.Kind() == 't'
				settings.enabled = &value
			default:
				settings.Malformed, settings.accessUnknown = true, true
			}
		case "remoteName":
			var name string
			if member.value.Kind() == '"' && json.Unmarshal(member.value, &name) == nil && remoteprotocol.ValidDeviceName(name) {
				settings.remoteName = name
			}
		case "sessionsPerDevice":
			settings.sessionsSet = true
			if member.value.Kind() == 'n' {
				continue
			}
			limit, err := strconv.ParseUint(string(member.value), 10, 64)
			if err != nil || limit == 0 {
				settings.Malformed = true
				continue
			}
			value := limit
			settings.sessionsPerDevice = &value
		}
	}
	return settings
}

type member struct {
	name  string
	value jsontext.Value
}

// objectMembers reads a JSON object's members in file order; a repeated
// name keeps its last value in its first position.
func objectMembers(data []byte) ([]member, bool) {
	decoder := jsontext.NewDecoder(bytes.NewReader(data), jsontext.AllowDuplicateNames(true))
	if token, err := decoder.ReadToken(); err != nil || token.Kind() != '{' {
		return nil, false
	}
	var members []member
	for decoder.PeekKind() != '}' {
		token, err := decoder.ReadToken()
		if err != nil {
			return nil, false
		}
		name := token.String()
		value, err := decoder.ReadValue()
		if err != nil {
			return nil, false
		}
		entry := member{name, value.Clone()}
		replaced := false
		for index := range members {
			if members[index].name == entry.name {
				members[index].value, replaced = entry.value, true
			}
		}
		if !replaced {
			members = append(members, entry)
		}
	}
	if _, err := decoder.ReadToken(); err != nil {
		return nil, false
	}
	if _, err := decoder.ReadToken(); err != io.EOF {
		return nil, false
	}
	return members, true
}

// ReadSettingsOrDefault is for a command whose effect already happened:
// any failure is the defaults with Malformed set, never an error.
func ReadSettingsOrDefault(dataRoot string) Settings {
	settings, err := ReadSettings(dataRoot)
	if err != nil || settings.Malformed {
		return malformedSettings()
	}
	return settings
}

// ReadSettings reads this data root's settings under the setter's lock, so
// it never sees a half-written file. A missing directory or file is the
// defaults.
func ReadSettings(dataRoot string) (Settings, error) {
	dir, _, err := openRemoteDirectory(dataRoot, false)
	if err != nil || dir == nil {
		return Settings{}, err
	}
	defer dir.Close()
	lock, err := settingsLock(dir)
	if err != nil {
		return Settings{}, err
	}
	defer lock.Close()
	data, exists, err := readSettingsFile(dir)
	if err != nil || !exists {
		return Settings{}, err
	}
	return parseSettings(data), nil
}

func settingsLock(dir *os.File) (*os.File, error) {
	file, err := openPrivateFile(dir, settingsLockLeaf, os.O_RDWR|os.O_CREATE)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(settingsLockWait)
	for {
		locked, err := sys.TryLockExclusive(file)
		if err != nil || locked {
			if err != nil {
				file.Close()
			}
			return file, err
		}
		if !time.Now().Before(deadline) {
			file.Close()
			return nil, remoteprotocol.NewError("REMOTE_SETTINGS_BUSY", "Remote settings are busy.")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// errSettingsDamaged marks a settings.json whose type, owner or permission
// refuses every read. Other errors can pass by themselves.
var errSettingsDamaged = errors.New("settings.json cannot be read")

func readSettingsFile(dir *os.File) ([]byte, bool, error) {
	file, err := openPrivateFile(dir, settingsLeaf, os.O_RDONLY)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		if errors.Is(err, errPrivateMode) || errors.Is(err, fs.ErrPermission) || sys.IsSymlinkRefusal(err) {
			err = errors.Join(errSettingsDamaged, err)
		}
		return nil, false, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, settingsLimit+1))
	if err != nil {
		return nil, false, err
	}
	if len(data) > settingsLimit {
		// Too large to be ours: it reads as malformed.
		return []byte{}, true, nil
	}
	return data, true, nil
}

// SetSessionsPerDevice sets the cap, or nil for unlimited.
func SetSessionsPerDevice(dataRoot string, limit *uint64) (Settings, error) {
	value := jsontext.Value("null")
	if limit != nil {
		if *limit == 0 {
			return Settings{}, remoteprotocol.NewError("REMOTE_INPUT_INVALID", "Session limit must be a positive integer or off.")
		}
		value = jsontext.Value(strconv.FormatUint(*limit, 10))
	}
	return writeSetting(dataRoot, "sessionsPerDevice", value)
}

// SetOpen sets whether pair opens the browser.
func SetOpen(dataRoot string, open bool) (Settings, error) {
	return writeSetting(dataRoot, "open", jsontext.Value(strconv.FormatBool(open)))
}

// writeSetting replaces one member and keeps the others in order under the
// settings lock. Concurrent setters serialize; a crash mid-write leaves a
// malformed file, which turns Remote off. Only SetAccess may replace such a
// file: any other write would drop a person's off.
func writeSetting(dataRoot, key string, value jsontext.Value) (Settings, error) {
	return writeSettingObserved(dataRoot, key, value, nil)
}

func writeSettingObserved(dataRoot, key string, value jsontext.Value, observe func(string)) (Settings, error) {
	stage := func(name string) {
		if observe != nil {
			observe(name)
		}
	}
	dir, _, err := openRemoteDirectory(dataRoot, true)
	if err != nil {
		return Settings{}, err
	}
	defer dir.Close()
	lock, err := settingsLock(dir)
	if err != nil {
		return Settings{}, err
	}
	defer lock.Close()
	data, exists, err := readSettingsFile(dir)
	if err != nil {
		return Settings{}, err
	}
	members, ok := objectMembers(data)
	if !ok {
		if exists && key != enabledSetting {
			return Settings{}, damagedAccess()
		}
		members = nil
	}
	replaced := false
	for index := range members {
		if members[index].name == key {
			var old, next string
			if key == "remoteName" && json.Unmarshal(members[index].value, &old) == nil && json.Unmarshal(value, &next) == nil && old == next {
				return parseSettings(data), nil
			}
			members[index].value, replaced = value, true
		}
	}
	if !replaced {
		members = append(members, member{key, value})
	}
	var out bytes.Buffer
	encoder := jsontext.NewEncoder(&out)
	_ = encoder.WriteToken(jsontext.BeginObject)
	for _, entry := range members {
		if err := errors.Join(encoder.WriteToken(jsontext.String(entry.name)), encoder.WriteValue(entry.value)); err != nil {
			return Settings{}, remoteprotocol.StateUnavailable(err)
		}
	}
	_ = encoder.WriteToken(jsontext.EndObject)
	encoded := bytes.TrimSuffix(out.Bytes(), []byte("\n"))
	if len(encoded) > settingsLimit {
		return Settings{}, remoteprotocol.NewError("REMOTE_INPUT_INVALID", "Settings file is too large.")
	}
	stage("beforeTouch")
	file, err := openPrivateFile(dir, settingsLeaf, os.O_WRONLY|os.O_CREATE)
	if err != nil {
		return Settings{}, err
	}
	defer file.Close()
	if err := file.Truncate(0); err != nil {
		return Settings{}, err
	}
	stage("truncated")
	if _, err := file.Write(encoded); err != nil {
		return Settings{}, err
	}
	stage("written")
	if err := file.Sync(); err != nil {
		return Settings{}, err
	}
	stage("synced")
	return parseSettings(encoded), nil
}

// SetRemoteName distinguishes failures before a possible write from ambiguous completion.
func SetRemoteName(root, name string) (Settings, error) {
	if !remoteprotocol.ValidDeviceName(name) {
		return Settings{}, remoteprotocol.NewError("REMOTE_INPUT_INVALID", "Remote name must be 1–64 bytes, nonblank, and contain no control characters.")
	}
	value, err := json.Marshal(name)
	if err != nil {
		return Settings{}, err
	}
	touched := false
	s, err := writeSettingObserved(root, "remoteName", value, func(stage string) {
		if stage == "beforeTouch" {
			touched = true
		}
	})
	if err == nil {
		return s, nil
	}
	if touched {
		return Settings{}, remoteprotocol.NewError("REMOTE_SETTINGS_UNCONFIRMED", "The Remote name change may have started; read settings before deciding what to do next.")
	}
	return Settings{}, remoteprotocol.NewError("REMOTE_SETTINGS_UNAVAILABLE", "The Remote name was not changed because settings could not be opened.")
}
