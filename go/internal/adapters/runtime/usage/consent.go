//go:build darwin || linux

package usage

import (
	"bytes"
	"cmp"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const setupRecordLimit = 65_536
const setupEntryLimit = 64

// SetupRecord is the bounded native setup consent and launcher evidence.
type SetupRecord struct {
	Hooks     []SetupHookConsent
	PerLaunch []SetupLaunchConsent
}

// SetupHookConsent records the launcher used to publish a settings entry.
// A nil Usage preserves the older lifecycle-only record.
type SetupHookConsent struct {
	Driver   string `json:"driver"`
	Settings string `json:"settings"`
	Launcher string `json:"launcher"`
	Usage    *bool  `json:"usage,omitempty"`
}

// For reports whether the entry is the driver's for that settings file.
// Native compares the two paths (setup/record.rs :56, :68, :220, :229,
// :286), so by their components and not as text.
func (h SetupHookConsent) For(driver, settings string) bool {
	return h.Driver == driver && core.ComparePaths(h.Settings, settings) == 0
}

// CompareSetupHooks is native's derived order of RecordedHooks
// (setup/record.rs :17-26): driver, the settings and launcher paths by
// components, then usage with none before false before true. Zero is
// native's equality of two entries.
func CompareSetupHooks(a, b SetupHookConsent) int {
	return cmp.Or(cmp.Compare(a.Driver, b.Driver), core.ComparePaths(a.Settings, b.Settings),
		core.ComparePaths(a.Launcher, b.Launcher), cmp.Compare(setupUsageOrder(a.Usage), setupUsageOrder(b.Usage)))
}

// CompareSetupLaunches is native's derived order of RecordedPerLaunch.
func CompareSetupLaunches(a, b SetupLaunchConsent) int {
	return cmp.Or(cmp.Compare(a.Driver, b.Driver), cmp.Compare(setupUsageOrder(&a.Usage), setupUsageOrder(&b.Usage)))
}

func setupUsageOrder(use *bool) int {
	if use == nil {
		return -1
	}
	if *use {
		return 1
	}
	return 0
}

// SetupLaunchConsent is the user choice for a per-launch driver.
type SetupLaunchConsent struct {
	Driver string `json:"driver"`
	Usage  bool   `json:"usage"`
}

// SettingsAllowed checks the native setup opt-out after a driver verified
// an owned Stop. Missing records are empty; malformed records refuse.
func SettingsAllowed(root home.Root, driver, settings string) bool {
	record, err := ReadSetupRecord(root)
	return settingsAllowed(record, err, driver, settings)
}

// SettingsAllowedWithOpen checks the same opt-out through the caller's
// bounded intake file opener. Only the setup record leaf is passed to it.
func SettingsAllowedWithOpen(root home.Root, driver, settings string, open func(string) (*os.File, error)) bool {
	path := filepath.Join(root.Dir, "setup-record.json")
	record, err := readSetupRecordFile(path, func() (*os.File, error) { return open(path) })
	return settingsAllowed(record, err, driver, settings)
}

func settingsAllowed(record SetupRecord, err error, driver, settings string) bool {
	if err != nil {
		return false
	}
	for _, hook := range record.Hooks {
		if hook.For(driver, settings) && hook.Usage != nil && !*hook.Usage {
			return false
		}
	}
	return true
}

// PerLaunchAllowed requires an explicit native setup consent for the driver.
func PerLaunchAllowed(root home.Root, driver string) bool {
	record, err := ReadSetupRecord(root)
	if err != nil {
		return false
	}
	enabled := false
	for _, entry := range record.PerLaunch {
		if entry.Driver == driver {
			if !entry.Usage {
				return false
			}
			enabled = true
		}
	}
	return enabled
}

// ReadSetupRecord reads the existing setup record without following the
// record leaf or provisioning its parent. Missing state is an empty record.
func ReadSetupRecord(root home.Root) (SetupRecord, error) {
	var empty SetupRecord
	dir, err := os.OpenRoot(root.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return empty, nil
	}
	if err != nil {
		return empty, err
	}
	defer dir.Close()
	handle, err := dir.Open(".")
	if err != nil {
		return empty, err
	}
	defer handle.Close()
	return ReadSetupRecordIn(handle)
}

// ReadSetupRecordIn reads from an already pinned setup-record directory.
func ReadSetupRecordIn(directory *os.File) (SetupRecord, error) {
	const name = "setup-record.json"
	path := filepath.Join(directory.Name(), name)
	return readSetupRecordFile(path, func() (*os.File, error) {
		return sys.OpenEntryNoFollow(directory, name, os.O_RDONLY, 0)
	})
}

func readSetupRecordFile(path string, open func() (*os.File, error)) (SetupRecord, error) {
	var empty SetupRecord
	invalid := fmt.Errorf("The setup record is invalid; it was preserved for inspection: %s", path)
	file, err := open()
	if errors.Is(err, fs.ErrNotExist) {
		return empty, nil
	}
	if err != nil {
		return empty, invalid
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > setupRecordLimit {
		return empty, invalid
	}
	data, err := io.ReadAll(io.LimitReader(file, setupRecordLimit+1))
	if err != nil || len(data) > setupRecordLimit || !utf8.Valid(data) {
		return empty, invalid
	}
	record, ok := decodeSetupRecord(data)
	if !ok {
		return empty, invalid
	}
	return record, nil
}

func decodeSetupRecord(data []byte) (SetupRecord, bool) {
	var result SetupRecord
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
		var hook SetupHookConsent
		if len(fields) < 3 || len(fields) > 4 || len(fields) == 4 && fields["usage"] == nil ||
			json.Unmarshal(fields["driver"], &hook.Driver) != nil || bytes.Equal(bytes.TrimSpace(fields["driver"]), []byte("null")) ||
			json.Unmarshal(fields["settings"], &hook.Settings) != nil || !filepath.IsAbs(hook.Settings) ||
			json.Unmarshal(fields["launcher"], &hook.Launcher) != nil || !filepath.IsAbs(hook.Launcher) {
			return SetupRecord{}, false
		}
		if raw, exists := fields["usage"]; exists {
			if json.Unmarshal(raw, &hook.Usage) != nil || hook.Usage == nil {
				return SetupRecord{}, false
			}
		}
		result.Hooks = append(result.Hooks, hook)
	}
	if raw, exists := top["perLaunch"]; exists {
		rows, ok := setupEntries(raw)
		if !ok {
			return SetupRecord{}, false
		}
		for _, fields := range rows {
			var name string
			var enabled *bool
			if len(fields) != 2 || json.Unmarshal(fields["driver"], &name) != nil || name == "" ||
				json.Unmarshal(fields["usage"], &enabled) != nil || enabled == nil {
				return SetupRecord{}, false
			}
			result.PerLaunch = append(result.PerLaunch, SetupLaunchConsent{Driver: name, Usage: *enabled})
		}
	}
	// Native sorts and deduplicates what it reads (read_document :175-176,
	// :206-207); the sort is stable and the first of equal entries stays.
	slices.SortStableFunc(result.Hooks, CompareSetupHooks)
	result.Hooks = slices.CompactFunc(result.Hooks, func(a, b SetupHookConsent) bool { return CompareSetupHooks(a, b) == 0 })
	slices.SortStableFunc(result.PerLaunch, CompareSetupLaunches)
	result.PerLaunch = slices.Compact(result.PerLaunch)
	return result, true
}

func setupEntries(raw jsontext.Value) ([]map[string]jsontext.Value, bool) {
	var rows []map[string]jsontext.Value
	if jsonv2.Unmarshal(raw, &rows) != nil || rows == nil || len(rows) > setupEntryLimit {
		return nil, false
	}
	return rows, true
}
