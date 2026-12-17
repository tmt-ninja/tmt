package release

import (
	"errors"
	"math"
)

var (
	errNativeUpgradeSelection = errors.New("Select a valid exact version or unpin, not both.")
	errNativeInstalledVersion = errors.New("Installed version, channel and pin disagree.")
	errNativeWrongChannel     = errors.New("The selected version does not belong to the selected channel.")
	errNativePinned           = errors.New("The installation is pinned; explicitly select a version or unpin it.")
	errNativeDowngrade        = errors.New("Native installation does not permit a version downgrade.")
	errNativeEqualPrecedence  = errors.New("Build metadata alone cannot select a different installed release.")
)

// Native SchemaError (tmt-core native_install/pr.rs :102-120): each value has
// its own NATIVE_SCHEMA_* code.
var (
	ErrNativeSchemaUnknown   = errors.New("Candidate, latest alpha and local application schemas must all be known.")
	ErrNativeSchemaAhead     = errors.New("The candidate schema is ahead of the latest alpha; explicit schema-ahead consent is required.")
	ErrNativeSchemaDowngrade = errors.New("The selected application schema is older than local data; wait for a compatible release.")
)

// NativeInstalledVersion is the version policy recorded in a managed receipt.
type NativeInstalledVersion struct {
	Version       string
	Channel       NativeChannel
	PinnedVersion string
}

func (s NativeInstalledVersion) Validate() error {
	version, ok := parseSemanticVersion(s.Version)
	if !ok || !s.Channel.Accepts(version) || (s.PinnedVersion != "" && s.PinnedVersion != s.Version) {
		return errNativeInstalledVersion
	}
	return nil
}

type NativeUpgradeSelection struct {
	Channel       NativeChannel
	Exact         string
	SkippedPinned bool
	unpin         bool
	explicit      bool
}

// Explicit reports whether the invocation named the channel (native
// PreparedUpgrade explicit_channel).
func (s NativeUpgradeSelection) Explicit() bool { return s.explicit }

// SelectNativeUpgrade checks explicit intent before release discovery.
func SelectNativeUpgrade(current NativeInstalledVersion, channel NativeChannel, exact string, unpin bool) (NativeUpgradeSelection, error) {
	if err := current.Validate(); err != nil {
		return NativeUpgradeSelection{}, err
	}
	explicit := channel != ""
	if !explicit {
		channel = current.Channel
	}
	if (unpin && exact != "") || !channel.valid() && !channel.IsPR() {
		return NativeUpgradeSelection{}, errNativeUpgradeSelection
	}
	selected := NativeUpgradeSelection{Channel: channel, Exact: exact, unpin: unpin, explicit: explicit}
	if current.PinnedVersion != "" && exact == "" && !unpin {
		if channel != current.Channel {
			return NativeUpgradeSelection{}, errNativePinned
		}
		selected.SkippedPinned = true
	}
	if exact != "" {
		// Native parses any SemVer here; the index's canonical grammar is
		// discovery's check (release.rs selected_record :216).
		if _, ok := parseSemanticVersion(exact); !ok {
			return NativeUpgradeSelection{}, errNativeUpgradeSelection
		}
		if _, err := selected.Plan(current, exact); err != nil {
			return NativeUpgradeSelection{}, err
		}
	}
	return selected, nil
}

// Pin is native PinAction: an exact version pins the candidate, unpin clears
// the pin and any other selection preserves it.
func (s NativeUpgradeSelection) Pin() string {
	switch {
	case s.Exact != "":
		return "pin"
	case s.unpin:
		return "clear"
	}
	return "preserve"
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
	previous, _ := parseSemanticVersion(current.Version)
	next, ok := parseSemanticVersion(candidate)
	if !ok {
		return NativeInstalledVersion{}, invalidNativeVersion
	}
	if !s.Channel.Accepts(next) {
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
	// A PR installation may return to a published channel at a lower
	// version (native plan_numeric_version :322-333).
	if current.Channel.IsPR() && !s.Channel.IsPR() {
		return NativeInstalledVersion{Version: candidate, Channel: s.Channel, PinnedVersion: pin}, nil
	}
	switch previous.Precedence(next) {
	case 1:
		// Only a published channel's pointer can lag (native upgrade.rs :459-468).
		if s.Channel == current.Channel && s.Exact == "" && !s.unpin && !s.Channel.IsPR() {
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

func parseSemanticVersion(value string) (SemanticVersion, bool) {
	version, err := ParseSemanticVersion(value)
	return version, err == nil
}

// NativeDatabaseSchema carries a database domain and its observed version.
// A nil version means the version is unknown, while zero is valid evidence.
type NativeDatabaseSchema struct {
	Domain  string
	Version *uint32
}

// NativeSchemaAdmission records the exact schema evidence and explicit consent.
type NativeSchemaAdmission struct {
	Candidate   uint32
	LatestAlpha uint32
	Local       uint32
	OptedIn     bool
}

func (a NativeSchemaAdmission) AheadOfAlpha() bool {
	return a.Candidate > a.LatestAlpha
}

// AdmitNativeCLISchemas applies the native PR schema rule to supplied evidence.
// The caller owns the provenance and freshness of each observation.
func AdmitNativeCLISchemas(candidate, latestAlpha, local []NativeDatabaseSchema, optedIn bool) (NativeSchemaAdmission, error) {
	candidateVersion, candidateOK := nativeCoreSchemaVersion(candidate)
	alphaVersion, alphaOK := nativeCoreSchemaVersion(latestAlpha)
	localVersion, localOK := nativeCoreSchemaVersion(local)
	if !candidateOK || !alphaOK || !localOK {
		return NativeSchemaAdmission{}, ErrNativeSchemaUnknown
	}
	if candidateVersion < localVersion {
		return NativeSchemaAdmission{}, ErrNativeSchemaDowngrade
	}
	admitted := NativeSchemaAdmission{
		Candidate:   candidateVersion,
		LatestAlpha: alphaVersion,
		Local:       localVersion,
		OptedIn:     optedIn,
	}
	if admitted.AheadOfAlpha() && !optedIn {
		return NativeSchemaAdmission{}, ErrNativeSchemaAhead
	}
	return admitted, nil
}

func nativeCoreSchemaVersion(evidence []NativeDatabaseSchema) (uint32, bool) {
	if len(evidence) != 1 || evidence[0].Domain != "tmt-core-db" || evidence[0].Version == nil ||
		*evidence[0].Version > math.MaxInt32 {
		return 0, false
	}
	return *evidence[0].Version, true
}
