//go:build darwin || linux

package usage

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const setupRecordLimit = 65_536
const setupEntryLimit = 64

type setupRecord struct {
	hooks     []hookConsent
	perLaunch []launchConsent
}

type hookConsent struct {
	driver, settings string
	usage            *bool
}

type launchConsent struct {
	driver string
	usage  bool
}

// SettingsAllowed checks the native setup opt-out after a driver verified
// an owned Stop. Missing records are empty; malformed records refuse.
func SettingsAllowed(root home.Root, driver, settings string) bool {
	record, ok := readSetupRecord(root)
	if !ok {
		return false
	}
	for _, hook := range record.hooks {
		if hook.driver == driver && hook.settings == settings && hook.usage != nil && !*hook.usage {
			return false
		}
	}
	return true
}

// PerLaunchAllowed requires an explicit native setup consent for the driver.
func PerLaunchAllowed(root home.Root, driver string) bool {
	record, ok := readSetupRecord(root)
	if !ok {
		return false
	}
	enabled := false
	for _, entry := range record.perLaunch {
		if entry.driver == driver {
			if !entry.usage {
				return false
			}
			enabled = true
		}
	}
	return enabled
}

func readSetupRecord(root home.Root) (setupRecord, bool) {
	var empty setupRecord
	dir, err := os.OpenRoot(root.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return empty, true
	}
	if err != nil {
		return empty, false
	}
	defer dir.Close()
	handle, err := dir.Open(".")
	if err != nil {
		return empty, false
	}
	defer handle.Close()
	file, err := sys.OpenEntryNoFollow(handle, "setup-record.json", os.O_RDONLY, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return empty, true
	}
	if err != nil {
		return empty, false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > setupRecordLimit {
		return empty, false
	}
	data, err := io.ReadAll(io.LimitReader(file, setupRecordLimit+1))
	if err != nil || len(data) > setupRecordLimit || !utf8.Valid(data) {
		return empty, false
	}
	return decodeSetupRecord(data)
}

func decodeSetupRecord(data []byte) (setupRecord, bool) {
	var result setupRecord
	var top map[string]jsontext.Value
	if jsonv2.Unmarshal(data, &top) != nil || len(top) < 2 || len(top) > 3 ||
		len(top) == 3 && top["perLaunch"] == nil || !bytes.Equal(bytes.TrimSpace(top["version"]), []byte("1")) {
		return result, false
	}
	hooks, ok := setupEntries(top["hooks"])
	if !ok {
		return result, false
	}
	for _, fields := range hooks {
		var hook hookConsent
		var launcher string
		if len(fields) < 3 || len(fields) > 4 || len(fields) == 4 && fields["usage"] == nil ||
			json.Unmarshal(fields["driver"], &hook.driver) != nil || bytes.Equal(bytes.TrimSpace(fields["driver"]), []byte("null")) ||
			json.Unmarshal(fields["settings"], &hook.settings) != nil || !filepath.IsAbs(hook.settings) ||
			json.Unmarshal(fields["launcher"], &launcher) != nil || !filepath.IsAbs(launcher) {
			return setupRecord{}, false
		}
		if raw, exists := fields["usage"]; exists {
			if json.Unmarshal(raw, &hook.usage) != nil || hook.usage == nil {
				return setupRecord{}, false
			}
		}
		result.hooks = append(result.hooks, hook)
	}
	if raw, exists := top["perLaunch"]; exists {
		rows, ok := setupEntries(raw)
		if !ok {
			return setupRecord{}, false
		}
		for _, fields := range rows {
			var name string
			var enabled *bool
			if len(fields) != 2 || json.Unmarshal(fields["driver"], &name) != nil || name == "" ||
				json.Unmarshal(fields["usage"], &enabled) != nil || enabled == nil {
				return setupRecord{}, false
			}
			result.perLaunch = append(result.perLaunch, launchConsent{name, *enabled})
		}
	}
	return result, true
}

func setupEntries(raw jsontext.Value) ([]map[string]jsontext.Value, bool) {
	var rows []map[string]jsontext.Value
	if jsonv2.Unmarshal(raw, &rows) != nil || rows == nil || len(rows) > setupEntryLimit {
		return nil, false
	}
	return rows, true
}
