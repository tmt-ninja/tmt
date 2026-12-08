package release

import (
	"cmp"
	"errors"
	"math"
	"slices"
	"strconv"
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
	version, ok := parseSemanticVersion(s.Version)
	if !ok || !s.Channel.accepts(version) || (s.PinnedVersion != "" && s.PinnedVersion != s.Version) {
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
	if !s.Channel.accepts(next) {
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
	switch previous.precedence(next) {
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

// semanticVersion is a SemVer 2.0.0 version as the semver crate parses it,
// which native's selection and installed state use (tmt-core
// native_install.rs). The release index has its own, narrower grammar
// (parseNativeVersion).
type semanticVersion struct {
	numbers [3]uint64
	pre     []string
}

func parseSemanticVersion(value string) (semanticVersion, bool) {
	var version semanticVersion
	value, build, hasBuild := strings.Cut(value, "+")
	if hasBuild && !semanticIdentifiers(build, false) {
		return version, false
	}
	value, pre, hasPre := strings.Cut(value, "-")
	if hasPre {
		if !semanticIdentifiers(pre, true) {
			return version, false
		}
		version.pre = strings.Split(pre, ".")
	}
	parts := strings.Split(value, ".")
	if len(parts) != len(version.numbers) {
		return version, false
	}
	for i, part := range parts {
		number, err := strconv.ParseUint(part, 10, 64)
		if err != nil || !semanticDigits(part) || len(part) > 1 && part[0] == '0' {
			return version, false
		}
		version.numbers[i] = number
	}
	return version, true
}

func semanticDigits(text string) bool {
	return text != "" && !strings.ContainsFunc(text, func(r rune) bool { return r < '0' || r > '9' })
}

// semanticIdentifiers checks dot-separated identifiers of letters, digits
// and hyphens; a numeric pre-release identifier has no leading zero.
func semanticIdentifiers(text string, prerelease bool) bool {
	for identifier := range strings.SplitSeq(text, ".") {
		if identifier == "" || strings.ContainsFunc(identifier, func(r rune) bool {
			return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '-')
		}) || prerelease && len(identifier) > 1 && identifier[0] == '0' && semanticDigits(identifier) {
			return false
		}
	}
	return true
}

// accepts is native Channel::accepts (:72-80).
func (c NativeChannel) accepts(version semanticVersion) bool {
	if c == NativeStable {
		return len(version.pre) == 0
	}
	return c == NativeAlpha && len(version.pre) != 0 && version.pre[0] == "alpha"
}

// precedence is SemVer precedence (the semver crate's cmp_precedence): build
// metadata does not take part.
func (v semanticVersion) precedence(other semanticVersion) int {
	if result := slices.Compare(v.numbers[:], other.numbers[:]); result != 0 {
		return result
	}
	// A version without a pre-release is later than one with.
	switch {
	case len(v.pre) == 0 && len(other.pre) == 0:
		return 0
	case len(v.pre) == 0:
		return 1
	case len(other.pre) == 0:
		return -1
	}
	for i := 0; i < len(v.pre) && i < len(other.pre); i++ {
		left, right := v.pre[i], other.pre[i]
		leftNumeric, rightNumeric := semanticDigits(left), semanticDigits(right)
		var result int
		switch {
		case leftNumeric && rightNumeric:
			if result = cmp.Compare(len(left), len(right)); result == 0 {
				result = cmp.Compare(left, right)
			}
		case leftNumeric != rightNumeric:
			result = 1
			if leftNumeric {
				result = -1
			}
		default:
			result = cmp.Compare(left, right)
		}
		if result != 0 {
			return result
		}
	}
	return cmp.Compare(len(v.pre), len(other.pre))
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
		return NativeSchemaAdmission{}, errors.New("Candidate, latest alpha and local application schemas must all be known.")
	}
	if candidateVersion < localVersion {
		return NativeSchemaAdmission{}, errors.New("The selected application schema is older than local data; wait for a compatible release.")
	}
	admitted := NativeSchemaAdmission{
		Candidate:   candidateVersion,
		LatestAlpha: alphaVersion,
		Local:       localVersion,
		OptedIn:     optedIn,
	}
	if admitted.AheadOfAlpha() && !optedIn {
		return NativeSchemaAdmission{}, errors.New("The candidate schema is ahead of the latest alpha; explicit schema-ahead consent is required.")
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
