package remotestore

import (
	"encoding/json/jsontext"
	"errors"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// Refusals of a door. Off and damaged are answers of the file itself.
// Unavailable is no answer: the settings were busy or could not be opened now.
const (
	AccessOff         = "REMOTE_OFF"
	AccessDamaged     = "REMOTE_SETTINGS_DAMAGED"
	AccessUnavailable = "REMOTE_SETTINGS_UNAVAILABLE"
)

// CheckAccess reports why no door may serve this data root, or nil. A missing
// file or key is on: off exists only when a person chose it.
func CheckAccess(dataRoot string) error {
	settings, err := ReadSettings(dataRoot)
	switch {
	case errors.Is(err, errSettingsDamaged) || settings.accessUnknown:
		return damagedAccess()
	case err != nil:
		return remoteprotocol.NewError(AccessUnavailable, "Remote could not read its settings now, so it cannot tell whether it is turned on. Nothing was changed; try again.")
	case settings.enabled != nil && !*settings.enabled:
		return remoteprotocol.NewError(AccessOff, "Remote is turned off. To turn it on, run tmt remote on in a terminal.")
	}
	return nil
}

func damagedAccess() error {
	return remoteprotocol.NewError(AccessDamaged, "Remote stays off because its settings.json cannot be read. To turn it on, run tmt remote on in a terminal; this replaces an unreadable file, and its other settings return to their defaults.")
}

// SetAccess records a person's choice. It is the only write that may replace
// an unreadable file.
func SetAccess(dataRoot string, on bool) error {
	_, err := writeSettingObserved(dataRoot, enabledSetting, jsontext.Value(strconv.FormatBool(on)), nil)
	return err
}
