package install

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
)

type nativePRIdentity struct {
	number uint32
	head   string
	run    uint64
}

func (e *nativePRActionsEvidence) identity() *nativePRIdentity {
	if e == nil {
		return nil
	}
	return &nativePRIdentity{number: e.PR, head: e.HeadSHA, run: e.Producer.RunID}
}

func prNumber(channel release.NativeChannel) uint32 {
	parsed, ok := parseNativePRHandoffChannel(string(channel))
	if !ok || parsed == release.NativeStable || parsed == release.NativeAlpha {
		return 0
	}
	number, _ := strconv.ParseUint(string(parsed)[2:], 10, 31)
	return uint32(number)
}

func matchNativePRIdentity(channel release.NativeChannel, id *nativePRIdentity) bool {
	number := prNumber(channel)
	if id == nil {
		return number == 0
	}
	return number != 0 && id.number == number && lowerHexNativePR(id.head, 40) && id.run != 0
}

func admitNativePRVersion(text string, channel release.NativeChannel) (extensionVersion, bool) {
	if prNumber(channel) != 0 {
		return parseExtensionVersion(text)
	}
	if admitExtensionChannel(text, channel) != nil {
		return extensionVersion{}, false
	}
	return parseExtensionVersion(text)
}

// planNativePRVersion mirrors plan_candidate_version for an acquired candidate.
// The published discovery selector still owns implicit lagging-index behavior.
func planNativePRVersion(current *release.NativeInstalledVersion, candidate string, channel release.NativeChannel,
	pin string, before, after *nativePRIdentity, explicit bool,
) (release.NativeInstalledVersion, error) {
	if !matchNativePRIdentity(channel, after) || current == nil && before != nil ||
		current != nil && !matchNativePRIdentity(current.Channel, before) {
		return release.NativeInstalledVersion{}, errors.New("PR channel policy requires matching PR, head and run evidence.")
	}
	if !explicit && (current == nil && after != nil ||
		current != nil && current.Channel != channel && (before != nil || after != nil)) {
		return release.NativeInstalledVersion{}, errors.New("Explicitly select a different channel to switch a PR installation.")
	}
	var previous extensionVersion
	if current != nil {
		var valid bool
		previous, valid = admitNativePRVersion(current.Version, current.Channel)
		if !valid || current.PinnedVersion != "" && current.PinnedVersion != current.Version {
			return release.NativeInstalledVersion{}, errors.New("Installed version, channel and pin disagree.")
		}
	}
	version, valid := admitNativePRVersion(candidate, channel)
	if !valid {
		return release.NativeInstalledVersion{}, errors.New("The selected version does not belong to the selected channel.")
	}
	if current != nil && current.Channel == channel && before != nil {
		switch {
		case *before != *after && after.run <= before.run:
			return release.NativeInstalledVersion{}, errors.New("The PR candidate must be newer than the installed run.")
		case *before != *after && version.compareMinimum(previous) == 0:
			return release.NativeInstalledVersion{}, errors.New("A different PR candidate at the same archived version requires an explicitly selected different channel.")
		case *before == *after && candidate != current.Version:
			return release.NativeInstalledVersion{}, errors.New("Select a valid exact version or unpin, not both.")
		}
	}
	next := release.NativeInstalledVersion{Version: candidate, Channel: channel}
	switch pin {
	case "pin":
		next.PinnedVersion = candidate
	case "preserve":
		if current != nil {
			next.PinnedVersion = current.PinnedVersion
		}
	case "clear":
	default:
		return release.NativeInstalledVersion{}, errors.New("Invalid installer pin action.")
	}
	if next.PinnedVersion != "" && next.PinnedVersion != candidate {
		return release.NativeInstalledVersion{}, errors.New("The installation is pinned; explicitly select a version or unpin it.")
	}
	if current != nil && !(before != nil && after == nil) {
		switch order := version.compareMinimum(previous); {
		case order < 0:
			return release.NativeInstalledVersion{}, errors.New("Native installation does not permit a version downgrade.")
		case order == 0 && candidate != current.Version:
			return release.NativeInstalledVersion{}, errors.New("Build metadata alone cannot select a different installed release.")
		}
	}
	return next, nil
}

type nativePRReceiptSource struct {
	Kind       string         `json:"kind"`
	Repository string         `json:"repository"`
	Evidence   jsontext.Value `json:"evidence"`
}

func encodeNativePRReceiptSource(evidence nativePRActionsEvidence) ([]byte, error) {
	body, err := json.Marshal(evidence)
	if err != nil {
		return nil, err
	}
	return json.Marshal(nativePRReceiptSource{Kind: "github-actions", Repository: "tmt-ninja/tmt", Evidence: body})
}

func (r nativeInstallReceipt) prEvidence() (*nativePRActionsEvidence, error) {
	if prNumber(r.Channel) == 0 && !nativePRAPITextIs(nativePRAPIField(r.Source, "kind"), "github-actions") {
		return nil, nil
	}
	var source nativePRReceiptSource
	var evidence nativePRActionsEvidence
	if json.Unmarshal(r.Source, &source, json.RejectUnknownMembers(true)) != nil || source.Kind != "github-actions" ||
		(source.Repository != "tmt-ninja/tmt" && source.Repository != "pj-tmt/tmt") ||
		!decodeRequiredNativePREvidence(source.Evidence, &evidence) {
		return nil, errors.New("Invalid native PR provenance.")
	}
	if err := evidence.validateHistorical(nativeHandoffRequest{
		Channel: r.Channel, Version: r.Version, Target: r.Target, Archive: r.Archive, ArchiveSHA256: r.ArchiveSHA256,
	}); err != nil {
		return nil, err
	}
	return &evidence, nil
}
