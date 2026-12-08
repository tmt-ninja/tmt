package install

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// NativeHandoffVersion is the published-channel protocol for the current
// managed prefix. The legacy prefix and PR transfer use different versions.
const NativeHandoffVersion = 3
const NativeHandoffLimit = 16 << 10

const nativeLegacyHandoffVersion = 1

var ErrTrialInstallation = errors.New("The TMT trial build runs alongside native tmt and cannot replace it. Run upgrade with the installed native tmt executable directly.")

type nativeHandoffRequest struct {
	Protocol        uint32                `json:"protocol"`
	Archive         string                `json:"archive"`
	Manifest        string                `json:"manifest"`
	Prefix          string                `json:"prefix"`
	Target          string                `json:"target"`
	Version         string                `json:"version"`
	ArchiveSHA256   string                `json:"archive_sha256"`
	ManifestSHA256  string                `json:"manifest_sha256"`
	Channel         release.NativeChannel `json:"channel"`
	Pin             string                `json:"pin"`
	ExpectedCurrent string                `json:"expected_current"`
	ReleaseID       uint64                `json:"release_id"`
}

type NativeHandoffInstallation struct {
	Executable       string `json:"executable"`
	ActiveExecutable string `json:"active_executable"`
	Version          string `json:"version"`
	Changed          bool   `json:"changed"`
}

func decodeNativeHandoff(input []byte) (nativeHandoffRequest, error) {
	return decodePublishedNativeHandoff(input, NativeHandoffVersion)
}

func decodePublishedNativeHandoff(input []byte, protocol uint32) (nativeHandoffRequest, error) {
	if len(input) > NativeHandoffLimit {
		return nativeHandoffRequest{}, errors.New("Installer handoff exceeds its bound.")
	}
	var request nativeHandoffRequest
	if err := json.Unmarshal(input, &request, json.RejectUnknownMembers(true)); err != nil {
		return nativeHandoffRequest{}, err
	}
	if (protocol != NativeHandoffVersion && protocol != nativeLegacyHandoffVersion) ||
		request.Protocol != protocol || request.ReleaseID == 0 {
		return nativeHandoffRequest{}, errors.New("Unsupported native installer handoff.")
	}
	if protocol == nativeLegacyHandoffVersion {
		// Native's published transfer has twelve required, non-null fields.
		// Keep the existing protocol 3 decoder's behavior during this slice.
		var fields map[string]jsontext.Value
		if err := json.Unmarshal(input, &fields); err != nil {
			return nativeHandoffRequest{}, err
		}
		if len(fields) != 12 {
			return nativeHandoffRequest{}, errors.New("Missing legacy installer handoff field.")
		}
		for _, value := range fields {
			if value.Kind() == 'n' {
				return nativeHandoffRequest{}, errors.New("Null legacy installer handoff field.")
			}
		}
	}
	if !filepath.IsAbs(request.Archive) || !filepath.IsAbs(request.Manifest) || !filepath.IsAbs(request.Prefix) {
		return nativeHandoffRequest{}, errors.New("Installer handoff paths must be absolute.")
	}
	if request.Channel != release.NativeAlpha && request.Channel != release.NativeStable {
		return nativeHandoffRequest{}, errors.New("Invalid installer channel.")
	}
	if request.Pin != "preserve" && request.Pin != "pin" && request.Pin != "clear" {
		return nativeHandoffRequest{}, errors.New("Invalid installer pin action.")
	}
	if !core.ValidUUID(request.ExpectedCurrent) {
		return nativeHandoffRequest{}, errors.New("Invalid expected current release UUID.")
	}
	return request, nil
}

// NativePRHandoffLimit is the shared request and report bound for protocols 2 and 4.
const NativePRHandoffLimit = 64 << 10

const nativePRHandoffLimit = NativePRHandoffLimit

var errInvalidNativePRJSON = errors.New("Invalid or excessive PR metadata JSON.")

// nativePRHandoffEnvelope carries the framed transfer and raw provenance.
// Callers still need to decode the evidence and prove acquisition and schema.
type nativePRHandoffEnvelope struct {
	Protocol        uint32
	Transfer        nativeHandoffRequest
	ProvenanceKind  string
	Evidence        jsontext.Value
	ExplicitChannel bool
}

func decodeNativePRHandoffEnvelope(input []byte, protocol uint32) (nativePRHandoffEnvelope, error) {
	envelope, err := parseNativePRHandoffEnvelope(input, protocol)
	if err != nil {
		return nativePRHandoffEnvelope{}, err
	}
	if err := envelope.checkProtocol(protocol); err != nil {
		return nativePRHandoffEnvelope{}, err
	}
	return envelope, nil
}

func parseNativePRHandoffEnvelope(input []byte, protocol uint32) (nativePRHandoffEnvelope, error) {
	if len(input) > nativePRHandoffLimit {
		return nativePRHandoffEnvelope{}, errors.New("Installer handoff exceeds its bound.")
	}
	if protocol != 2 && protocol != 4 {
		return nativePRHandoffEnvelope{}, errors.New("Unsupported native installer handoff.")
	}

	top, err := scanNativePRJSON(input)
	if err != nil || top != '{' {
		return nativePRHandoffEnvelope{}, errInvalidNativePRJSON
	}
	var wire struct {
		Protocol   *uint32        `json:"protocol"`
		Transfer   jsontext.Value `json:"transfer"`
		Provenance struct {
			Kind     string         `json:"kind"`
			Evidence jsontext.Value `json:"evidence"`
		} `json:"provenance"`
		ExplicitChannel *bool `json:"explicit_channel"`
	}
	if err := json.Unmarshal(input, &wire, json.RejectUnknownMembers(true)); err != nil ||
		wire.Protocol == nil || wire.ExplicitChannel == nil || wire.Provenance.Evidence.Kind() != '{' ||
		wire.Provenance.Kind != "github-release" && wire.Provenance.Kind != "github-actions" {
		return nativePRHandoffEnvelope{}, errInvalidNativePRJSON
	}
	var transfer nativeHandoffRequest
	var fields map[string]jsontext.Value
	if err := json.Unmarshal(wire.Transfer, &fields); err != nil || len(fields) != 12 {
		return nativePRHandoffEnvelope{}, errInvalidNativePRJSON
	}
	for _, value := range fields {
		if value.Kind() == 'n' {
			return nativePRHandoffEnvelope{}, errInvalidNativePRJSON
		}
	}
	if err := json.Unmarshal(wire.Transfer, &transfer, json.RejectUnknownMembers(true)); err != nil {
		return nativePRHandoffEnvelope{}, errInvalidNativePRJSON
	}
	return nativePRHandoffEnvelope{
		Protocol: *wire.Protocol, Transfer: transfer, ProvenanceKind: wire.Provenance.Kind,
		Evidence: wire.Provenance.Evidence, ExplicitChannel: *wire.ExplicitChannel,
	}, nil
}

func (envelope nativePRHandoffEnvelope) checkProtocol(protocol uint32) error {
	if envelope.Protocol != protocol {
		return errors.New("Unsupported PR installer handoff.")
	}
	transferProtocol := uint32(NativeHandoffVersion)
	if protocol == 2 {
		transferProtocol = nativeLegacyHandoffVersion
	}
	if envelope.Transfer.Protocol != transferProtocol {
		return errors.New("Unsupported native installer handoff.")
	}
	return nil
}

// scanNativePRJSON follows native pr_json.rs. Typed decoders also unmarshal
// the whole document to enforce the one-value rule and their required fields.
func scanNativePRJSON(body []byte) (jsontext.Kind, error) {
	decoder := jsontext.NewDecoder(bytes.NewReader(body))
	top := decoder.PeekKind()
	for {
		depth := decoder.StackDepth()
		kind, count := decoder.StackIndex(depth)
		token, err := decoder.ReadToken()
		if errors.Is(err, io.EOF) {
			return top, nil
		}
		switch token.Kind() {
		case '}', ']':
			depth--
		}
		if err != nil || depth > 12 ||
			(kind == '{' && count%2 == 0 && token.Kind() == '"' && token.String() == "$serde_json::private::Number") {
			return top, errInvalidNativePRJSON
		}
	}
}

// legacyNativeHandoffRoot follows native legacy_target. An empty result
// selects the current layout. Merely observing a layout does not admit a
// receipt or confer publication authority.
func legacyNativeHandoffRoot(prefix string) (string, error) {
	lib := filepath.Join(prefix, "lib")
	if _, err := os.Lstat(filepath.Join(lib, "tmt", "current")); err == nil {
		return "", nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	former := filepath.Join(lib, "tmux-team")
	if _, err := os.Lstat(former); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	if err := requireNativeDirectories(prefix, lib, filepath.Join(prefix, "bin"), former, filepath.Join(former, "releases")); err != nil {
		return "", err
	}
	return former, nil
}

func (r nativeHandoffRequest) currentInstallation() (NativeInstallation, error) {
	requested := filepath.Clean(r.Prefix)
	if err := requireNativeDirectories(requested); err != nil {
		return NativeInstallation{}, err
	}
	prefix, err := filepath.EvalSymlinks(requested)
	if err != nil {
		return NativeInstallation{}, err
	}
	executable := filepath.Join(prefix, "bin", flavor.Binary)
	readInstallation := ReadNativeInstallation
	if flavor.NativeCompatible {
		readInstallation = InspectNativeInstallation
		current := filepath.Join(prefix, "lib", flavor.Binary, "current")
		if _, err := os.Lstat(current); errors.Is(err, fs.ErrNotExist) {
			current = filepath.Join(prefix, "lib", "tmux-team", "current")
		} else if err != nil {
			return NativeInstallation{}, err
		}
		executable = filepath.Join(current, flavor.Binary)
	}
	current, err := readInstallation(executable)
	if err != nil {
		return NativeInstallation{}, err
	}
	if current.receipt.Prefix != prefix {
		return NativeInstallation{}, errNativeReleaseChanged
	}
	if current.releaseID != r.ExpectedCurrent {
		return NativeInstallation{}, nativeExpectedReleaseChanged{}
	}
	return current, nil
}

func (r nativeHandoffRequest) selection(current release.NativeInstalledVersion) (release.NativeUpgradeSelection, error) {
	var exact string
	// The transferred same-version archive must still match the retained
	// receipt when preserving a pin. A normal pinned upgrade has no transfer.
	if r.Pin == "pin" || r.Pin == "preserve" && current.PinnedVersion == r.Version {
		exact = r.Version
	}
	selection, err := release.SelectNativeUpgrade(current, r.Channel, exact, r.Pin == "clear")
	if err != nil {
		return release.NativeUpgradeSelection{}, err
	}
	next, err := selection.Plan(current, r.Version)
	if err != nil {
		return release.NativeUpgradeSelection{}, err
	}
	if next.Version != r.Version {
		return release.NativeUpgradeSelection{}, errors.New("Installer handoff selected a release that no longer matches the candidate.")
	}
	return selection, nil
}

// InstallNativeHandoff uses the candidate's local byte proof, then sends the
// exact observed receipt to the same fenced publisher used by upgrade.
func InstallNativeHandoff(ctx context.Context, input []byte) (*NativeHandoffInstallation, error) {
	if flavor.Trial {
		return nil, ErrTrialInstallation
	}
	request, err := decodeNativeHandoff(input)
	if err != nil {
		return nil, err
	}
	candidate, err := request.verifyTransfer()
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	current, err := request.currentInstallation()
	if err != nil {
		return nil, err
	}
	selection, err := request.selection(current.State())
	if err != nil {
		return nil, err
	}
	result, err := activateNativeHandoff(ctx, current, selection, candidate)
	if result.ActiveExecutable == "" {
		return nil, err
	}
	return &NativeHandoffInstallation{
		Executable: current.Launcher(), ActiveExecutable: result.ActiveExecutable,
		Version: result.State.Version, Changed: result.Changed,
	}, err
}

func (r nativeHandoffRequest) verifyTransfer() (release.NativeCandidate, error) {
	return release.VerifyNativeTransfer(r.Archive, r.Manifest, release.NativeReleaseEvidence{
		Channel: r.Channel, Version: r.Version, ArchiveName: filepath.Base(r.Archive),
		ArchiveSHA256: r.ArchiveSHA256, ManifestSHA256: r.ManifestSHA256,
		ReleaseID: r.ReleaseID, Target: r.Target,
	})
}

func activateNativeHandoff(ctx context.Context, current NativeInstallation, selection release.NativeUpgradeSelection,
	candidate release.NativeCandidate) (NativeActivation, error) {
	evidence, files := candidate.VerifiedPayload()
	next, err := selection.Plan(current.State(), evidence.Version)
	if err != nil {
		return NativeActivation{}, err
	}
	if flavor.NativeCompatible && !current.RequiresLayoutMove() && !selection.SkippedPinned && next == current.State() && next.Version == evidence.Version {
		if evidence.Target != current.Target() || evidence.ArchiveName != current.receipt.Archive ||
			evidence.ArchiveSHA256 != current.receipt.ArchiveSHA256 || !equalNativePayload(current.receipt, files) {
			return NativeActivation{}, errors.New("Installed target or equal-version artifact integrity does not match.")
		}
		if err := repairNativeMoveLinks(ctx, current); err != nil {
			return NativeActivation{}, err
		}
		return NativeActivation{ActiveExecutable: current.Executable(), State: next}, nil
	}
	return activateNativeRelease(ctx, current, selection, evidence, files, nil)
}
