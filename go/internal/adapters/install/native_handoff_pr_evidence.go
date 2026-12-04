package install

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
)

// These are the handoff evidence shapes in native_install/{receipt,pr_receipt,pr_catalog}.rs.
type nativePRReleaseEvidence struct {
	ReleaseID      uint64 `json:"release_id"`
	ManifestSHA256 string `json:"manifest_sha256"`
}

type nativePRActionsEvidence struct {
	Repository        string              `json:"repository"`
	RepositoryID      uint64              `json:"repository_id"`
	PR                uint32              `json:"pr"`
	HeadSHA           string              `json:"head_sha"`
	Producer          nativePRProducer    `json:"producer"`
	Eligibility       nativePREligibility `json:"eligibility"`
	CatalogArtifactID uint64              `json:"catalog_artifact_id"`
	CatalogZipSHA256  string              `json:"catalog_zip_sha256"`
	CatalogSHA256     string              `json:"catalog_sha256"`
	Candidate         nativePRCandidate   `json:"candidate"`
	Admission         nativePRAdmission   `json:"admission"`
}

type nativePRProducer struct {
	WorkflowID     uint64 `json:"workflow_id"`
	WorkflowPath   string `json:"workflow_path"`
	WorkflowSHA256 string `json:"workflow_sha256"`
	ToolingSHA     string `json:"tooling_sha"`
	RunID          uint64 `json:"run_id"`
	RunAttempt     uint32 `json:"run_attempt"`
}

type nativePREligibility struct {
	Label          string `json:"label"`
	LabelID        uint64 `json:"label_id"`
	EnabledEventID uint64 `json:"enabled_event_id"`
	EnabledAtMS    uint64 `json:"enabled_at_ms"`
}

type nativePRCandidate struct {
	Product           string                    `json:"product"`
	Target            string                    `json:"target"`
	Version           string                    `json:"version"`
	ApplicationSchema nativePRApplicationSchema `json:"application_schema"`
	PayloadArtifact   nativePRPayloadArtifact   `json:"payload_artifact"`
	DistManifest      nativePRArchiveMember     `json:"dist_manifest"`
	Archive           nativePRArchiveMember     `json:"archive"`
	Verification      nativePRVerification      `json:"verification"`
}

type nativePRApplicationSchema struct {
	SchemaVersion uint32                   `json:"schema_version"`
	Product       string                   `json:"product"`
	SourceSHA     string                   `json:"source_sha"`
	Databases     []nativePRDatabaseSchema `json:"databases"`
	SourceFiles   []nativePRSourceFile     `json:"source_files"`
}

type nativePRDatabaseSchema struct {
	Domain  string `json:"domain"`
	Version uint32 `json:"version"`
}

type nativePRSourceFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

type nativePRPayloadArtifact struct {
	ID        uint64 `json:"id"`
	Name      string `json:"name"`
	ZipSHA256 string `json:"zip_sha256"`
	ZipBytes  uint64 `json:"zip_bytes"`
}

type nativePRArchiveMember struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Bytes  uint64 `json:"bytes"`
}

type nativePRVerification struct {
	PrepareRunID      uint64 `json:"prepare_run_id"`
	PrepareRunAttempt uint32 `json:"prepare_run_attempt"`
	PrepareToolingSHA string `json:"prepare_tooling_sha"`
	SourceSHA         string `json:"source_sha"`
	Complete          bool   `json:"complete"`
}

type nativePRAdmission struct {
	ObservedAtMS           uint64                   `json:"observed_at_ms"`
	PublishedAtMS          uint64                   `json:"published_at_ms"`
	ExpiresAtMS            uint64                   `json:"expires_at_ms"`
	PullSHA256             string                   `json:"pull_sha256"`
	TimelineSHA256         string                   `json:"timeline_sha256"`
	InitialPullSHA256      string                   `json:"initial_pull_sha256"`
	InitialTimelineSHA256  string                   `json:"initial_timeline_sha256"`
	CatalogInventorySHA256 string                   `json:"catalog_inventory_sha256"`
	ProducerRunSHA256      string                   `json:"producer_run_sha256"`
	CatalogMetadataSHA256  string                   `json:"catalog_metadata_sha256"`
	PayloadMetadataSHA256  string                   `json:"payload_metadata_sha256"`
	LatestAlpha            nativePRAlphaEvidence    `json:"latest_alpha"`
	LocalSchemas           []nativePRDatabaseSchema `json:"local_schemas"`
	SchemaAheadOptIn       bool                     `json:"schema_ahead_opt_in"`
}

type nativePRAlphaEvidence struct {
	ReleaseID         uint64                    `json:"release_id"`
	Version           string                    `json:"version"`
	ManifestSHA256    string                    `json:"manifest_sha256"`
	ApplicationSchema nativePRApplicationSchema `json:"application_schema"`
}

// nativePRHandoffEvidence binds typed evidence to transfer coordinates.
// Further validation must prove its provenance, manifest and schema.
type nativePRHandoffEvidence struct {
	Protocol        uint32
	Transfer        nativeHandoffRequest
	Release         *nativePRReleaseEvidence
	Actions         *nativePRActionsEvidence
	ExplicitChannel bool
}

func decodeNativePRHandoffEvidence(input []byte, protocol uint32) (nativePRHandoffEvidence, error) {
	envelope, err := parseNativePRHandoffEnvelope(input, protocol)
	if err != nil {
		return nativePRHandoffEvidence{}, err
	}
	transfer := envelope.Transfer
	evidence := nativePRHandoffEvidence{Protocol: protocol, ExplicitChannel: envelope.ExplicitChannel}
	switch envelope.ProvenanceKind {
	case "github-release":
		var source nativePRReleaseEvidence
		if !decodeRequiredNativePREvidence(envelope.Evidence, &source) {
			return nativePRHandoffEvidence{}, errInvalidNativePRJSON
		}
		evidence.Release = &source
	case "github-actions":
		var source nativePRActionsEvidence
		if !decodeRequiredNativePREvidence(envelope.Evidence, &source) {
			return nativePRHandoffEvidence{}, errInvalidNativePRJSON
		}
		evidence.Actions = &source
	}
	if err := envelope.checkProtocol(protocol); err != nil {
		return nativePRHandoffEvidence{}, err
	}
	if !evidence.matchesTransfer(transfer) {
		return nativePRHandoffEvidence{}, errors.New("Unsupported native installer handoff.")
	}
	if !filepath.IsAbs(transfer.Archive) || !filepath.IsAbs(transfer.Manifest) || !filepath.IsAbs(transfer.Prefix) {
		return nativePRHandoffEvidence{}, errors.New("Installer handoff paths must be absolute.")
	}
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		return nativePRHandoffEvidence{}, errors.New("Unsupported native installer target.")
	}
	if transfer.Target != target {
		return nativePRHandoffEvidence{}, errors.New("Installer handoff target mismatch.")
	}
	channel, ok := parseNativePRHandoffChannel(string(transfer.Channel))
	if !ok {
		return nativePRHandoffEvidence{}, errors.New("Invalid installer channel.")
	}
	if transfer.Pin != "preserve" && transfer.Pin != "pin" && transfer.Pin != "clear" {
		return nativePRHandoffEvidence{}, errors.New("Invalid installer pin action.")
	}
	transfer.Channel = channel
	evidence.Transfer = transfer
	return evidence, nil
}

func (e nativePRHandoffEvidence) matchesTransfer(transfer nativeHandoffRequest) bool {
	if e.Release != nil {
		return e.Release.ManifestSHA256 == transfer.ManifestSHA256 &&
			e.Release.ReleaseID > 0 && e.Release.ReleaseID == transfer.ReleaseID
	}
	return e.Actions != nil && e.Actions.Candidate.DistManifest.SHA256 == transfer.ManifestSHA256 &&
		transfer.ReleaseID == 0
}

// Native's evidence fields are all required and non-null. Comparing the
// normalized typed encoding to the input catches fields Go would otherwise
// silently deserialize as zero. Leave integer tokens at full precision.
func decodeRequiredNativePREvidence(input jsontext.Value, evidence any) bool {
	if json.Unmarshal(input, evidence, json.RejectUnknownMembers(true)) != nil {
		return false
	}
	encoded, err := json.Marshal(evidence, json.FormatNilSliceAsNull(false))
	if err != nil {
		return false
	}
	received := input.Clone()
	normalized := jsontext.Value(encoded)
	keepIntegers := jsontext.CanonicalizeRawInts(false)
	return received.Canonicalize(keepIntegers) == nil && normalized.Canonicalize(keepIntegers) == nil &&
		bytes.Equal(received, normalized)
}

func parseNativePRHandoffChannel(value string) (release.NativeChannel, bool) {
	switch channel := release.NativeChannel(strings.ToLower(value)); channel {
	case release.NativeStable, release.NativeAlpha:
		return channel, true
	}
	number, found := strings.CutPrefix(value, "pr")
	parsed, err := strconv.ParseUint(number, 10, 31)
	return release.NativeChannel(value), found && err == nil && parsed > 0 && strconv.FormatUint(parsed, 10) == number
}
