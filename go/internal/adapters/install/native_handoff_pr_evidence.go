package install

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/home"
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
		return nativePRHandoffEvidence{}, errors.New(release.UnsupportedPlatformMessage(runtime.GOOS, runtime.GOARCH))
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

// nativePRLocalTransfer carries content verified against the handoff and
// the supplied compiled schema. It confers no authority to publish.
type nativePRLocalTransfer struct {
	evidence nativePRHandoffEvidence
	artifact localCLIArchive
	schema   nativePRApplicationSchema
}

func verifyNativePRLocalTransfer(input []byte, protocol uint32,
	compiled func(string) (nativePRApplicationSchema, error),
) (nativePRLocalTransfer, error) {
	evidence, err := decodeNativePRHandoffEvidence(input, protocol)
	if err != nil {
		return nativePRLocalTransfer{}, err
	}
	transfer := evidence.Transfer
	manifest, archive, err := release.ReadNativePRTransfer(transfer.Manifest, transfer.Archive, transfer.ManifestSHA256)
	if err != nil {
		return nativePRLocalTransfer{}, err
	}
	name := filepath.Base(transfer.Archive)
	if !validExtensionArchiveName(name) {
		return nativePRLocalTransfer{}, errors.New("Invalid native archive filename.")
	}
	version, digest, _, err := localNativeArchiveMetadata(manifest, "tmt-cli", name, transfer.Target)
	if err != nil {
		return nativePRLocalTransfer{}, err
	}
	files, executables, err := release.DecodeOfflineNativeCLIArchive(name, digest, manifest, archive)
	if err != nil {
		return nativePRLocalTransfer{}, err
	}
	if version != transfer.Version || digest != transfer.ArchiveSHA256 {
		return nativePRLocalTransfer{}, errors.New("Installer handoff release mismatch.")
	}
	schema, err := verifyNativePRManifestSchema(manifest, compiled, evidence.Actions)
	if err != nil {
		return nativePRLocalTransfer{}, err
	}
	return nativePRLocalTransfer{
		evidence: evidence,
		artifact: localCLIArchive{
			name: name, target: transfer.Target, version: version, digest: digest,
			files: files, executable: executables,
		},
		schema: schema,
	}, nil
}

// observeNativePRLocalTransfer applies the pre-activation schema fence.
// Only the published return reads the supplied Core root in this phase.
func observeNativePRLocalTransfer(ctx context.Context, root home.Root, input []byte, protocol uint32) (nativePRLocalTransfer, error) {
	transfer, err := verifyNativePRLocalTransfer(input, protocol, compiledNativePRSchema)
	if err != nil {
		return nativePRLocalTransfer{}, err
	}
	if transfer.evidence.Release == nil {
		return transfer, nil
	}
	local, err := storage.ReadApplicationSchema(ctx, root)
	if err != nil {
		return nativePRLocalTransfer{}, errUnknownNativePRSchema
	}
	candidate := nativePRSchemaDomains(transfer.schema.Databases)
	observed := []release.NativeDatabaseSchema{{Domain: "tmt-core-db", Version: &local}}
	if _, err := release.AdmitNativeCLISchemas(candidate, candidate, observed, false); err != nil {
		return nativePRLocalTransfer{}, err
	}
	return transfer, nil
}

func compiledNativePRSchema(sourceSHA string) (nativePRApplicationSchema, error) {
	files, err := storage.CompiledSchemaSources()
	if err != nil {
		return nativePRApplicationSchema{}, err
	}
	schema := nativePRApplicationSchema{
		SchemaVersion: 1, Product: "cli", SourceSHA: sourceSHA,
		Databases:   []nativePRDatabaseSchema{{Domain: "tmt-core-db", Version: uint32(storage.SchemaVersion)}},
		SourceFiles: make([]nativePRSourceFile, 0, len(files)),
	}
	for _, file := range files {
		schema.SourceFiles = append(schema.SourceFiles, nativePRSourceFile{Path: file.Path, SHA256: file.SHA256})
	}
	if err := schema.validate("cli", schema.SourceSHA); err != nil {
		return nativePRApplicationSchema{}, err
	}
	return schema, nil
}

// errUnknownNativePRSchema is native SchemaError::Unknown (NATIVE_SCHEMA_UNKNOWN).
var errUnknownNativePRSchema = release.ErrNativeSchemaUnknown

func verifyNativePRManifestSchema(manifest []byte, compiled func(string) (nativePRApplicationSchema, error), actions *nativePRActionsEvidence) (nativePRApplicationSchema, error) {
	schema, err := readNativePRManifestSchema(manifest)
	if err != nil {
		return nativePRApplicationSchema{}, err
	}
	if err := schema.validate("cli", schema.SourceSHA); err != nil {
		return nativePRApplicationSchema{}, err
	}
	expected, err := compiled(schema.SourceSHA)
	if err != nil {
		return nativePRApplicationSchema{}, err
	}
	if !schema.equal(expected) {
		return nativePRApplicationSchema{}, errors.New("Candidate manifest schema does not match this compiled binary and source closure.")
	}
	if actions != nil && !schema.equal(actions.Candidate.ApplicationSchema) {
		return nativePRApplicationSchema{}, errors.New("PR manifest application-schema evidence does not match its provenance.")
	}
	return schema, nil
}

func readNativePRManifestSchema(manifest []byte) (nativePRApplicationSchema, error) {
	const manifestLimit = 4 << 20
	if len(manifest) > manifestLimit {
		return nativePRApplicationSchema{}, errInvalidNativePRJSON
	}
	if _, err := scanNativePRJSON(manifest); err != nil {
		return nativePRApplicationSchema{}, err
	}

	// Native reads the manifest as a JSON value, then strictly decodes
	// its schema member. A valid non-object has no schema evidence.
	var fields map[string]jsontext.Value
	var schema nativePRApplicationSchema
	if err := json.Unmarshal(manifest, &fields); err != nil {
		if !jsontext.Value(manifest).IsValid() {
			return nativePRApplicationSchema{}, errInvalidNativePRJSON
		}
		return nativePRApplicationSchema{}, errUnknownNativePRSchema
	}
	if fields["tmt_application_schema"].Kind() != '{' ||
		!decodeRequiredNativePREvidence(fields["tmt_application_schema"], &schema) {
		return nativePRApplicationSchema{}, errUnknownNativePRSchema
	}
	return schema, nil
}

func (s nativePRApplicationSchema) equal(other nativePRApplicationSchema) bool {
	return s.SchemaVersion == other.SchemaVersion && s.Product == other.Product && s.SourceSHA == other.SourceSHA &&
		slices.Equal(s.Databases, other.Databases) && slices.Equal(s.SourceFiles, other.SourceFiles)
}

func (s nativePRApplicationSchema) validate(product, head string) error {
	if s.SchemaVersion != 1 || s.Product != product || s.SourceSHA != head || !lowerHexNativePR(head, 40) ||
		len(s.Databases) == 0 || len(s.Databases) > 8 || len(s.SourceFiles) == 0 || len(s.SourceFiles) > 256 {
		return errors.New("Invalid PR application-schema evidence.")
	}
	previous := ""
	for _, database := range s.Databases {
		if !slices.Contains([]string{"tmt-core-db", "tmt-remote-db", "tmt-remote-objects-db", "tmt-colab-db"}, database.Domain) ||
			database.Version > math.MaxInt32 || database.Domain <= previous {
			return errors.New("Invalid or duplicate application-schema domain.")
		}
		previous = database.Domain
	}
	previous = ""
	for _, source := range s.SourceFiles {
		if source.Path <= previous || len(source.Path) > 256 ||
			!lowerHexNativePR(source.SHA256, 64) || !validNativePRSourcePath(source.Path) {
			return errors.New("Invalid or duplicate application-schema source path.")
		}
		previous = source.Path
	}
	return nil
}

func lowerHexNativePR(value string, length int) bool {
	return len(value) == length && strings.IndexFunc(value, func(ch rune) bool {
		return !(ch >= '0' && ch <= '9' || ch >= 'a' && ch <= 'f')
	}) < 0
}

func validNativePRSourcePath(path string) bool {
	for part := range strings.SplitSeq(path, "/") {
		if part == "" || part == "." || part == ".." || strings.IndexFunc(part, func(ch rune) bool {
			return !(ch >= '0' && ch <= '9' || ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' ||
				ch == '_' || ch == '.' || ch == '-')
		}) >= 0 {
			return false
		}
	}
	return true
}

// validateCandidate follows the identity, eligibility and artifact checks in
// native pr_receipt.rs against supplied CLI release coordinates.
func (e nativePRActionsEvidence) validateCandidate(transfer nativeHandoffRequest) error {
	if e.PR == 0 || e.PR > math.MaxInt32 {
		return errors.New("Invalid installed PR identity.")
	}
	if !lowerHexNativePR(e.HeadSHA, 40) || e.Producer.RunID == 0 {
		return errors.New("Invalid installed PR source identity.")
	}
	if err := e.Eligibility.validate(); err != nil {
		return err
	}
	candidate := e.Candidate
	channel := release.NativeChannel("pr" + strconv.FormatUint(uint64(e.PR), 10))
	if (e.Repository != "tmt-ninja/tmt" && e.Repository != "pj-tmt/tmt") ||
		!positiveNativePR(e.RepositoryID) || !positiveNativePR(e.CatalogArtifactID) ||
		!lowerHexNativePR(e.CatalogZipSHA256, 64) || !lowerHexNativePR(e.CatalogSHA256, 64) ||
		transfer.Channel != channel || candidate.Product != "cli" || candidate.Target != transfer.Target ||
		candidate.Version != transfer.Version || candidate.Archive.Name != filepath.Base(transfer.Archive) ||
		candidate.Archive.SHA256 != transfer.ArchiveSHA256 || e.Producer.WorkflowPath != ".github/workflows/pr-rc.yml" ||
		!positiveNativePR(e.Producer.WorkflowID) || !positiveNativePR(e.Producer.RunID) ||
		e.Producer.RunAttempt < 1 || e.Producer.RunAttempt > 100 ||
		!lowerHexNativePR(e.Producer.ToolingSHA, 40) || !lowerHexNativePR(e.Producer.WorkflowSHA256, 64) {
		return errors.New("Installed PR provenance does not match its release.")
	}
	return candidate.validate(e.PR, e.HeadSHA, e.Producer)
}

func (epoch nativePREligibility) validate() error {
	if epoch.Label != "rc-build" || !positiveNativePR(epoch.LabelID) || !positiveNativePR(epoch.EnabledEventID) ||
		!positiveNativePR(epoch.EnabledAtMS) || epoch.EnabledAtMS%1000 != 0 {
		return errors.New("Invalid PR eligibility epoch.")
	}
	return nil
}

func (c nativePRCandidate) validate(pr uint32, head string, producer nativePRProducer) error {
	if c.Product != "cli" && !officialExtension(c.Product) {
		return errors.New("Unsupported PR candidate product.")
	}
	payload := c.PayloadArtifact
	verification := c.Verification
	_, validVersion := parseExtensionVersion(c.Version)
	if !(slices.Contains(nativePRTargets[:], c.Target) || c.Target == release.RetiredTarget) ||
		len(c.Version) > 128 || !validVersion ||
		!positiveNativePR(payload.ID) || !lowerHexNativePR(payload.ZipSHA256, 64) ||
		payload.ZipBytes == 0 || payload.ZipBytes > nativePRPayloadZIPMax ||
		payload.Name != fmt.Sprintf("tmt-pr-rc-payload-v2-pr%d-%s-%s-%d-a%d", pr, c.Product, c.Target, producer.RunID, producer.RunAttempt) ||
		!c.DistManifest.matches("dist-manifest.json", 4<<20) ||
		!c.Archive.matches("tmt-"+c.Product+"-"+c.Target+".tar.gz", 64<<20) ||
		!positiveNativePR(verification.PrepareRunID) || verification.PrepareRunAttempt < 1 || verification.PrepareRunAttempt > 100 ||
		!lowerHexNativePR(verification.PrepareToolingSHA, 40) || verification.SourceSHA != head || !verification.Complete {
		return errors.New("Invalid, duplicate or incomplete PR candidate evidence.")
	}
	return c.ApplicationSchema.validate(c.Product, head)
}

func (m nativePRArchiveMember) matches(name string, maximum uint64) bool {
	return m.Name == name && lowerHexNativePR(m.SHA256, 64) && m.Bytes > 0 && m.Bytes <= maximum
}

func positiveNativePR(value uint64) bool {
	return value > 0 && value <= (1<<53)-1
}

// validateHistorical checks the captured receipt evidence without contacting
// GitHub or using today's clock. It does not authorize installation.
func (e nativePRActionsEvidence) validateHistorical(transfer nativeHandoffRequest) error {
	if err := e.validateCandidate(transfer); err != nil {
		return err
	}
	observed := e.Admission
	alpha := observed.LatestAlpha
	version, validVersion := parseExtensionVersion(alpha.Version)
	if !positiveNativePR(observed.ObservedAtMS) || !positiveNativePR(observed.PublishedAtMS) ||
		!positiveNativePR(observed.ExpiresAtMS) || observed.PublishedAtMS > observed.ObservedAtMS ||
		e.Eligibility.EnabledAtMS > observed.PublishedAtMS || observed.ExpiresAtMS <= observed.ObservedAtMS ||
		observed.ExpiresAtMS-observed.PublishedAtMS > nativePRMaxLifetimeMS ||
		!positiveNativePR(alpha.ReleaseID) || !lowerHexNativePR(alpha.ManifestSHA256, 64) ||
		!validVersion || !release.NativeAlpha.Accepts(version) {
		return errors.New("Invalid installed PR admission observation.")
	}
	for _, digest := range []string{
		observed.PullSHA256, observed.TimelineSHA256, observed.InitialPullSHA256, observed.InitialTimelineSHA256,
		observed.CatalogInventorySHA256, observed.ProducerRunSHA256, observed.CatalogMetadataSHA256, observed.PayloadMetadataSHA256,
	} {
		if !lowerHexNativePR(digest, 64) {
			return errors.New("Invalid installed PR admission observation.")
		}
	}
	if err := alpha.ApplicationSchema.validate("cli", alpha.ApplicationSchema.SourceSHA); err != nil {
		return err
	}
	_, err := release.AdmitNativeCLISchemas(
		nativePRSchemaDomains(e.Candidate.ApplicationSchema.Databases),
		nativePRSchemaDomains(alpha.ApplicationSchema.Databases),
		nativePRSchemaDomains(observed.LocalSchemas), observed.SchemaAheadOptIn,
	)
	return err
}

func nativePRSchemaDomains(domains []nativePRDatabaseSchema) []release.NativeDatabaseSchema {
	result := make([]release.NativeDatabaseSchema, 0, len(domains))
	for _, domain := range domains {
		result = append(result, release.NativeDatabaseSchema{Domain: domain.Domain, Version: &domain.Version})
	}
	return result
}
