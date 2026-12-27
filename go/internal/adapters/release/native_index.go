package release

import (
	"context"
	"crypto/sha256"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/output"
)

const nativePointerLimit = 16 << 10
const nativeRecordLimit = 256 << 10
const nativeManifestLimit = 4 << 20
const nativeArchiveLimit = 64 << 20
const nativeSafeInteger = 9_007_199_254_740_991
const nativeRecordName = "tmt-release-record.json"
const nativeManifestName = "dist-manifest.json"
const previousNativeRepository = "pj-tmt/tmt"

// nativeTargets are the supported native targets (native native_install
// TARGETS). Intel Mac is RetiredTarget: no longer built (#7273).
var nativeTargets = [...]string{
	"aarch64-apple-darwin", "aarch64-unknown-linux-musl", "x86_64-unknown-linux-musl",
}

type NativeChannel string

const (
	NativeStable NativeChannel = "stable"
	NativeAlpha  NativeChannel = "alpha"
)

func (c NativeChannel) valid() bool { return c == NativeStable || c == NativeAlpha }

// IsPR reports a pr<N> channel with a positive canonical 31-bit number
// (native PrNumber::parse).
func (c NativeChannel) IsPR() bool {
	number, ok := strings.CutPrefix(string(c), "pr")
	parsed, err := strconv.ParseUint(number, 10, 31)
	return ok && err == nil && parsed > 0 && strconv.FormatUint(parsed, 10) == number
}

type nativeVersion struct {
	components [3]uint64
	alpha      *uint64
}

// ErrNativePointerMissing identifies a 404 on the channel pointer alone.
// Missing signatures, records and archives are index or acquisition failures.
var ErrNativePointerMissing = errors.New("native release channel pointer not found")

type unpublishedRelease struct {
	product string
	channel NativeChannel
}

func (e unpublishedRelease) Error() string {
	return fmt.Sprintf("No published %s release in the %s channel yet. Nothing was changed.", e.product, e.channel)
}

func (unpublishedRelease) Unwrap() error { return ErrNativePointerMissing }

var invalidNativeVersion = errors.New("Release index requires a canonical stable or alpha version.")

func parseNativeVersion(value string) (nativeVersion, error) {
	stable, pre, hasPre := strings.Cut(value, "-")
	parts := strings.Split(stable, ".")
	var version nativeVersion
	if len(parts) != len(version.components) {
		return version, invalidNativeVersion
	}
	for i, part := range parts {
		n, ok := nativeVersionNumber(part)
		if !ok {
			return version, invalidNativeVersion
		}
		version.components[i] = n
	}
	if hasPre {
		part, ok := strings.CutPrefix(pre, "alpha.")
		n, valid := nativeVersionNumber(part)
		if !ok || !valid {
			return version, invalidNativeVersion
		}
		version.alpha = &n
	}
	return version, nil
}

func nativeVersionNumber(part string) (uint64, bool) {
	n, err := strconv.ParseUint(part, 10, 64)
	return n, err == nil && n <= nativeSafeInteger && strconv.FormatUint(n, 10) == part
}

func (v nativeVersion) channel() NativeChannel {
	if v.alpha == nil {
		return NativeStable
	}
	return NativeAlpha
}

type nativeAsset struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	Size   int    `json:"size"`
	SHA256 string `json:"sha256"`
}

type nativeIdentity struct {
	SchemaVersion uint64 `json:"schemaVersion"`
	Product       string `json:"product"`
	Tag           string `json:"tag"`
	Version       string `json:"version"`
}

type nativePointer struct {
	nativeIdentity
	Channel  NativeChannel `json:"channel"`
	Sequence uint64        `json:"sequence"`
	Record   nativeAsset   `json:"record"`
}

type nativeRecord struct {
	nativeIdentity
	ReleaseID uint64                 `json:"releaseId"`
	SourceSHA string                 `json:"sourceSha"`
	Manifest  nativeAsset            `json:"manifest"`
	Archives  map[string]nativeAsset `json:"archives"`
}

// NativeUpgradeMetadata is the authenticated preview. Its private archive
// descriptor pins the bytes shown for later acquisition and verification.
type NativeUpgradeMetadata struct {
	Channel      NativeChannel
	Version      string
	ArchiveName  string
	ArchiveBytes uint64
	Fingerprint  string
	archive      nativeAsset
	manifest     []byte
	target       string
	releaseID    uint64
	manifestSHA  string
	version      string
	coreSchema   *uint32
}

// CoreSchemaVersion reports the authenticated manifest's Core schema when
// it provides all the evidence needed for the native local migration preview.
func (m NativeUpgradeMetadata) CoreSchemaVersion() (uint32, bool) {
	if m.coreSchema == nil {
		return 0, false
	}
	return *m.coreSchema, true
}

type nativeReleaseGet func(ctx context.Context, url, accept string, limit int, observe nativeDownloadObserver) ([]byte, error)

type NativeSource struct {
	get nativeReleaseGet
	// keys is set only by tests; every other source verifies against the
	// pinned set.
	keys      *indexKeySet
	sequences indexSequences
}

// NewNativeSource reads published releases. stateDir is the tmt home that
// keeps the last accepted pointer sequences; empty keeps none.
func NewNativeSource(stateDir string) *NativeSource {
	return &NativeSource{get: nativeHTTPSGet(newNativeHTTPSClient()), sequences: indexSequences{stateDir}}
}

// authenticate verifies document against the first published sidecar of
// documentURLs, each at its URL plus .sig. Only a sidecar that is not
// published (404) moves on to the next location: one that is unreadable or
// does not verify refuses, and so does a document with none (#8009).
func (s *NativeSource) authenticate(ctx context.Context, kind indexDocumentKind, subject string, document []byte, documentURLs ...string) error {
	keys := pinnedIndexKeys
	if s.keys != nil {
		keys = *s.keys
	}
	for _, url := range documentURLs {
		sidecar, err := s.get(ctx, url+indexSignatureSuffix, "application/json", indexSignatureLimit, nil)
		if errors.Is(err, errNativeReleaseNotFound) {
			continue
		}
		if err != nil {
			return fmt.Errorf("Could not read the release-index signature for %s: %w", subject, err)
		}
		if sidecar == nil {
			sidecar = []byte{} // An empty response is a malformed sidecar, not a missing one.
		}
		return keys.verify(kind, subject, document, sidecar)
	}
	return keys.verify(kind, subject, document, nil)
}

func nativeProductName(product string) string {
	if product == "cli" {
		return "tmt"
	}
	return "tmt-" + product
}

func nativeIndexURL(repo, path string) string {
	return "https://raw.githubusercontent.com/" + repo + "/release-index/" + path
}

func nativeReleaseURL(repo, path string) string {
	return "https://github.com/" + repo + "/releases/download/" + path
}

func nativeOfficialURL(claimed string, url func(string) string) (string, bool) {
	official := url(repository)
	return official, claimed == official || claimed == url(previousNativeRepository)
}

func (identity nativeIdentity) validate(product string, channel NativeChannel) error {
	if identity.SchemaVersion != 1 {
		return errors.New("Unsupported release-index schema; rerun install.sh")
	}
	if identity.Version == "" {
		return errors.New("Release index version missing.")
	}
	version, err := parseNativeVersion(identity.Version)
	if err != nil {
		return err
	}
	if identity.Product != product || version.channel() != channel || identity.Tag != nativeProductTag(product, identity.Version) {
		return errors.New("Release index product, channel or tag/version mismatch.")
	}
	return nil
}

func lowerHex(value string, length int) bool {
	return len(value) == length && !strings.ContainsFunc(value, func(r rune) bool {
		return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f')
	})
}

func (asset nativeAsset) admit(name string, url func(string) string, max int) (nativeAsset, error) {
	if asset.Size <= 0 || asset.Size > max {
		return nativeAsset{}, errors.New("Release index asset size outside bounds.")
	}
	if !lowerHex(asset.SHA256, 64) {
		return nativeAsset{}, errors.New("Release index requires SHA-256.")
	}
	official, ok := nativeOfficialURL(asset.URL, url)
	if !ok {
		return nativeAsset{}, errors.New("Release index asset URL mismatch.")
	}
	asset.Name, asset.URL = name, official
	return asset, nil
}

func (s *NativeSource) fetchAsset(ctx context.Context, asset nativeAsset, observe nativeDownloadObserver) ([]byte, error) {
	raw, err := s.get(ctx, asset.URL, "application/octet-stream", asset.Size, observe)
	if err != nil {
		host := "github.com"
		if strings.HasPrefix(asset.URL, nativeIndexURL(repository, "")) {
			host = "raw.githubusercontent.com"
		}
		return nil, fmt.Errorf("Could not download release bytes from %s: %w", host, err)
	}
	if len(raw) != asset.Size || fmt.Sprintf("%x", sha256.Sum256(raw)) != asset.SHA256 {
		return nil, errors.New("Downloaded bytes do not match the release index size and SHA-256.")
	}
	return raw, nil
}

func (s *NativeSource) record(ctx context.Context, channel NativeChannel, exact string) (nativeRecord, error) {
	return s.productRecord(ctx, "cli", channel, exact)
}

// ErrNativePRChannelUnavailable is native pr_resolver::Unavailable: published
// discovery cannot select a PR candidate (online.rs :224-229).
var ErrNativePRChannelUnavailable = errors.New("PR channels require target-aware authenticated acquisition; published-release discovery cannot select a PR candidate.")

func (s *NativeSource) productRecord(ctx context.Context, product string, channel NativeChannel, exact string) (nativeRecord, error) {
	if channel.IsPR() {
		return nativeRecord{}, ErrNativePRChannelUnavailable
	}
	if !channel.valid() {
		return nativeRecord{}, errors.New("Published release channel required.")
	}
	if exact != "" {
		if _, err := parseNativeVersion(exact); err != nil {
			return nativeRecord{}, err
		}
		tag := nativeProductTag(product, exact)
		url := nativeReleaseURL(repository, tag+"/"+nativeRecordName)
		record, err := s.get(ctx, url, "application/json", nativeRecordLimit, nil)
		if errors.Is(err, errNativeReleaseNotFound) {
			return nativeRecord{}, fmt.Errorf("%s cannot be installed directly. Omit --to to get the latest release. Nothing was changed.", tag)
		}
		if err != nil {
			return nativeRecord{}, fmt.Errorf("Could not read %s on github.com: %w. Nothing was changed.", tag, err)
		}
		// No pointer binds an exact-version record, so it is authenticated
		// in its own right before it is parsed. Releases from before signing
		// are immutable, so their sidecar is on the release index instead.
		if err := s.authenticate(ctx, indexRecord, tag, record, url, nativeIndexURL(repository, "records/"+tag+".json")); err != nil {
			return nativeRecord{}, err
		}
		return parseNativeRecord(record, product, channel, exact)
	}
	record, err := s.latestRecord(ctx, product, channel)
	if errors.Is(err, ErrNativePointerMissing) {
		return nativeRecord{}, unpublishedRelease{product, channel}
	}
	if _, refused := IndexRefusalCode(err); refused {
		return nativeRecord{}, err
	}
	if err != nil {
		return nativeRecord{}, fmt.Errorf("Could not check for %s updates on raw.githubusercontent.com: %w. Nothing was changed.", product, err)
	}
	return record, nil
}

// LatestExtensionVersion follows native latest_release_version: one
// bounded channel pointer and its authenticated record, without asset reads.
func (s *NativeSource) LatestExtensionVersion(ctx context.Context, product string, channel NativeChannel) (string, error) {
	if !nativeExtensionProduct(product) {
		return "", errors.New("Unknown official extension product.")
	}
	if !channel.valid() {
		return "", errors.New("Published release channel required.")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	record, err := s.latestRecord(ctx, product, channel)
	if err != nil {
		return "", err
	}
	return record.Version, nil
}

// NativeExtensionPreview is the release-index metadata shown before consent.
type NativeExtensionPreview struct {
	Version      string
	ArchiveBytes uint64
}

// PreviewExtension reads the latest Alpha pointer and record without fetching
// the manifest or any archive.
func (s *NativeSource) PreviewExtension(ctx context.Context, product, target string) (NativeExtensionPreview, error) {
	if !nativeExtensionProduct(product) {
		return NativeExtensionPreview{}, errors.New("Unknown official extension product.")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	record, err := s.latestRecord(ctx, product, NativeAlpha)
	if err != nil {
		return NativeExtensionPreview{}, err
	}
	archive, found := record.Archives[target]
	if !found {
		return NativeExtensionPreview{}, errors.New("Unsupported release-index target.")
	}
	return NativeExtensionPreview{Version: record.Version, ArchiveBytes: uint64(archive.Size)}, nil
}

func nativeExtensionProduct(product string) bool {
	switch product {
	case "ops", "remote", "page", "digest":
		return true
	}
	return false
}

func nativeProductTag(product, version string) string {
	if product == "cli" {
		return "v" + version
	}
	return "tmt-" + product + "-v" + version
}

func (s *NativeSource) latestRecord(ctx context.Context, product string, channel NativeChannel) (nativeRecord, error) {
	pointerURL := nativeIndexURL(repository, "channels/"+product+"/"+string(channel)+".json")
	raw, err := s.get(ctx, pointerURL, "application/json", nativePointerLimit, nil)
	if errors.Is(err, errNativeReleaseNotFound) {
		if product == "page" {
			// A previously verified channel disappearing is an index failure.
			last, readErr := s.sequences.last(product, channel)
			if readErr != nil {
				return nativeRecord{}, readErr
			}
			if last != 0 {
				return nativeRecord{}, errors.New("The previously published page release channel is missing.")
			}
		}
		return nativeRecord{}, ErrNativePointerMissing
	}
	if err != nil {
		return nativeRecord{}, err
	}
	// The pointer binds the record's digest, which binds the manifest and
	// archives, so the pointer's signature covers the whole chain.
	subject := nativeProductName(product) + " " + string(channel)
	if err := s.authenticate(ctx, indexPointer, subject, raw, pointerURL); err != nil {
		return nativeRecord{}, err
	}
	var pointer nativePointer
	if len(raw) > nativePointerLimit || jsonv2.Unmarshal(raw, &pointer) != nil {
		return nativeRecord{}, errors.New("Invalid release index JSON.")
	}
	if err := pointer.validate(product, channel); err != nil {
		return nativeRecord{}, err
	}
	if pointer.Sequence == 0 || pointer.Sequence > nativeSafeInteger {
		return nativeRecord{}, errors.New("Invalid release index pointer sequence.")
	}
	last, err := s.sequences.last(product, channel)
	if err != nil {
		return nativeRecord{}, err
	}
	if pointer.Sequence < last {
		return nativeRecord{}, &IndexAuthenticationError{Code: CodeReleaseIndexRollback, Subject: subject,
			detail: fmt.Sprintf("its sequence %d is older than %d, which this installation already accepted", pointer.Sequence, last)}
	}
	if pointer.Channel != channel {
		return nativeRecord{}, errors.New("Release index channel mismatch.")
	}
	if pointer.Record.URL == "" {
		return nativeRecord{}, errors.New("Release index record URL missing.")
	}
	url := func(repo string) string { return nativeReleaseURL(repo, pointer.Tag+"/"+nativeRecordName) }
	if _, ok := nativeOfficialURL(pointer.Record.URL, url); !ok {
		url = func(repo string) string { return nativeIndexURL(repo, "records/"+pointer.Tag+".json") }
		if _, ok := nativeOfficialURL(pointer.Record.URL, url); !ok {
			return nativeRecord{}, errors.New("Release index record URL mismatch.")
		}
	}
	asset, err := pointer.Record.admit(nativeRecordName, url, nativeRecordLimit)
	if err != nil {
		return nativeRecord{}, err
	}
	body, err := s.fetchAsset(ctx, asset, nil)
	if err != nil {
		return nativeRecord{}, err
	}
	record, err := parseNativeRecord(body, product, channel, pointer.Version)
	if err != nil {
		return record, err
	}
	return record, s.sequences.accept(product, channel, pointer.Sequence)
}

func parseNativeRecord(body []byte, product string, channel NativeChannel, exact string) (nativeRecord, error) {
	var record nativeRecord
	if len(body) > nativeRecordLimit || jsonv2.Unmarshal(body, &record) != nil {
		return record, errors.New("Invalid release index JSON.")
	}
	if err := record.validate(product, channel); err != nil {
		return record, err
	}
	if exact != "" && exact != record.Version {
		return record, errors.New("Release index record version mismatch.")
	}
	if record.ReleaseID == 0 || record.ReleaseID > nativeSafeInteger {
		return record, errors.New("Invalid release index release ID.")
	}
	if !lowerHex(record.SourceSHA, 40) {
		return record, errors.New("Invalid release index source SHA.")
	}
	admit := func(asset nativeAsset, name string, limit int) (nativeAsset, error) {
		if asset.Name != name {
			return nativeAsset{}, errors.New("Release index asset name mismatch.")
		}
		return asset.admit(name, func(repo string) string {
			return nativeReleaseURL(repo, record.Tag+"/"+name)
		}, limit)
	}
	var err error
	record.Manifest, err = admit(record.Manifest, nativeManifestName, nativeManifestLimit)
	if err != nil {
		return record, err
	}
	// An older release may still list Intel Mac: its entry is checked and
	// never selected (native release.rs parse_record, #7275).
	targets := errors.New("Release index requires the three supported native targets.")
	for target := range record.Archives {
		if target != RetiredTarget && !slices.Contains(nativeTargets[:], target) {
			return record, targets
		}
	}
	for _, target := range nativeTargets {
		asset, ok := record.Archives[target]
		if !ok {
			return record, targets
		}
		asset, err = admit(asset, "tmt-"+product+"-"+target+".tar.gz", nativeArchiveLimit)
		if err != nil {
			return record, err
		}
		record.Archives[target] = asset
	}
	if retired, ok := record.Archives[RetiredTarget]; ok {
		if _, err := admit(retired, "tmt-"+product+"-"+RetiredTarget+".tar.gz", nativeArchiveLimit); err != nil {
			return record, err
		}
	}
	return record, nil
}

func (s *NativeSource) Metadata(ctx context.Context, channel NativeChannel, exact, target string) (NativeUpgradeMetadata, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	record, err := s.record(ctx, channel, exact)
	if err != nil {
		return NativeUpgradeMetadata{}, err
	}
	archive, ok := record.Archives[target]
	if !ok {
		return NativeUpgradeMetadata{}, errors.New("Unsupported release-index target.")
	}
	body, err := s.fetchAsset(ctx, record.Manifest, nil)
	if err != nil {
		return NativeUpgradeMetadata{}, err
	}
	if err := checkNativeManifest(body, target, record.Version, archive); err != nil {
		return NativeUpgradeMetadata{}, err
	}
	fingerprint, err := output.Marshal([]any{record.ReleaseID, record.Manifest.SHA256, archive.SHA256})
	if err != nil {
		return NativeUpgradeMetadata{}, err
	}
	return NativeUpgradeMetadata{
		Channel: channel, Version: record.Version, ArchiveName: archive.Name, ArchiveBytes: uint64(archive.Size),
		Fingerprint: fmt.Sprintf("%x", sha256.Sum256(fingerprint)), archive: archive, manifest: body, target: target,
		releaseID: record.ReleaseID, manifestSHA: record.Manifest.SHA256, version: record.Version,
		coreSchema: nativeManifestCoreSchema(body, record.SourceSHA),
	}, nil
}

// NativeAlphaManifest is the authenticated published manifest and its record
// coordinates. PR admission validates the complete schema carried in Bytes.
type NativeAlphaManifest struct {
	ReleaseID      uint64
	Version        string
	SourceSHA      string
	ManifestSHA256 string
	Bytes          []byte
}

// ReadLatestAlphaManifest authenticates manifest evidence with the existing
// release-index and asset owners. It reads no archive.
func (s *NativeSource) ReadLatestAlphaManifest(ctx context.Context, target string) (NativeAlphaManifest, error) {
	record, err := s.record(ctx, NativeAlpha, "")
	if err != nil {
		return NativeAlphaManifest{}, err
	}
	manifest, err := s.fetchAsset(ctx, record.Manifest, nil)
	if err != nil {
		return NativeAlphaManifest{}, err
	}
	_, version, err := SelectNativeCLIArchive(manifest, target)
	if err != nil {
		return NativeAlphaManifest{}, err
	}
	if version != record.Version {
		return NativeAlphaManifest{}, errors.New("Alpha manifest version disagrees with the release index.")
	}
	return NativeAlphaManifest{
		ReleaseID: record.ReleaseID, Version: version, SourceSHA: record.SourceSHA,
		ManifestSHA256: record.Manifest.SHA256, Bytes: manifest,
	}, nil
}

// nativeManifestCoreSchema mirrors manifest_application_schema for the CLI
// preview. The local reader supplies only tmt-core-db, so additional domains
// cannot prove a migration here. Incomplete evidence never blocks acquisition.
func nativeManifestCoreSchema(body []byte, sourceSHA string) *uint32 {
	var manifest map[string]jsontext.Value
	if jsonv2.Unmarshal(body, &manifest) != nil {
		return nil
	}
	var schema struct {
		SchemaVersion uint32 `json:"schema_version"`
		Product       string `json:"product"`
		SourceSHA     string `json:"source_sha"`
		Databases     []struct {
			Domain  string  `json:"domain"`
			Version *uint32 `json:"version"`
		} `json:"databases"`
		SourceFiles []struct {
			Path   string `json:"path"`
			SHA256 string `json:"sha256"`
		} `json:"source_files"`
	}
	if jsonv2.Unmarshal(manifest["tmt_application_schema"], &schema, jsonv2.RejectUnknownMembers(true)) != nil ||
		schema.SchemaVersion != 1 || schema.Product != "cli" || schema.SourceSHA != sourceSHA ||
		!lowerHex(sourceSHA, 40) || len(schema.Databases) != 1 || len(schema.SourceFiles) == 0 || len(schema.SourceFiles) > 256 {
		return nil
	}
	database := schema.Databases[0]
	if database.Domain != "tmt-core-db" || database.Version == nil || *database.Version > math.MaxInt32 {
		return nil
	}
	previous := ""
	for _, source := range schema.SourceFiles {
		if source.Path <= previous || len(source.Path) > 256 || !lowerHex(source.SHA256, 64) {
			return nil
		}
		for part := range strings.SplitSeq(source.Path, "/") {
			if part == "" || part == "." || part == ".." || strings.ContainsFunc(part, func(r rune) bool {
				return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_.-", r))
			}) {
				return nil
			}
		}
		previous = source.Path
	}
	return database.Version
}

func checkNativeManifest(body []byte, target, version string, archive nativeAsset) error {
	return checkNativeProductManifest(body, "tmt-cli", target, version, archive)
}

// manifestMember is native's index of a serde_json Value by a name: the
// member of an object, and nothing for a missing name or for a value that is
// not an object. Duplicate names resolve to the last, as serde_json's map.
func manifestMember(value jsontext.Value, key string) jsontext.Value {
	var object map[string]jsontext.Value
	if value.Kind() != '{' || jsonv2.Unmarshal(value, &object, jsontext.AllowDuplicateNames(true)) != nil {
		return nil
	}
	return object[key]
}

// manifestElements is native's as_array.
func manifestElements(value jsontext.Value) ([]jsontext.Value, bool) {
	var elements []jsontext.Value
	if value.Kind() != '[' || jsonv2.Unmarshal(value, &elements, jsontext.AllowDuplicateNames(true)) != nil {
		return nil, false
	}
	return elements, true
}

// manifestText is native's as_str.
func manifestText(value jsontext.Value) (string, bool) {
	var text string
	if value.Kind() != '"' || jsonv2.Unmarshal(value, &text) != nil {
		return "", false
	}
	return text, true
}

func manifestTextIs(value jsontext.Value, want string) bool {
	text, ok := manifestText(value)
	return ok && text == want
}

// manifestTargets is native's `value["target_triples"] == json!([target])`.
func manifestTargets(entry jsontext.Value, target string) bool {
	triples, _ := manifestElements(manifestMember(entry, "target_triples"))
	return len(triples) == 1 && manifestTextIs(triples[0], target)
}

type nativeManifestSelection struct {
	name, version, sha256 string
}

// selectNativeManifestArchive is native artifact.rs select (:136-174) with
// its metadata (:189-225). Native reads the manifest as a JSON value and
// only compares, so an artifact or a release whose member has another JSON
// type fails its comparison and is skipped; only the selected entry and the
// releases naming it are checked. A manifest that carries a later artifact
// shape beside the archive being installed is therefore still read. The
// version is returned as written: its callers compare it with a version
// they have already admitted.
func selectNativeManifestArchive(body []byte, app, target string) (nativeManifestSelection, error) {
	var selection nativeManifestSelection
	if len(body) > nativeManifestLimit {
		return selection, errors.New("Native manifest exceeds its bound.")
	}
	var manifest jsontext.Value
	if jsonv2.Unmarshal(body, &manifest, jsontext.AllowDuplicateNames(true)) != nil {
		// Go only: native passes serde_json's own error on.
		return selection, errors.New("Invalid native manifest JSON.")
	}
	releases, ok := manifestElements(manifestMember(manifest, "releases"))
	if !ok {
		return selection, errors.New("Native manifest releases are missing.")
	}
	var artifacts map[string]jsontext.Value
	if raw := manifestMember(manifest, "artifacts"); raw.Kind() != '{' ||
		jsonv2.Unmarshal(raw, &artifacts, jsontext.AllowDuplicateNames(true)) != nil {
		return selection, errors.New("Native manifest artifacts are missing.")
	}
	// Each release is read once: the package it belongs to and the archive
	// names its artifacts array holds as text. A release of another shape
	// names nothing.
	type owner struct {
		release jsontext.Value
		names   []string
	}
	owners := make([]owner, 0, len(releases))
	for _, release := range releases {
		assets, _ := manifestElements(manifestMember(release, "artifacts"))
		row := owner{release: release}
		for _, asset := range assets {
			if name, ok := manifestText(asset); ok {
				row.names = append(row.names, name)
			}
		}
		owners = append(owners, row)
	}
	var packaged []string
	for _, row := range owners {
		if manifestTextIs(manifestMember(row.release, "app_name"), app) {
			packaged = append(packaged, row.names...)
		}
	}
	var matches []string
	for name, entry := range artifacts {
		if manifestTextIs(manifestMember(entry, "kind"), "executable-zip") && manifestTargets(entry, target) &&
			slices.Contains(packaged, name) {
			matches = append(matches, name)
		}
	}
	if len(matches) != 1 {
		return selection, errors.New("Native manifest must select exactly one target archive.")
	}
	name := matches[0]
	if !validNativeArchiveName(name) {
		return selection, errors.New("Invalid native archive filename.")
	}
	entry := artifacts[name]
	if !manifestTextIs(manifestMember(entry, "name"), name) {
		return selection, errors.New("Native archive metadata or target does not match.")
	}
	digest, _ := manifestText(manifestMember(manifestMember(entry, "checksums"), "sha256"))
	if !lowerHex(digest, 64) {
		return selection, errors.New("Native archive requires a SHA-256 checksum.")
	}
	var named []jsontext.Value
	for _, row := range owners {
		if slices.Contains(row.names, name) {
			named = append(named, row.release)
		}
	}
	if len(named) != 1 || !manifestTextIs(manifestMember(named[0], "app_name"), app) {
		return selection, errors.New("Native archive must belong to exactly one TMT release.")
	}
	version, ok := manifestText(manifestMember(named[0], "app_version"))
	if !ok {
		return selection, errors.New("Native release version is missing.")
	}
	return nativeManifestSelection{name: name, version: version, sha256: digest}, nil
}

// validNativeArchiveName is native artifact.rs archive_root (:176-187).
func validNativeArchiveName(name string) bool {
	root, ok := strings.CutSuffix(name, ".tar.gz")
	alphanumeric := func(b byte) bool { return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' }
	if !ok || root == "" || !alphanumeric(root[0]) {
		return false
	}
	for i := range len(root) {
		if !alphanumeric(root[i]) && !strings.ContainsRune("._-", rune(root[i])) {
			return false
		}
	}
	return true
}

// SelectNativeCLIArchive returns the manifest's unique CLI selection. In
// a PR transfer the frozen artifact evidence binds the archive bytes.
func SelectNativeCLIArchive(body []byte, target string) (name, version string, err error) {
	selection, err := selectNativeManifestArchive(body, "tmt-cli", target)
	return selection.name, selection.version, err
}

// Published extensions verify the syntactically valid manifest checksum
// against acquired bytes at artifact verification time, as native does.
func checkNativeProductManifest(body []byte, app, target, version string, archive nativeAsset) error {
	selection, err := selectNativeManifestArchive(body, app, target)
	if err != nil {
		return err
	}
	// Native release.rs :147-150 and :182-185. The CLI's archive digest is
	// also the index's here; an extension's is checked against the bytes.
	if selection.version != version || selection.name != archive.Name || app == "tmt-cli" && selection.sha256 != archive.SHA256 {
		return errors.New("Release index and cargo-dist manifest disagree.")
	}
	return nil
}
