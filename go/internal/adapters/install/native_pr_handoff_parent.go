package install

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const nativeMovedPRHandoffVersion = 4

type nativePRParentProvenance struct {
	Kind     string         `json:"kind"`
	Evidence jsontext.Value `json:"evidence"`
}

type nativePRParentRequest struct {
	Protocol        uint32                   `json:"protocol"`
	Transfer        nativeHandoffRequest     `json:"transfer"`
	Provenance      nativePRParentProvenance `json:"provenance"`
	ExplicitChannel bool                     `json:"explicit_channel"`
}

// encodeNativePRParentTransfer frames the already-verified bytes for the
// current-layout protocol. The paths are supplied by the future staging owner.
func encodeNativePRParentTransfer(evidence nativePRHandoffEvidence, payload nativePRPayload) ([]byte, error) {
	transfer := evidence.Transfer
	transfer.Protocol = NativeHandoffVersion
	if len(payload.archive) == 0 || len(payload.manifest) == 0 ||
		nativePRDigest(payload.archive) != transfer.ArchiveSHA256 || nativePRDigest(payload.manifest) != transfer.ManifestSHA256 {
		return nil, errors.New("Candidate does not match the verified release metadata.")
	}
	if !core.ValidUUID(transfer.ExpectedCurrent) {
		return nil, errors.New("Invalid expected current release UUID.")
	}
	if (evidence.Actions == nil) == (evidence.Release == nil) || !evidence.matchesTransfer(transfer) {
		return nil, errors.New("Unsupported native installer handoff.")
	}
	provenance := nativePRParentProvenance{Kind: "github-release"}
	var encoded []byte
	var err error
	if evidence.Actions != nil {
		if err := evidence.Actions.validateHistorical(transfer); err != nil {
			return nil, err
		}
		if err := evidence.Actions.verifyDownloadedManifest(payload.manifest); err != nil {
			return nil, err
		}
		provenance.Kind = "github-actions"
		encoded, err = json.Marshal(evidence.Actions)
	} else {
		encoded, err = json.Marshal(evidence.Release)
	}
	if err != nil {
		return nil, err
	}
	provenance.Evidence = encoded
	body, err := json.Marshal(nativePRParentRequest{
		Protocol: nativeMovedPRHandoffVersion, Transfer: transfer, Provenance: provenance, ExplicitChannel: evidence.ExplicitChannel,
	})
	if err != nil {
		return nil, err
	}
	if len(body) > nativePRHandoffLimit {
		return nil, errors.New("Installer handoff exceeds its bound.")
	}
	// Share channel, target and path cross-binds with candidate admission.
	if _, err := decodeNativePRHandoffEvidence(body, nativeMovedPRHandoffVersion); err != nil {
		return nil, err
	}
	return body, nil
}

func decodeNativePRParentActivation(out ports.Bounded, current NativeInstallation, next release.NativeInstalledVersion) (NativeActivation, error) {
	if out.Truncated || out.ExitCode != 0 && out.ExitCode != 1 || len(out.Stdout) > nativePRHandoffLimit {
		return NativeActivation{}, errNativeHandoffReport
	}
	if _, err := scanNativePRJSON(out.Stdout); err != nil {
		return NativeActivation{}, errNativeHandoffReport
	}
	return decodeNativeHandoffActivationProtocol(out, current, next, nativeMovedPRHandoffVersion)
}
