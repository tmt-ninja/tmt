package release

import (
	"cmp"
	"errors"
	"strings"
)

var (
	errNativeUpgradeSelection = errors.New("Select a valid exact version or unpin, not both.")
	errNativeInstalledVersion = errors.New("Installed version, channel and pin disagree.")
	errNativeWrongChannel     = errors.New("The selected version does not belong to the selected channel.")
	errNativePinned           = errors.New("The installation is pinned; explicitly select a version or unpin it.")
	errNativeDowngrade        = errors.New("Native installation does not permit a version downgrade.")
	errNativeEqualPrecedence  = errors.New("Build metadata alone cannot select a different installed release.")
)

// NativeInstalledVersion is the version policy recorded in a managed receipt.
type NativeInstalledVersion struct {
	Version       string
	Channel       NativeChannel
	PinnedVersion string
}

func (s NativeInstalledVersion) Validate() error {
	version, err := parseNativeUpgradeVersion(s.Version)
	if err != nil || version.channel() != s.Channel || (s.PinnedVersion != "" && s.PinnedVersion != s.Version) {
		return errNativeInstalledVersion
	}
	return nil
}

type NativeUpgradeSelection struct {
	Channel       NativeChannel
	Exact         string
	SkippedPinned bool
	unpin         bool
}

// SelectNativeUpgrade checks explicit intent before release discovery.
func SelectNativeUpgrade(current NativeInstalledVersion, channel NativeChannel, exact string, unpin bool) (NativeUpgradeSelection, error) {
	if err := current.Validate(); err != nil {
		return NativeUpgradeSelection{}, err
	}
	if channel == "" {
		channel = current.Channel
	}
	if (unpin && exact != "") || !channel.valid() {
		return NativeUpgradeSelection{}, errNativeUpgradeSelection
	}
	selected := NativeUpgradeSelection{Channel: channel, Exact: exact, unpin: unpin}
	if current.PinnedVersion != "" && exact == "" && !unpin {
		if channel != current.Channel {
			return NativeUpgradeSelection{}, errNativePinned
		}
		selected.SkippedPinned = true
	}
	if exact != "" {
		if _, err := parseNativeUpgradeVersion(exact); err != nil {
			return NativeUpgradeSelection{}, errNativeUpgradeSelection
		}
		if _, err := selected.Plan(current, exact); err != nil {
			return NativeUpgradeSelection{}, err
		}
	}
	return selected, nil
}

// Plan resolves the candidate state. For an implicit same-channel latest
// query, a lagging index leaves the current receipt in place.
func (s NativeUpgradeSelection) Plan(current NativeInstalledVersion, candidate string) (NativeInstalledVersion, error) {
	if err := current.Validate(); err != nil {
		return NativeInstalledVersion{}, err
	}
	if s.SkippedPinned {
		return current, nil
	}
	previous, _ := parseNativeUpgradeVersion(current.Version)
	next, err := parseNativeUpgradeVersion(candidate)
	if err != nil {
		return NativeInstalledVersion{}, err
	}
	if next.channel() != s.Channel {
		return NativeInstalledVersion{}, errNativeWrongChannel
	}
	pin := current.PinnedVersion
	switch {
	case s.Exact != "":
		if s.Exact != candidate {
			return NativeInstalledVersion{}, errNativeUpgradeSelection
		}
		pin = candidate
	case s.unpin:
		pin = ""
	case pin != "" && pin != candidate:
		return NativeInstalledVersion{}, errNativePinned
	}
	switch previous.compare(next) {
	case 1:
		if s.Channel == current.Channel && s.Exact == "" && !s.unpin {
			return current, nil
		}
		return NativeInstalledVersion{}, errNativeDowngrade
	case 0:
		if candidate != current.Version {
			return NativeInstalledVersion{}, errNativeEqualPrecedence
		}
	}
	return NativeInstalledVersion{Version: candidate, Channel: s.Channel, PinnedVersion: pin}, nil
}

func parseNativeUpgradeVersion(value string) (nativeVersion, error) {
	base, metadata, found := strings.Cut(value, "+")
	if found {
		for identifier := range strings.SplitSeq(metadata, ".") {
			if identifier == "" || strings.ContainsFunc(identifier, func(r rune) bool {
				return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '-')
			}) {
				return nativeVersion{}, errNativeUpgradeSelection
			}
		}
	}
	return parseNativeVersion(base)
}

func (v nativeVersion) compare(other nativeVersion) int {
	for i, part := range v.components {
		if result := cmp.Compare(part, other.components[i]); result != 0 {
			return result
		}
	}
	switch {
	case v.alpha == nil && other.alpha == nil:
		return 0
	case v.alpha == nil:
		return 1
	case other.alpha == nil:
		return -1
	default:
		return cmp.Compare(*v.alpha, *other.alpha)
	}
}
