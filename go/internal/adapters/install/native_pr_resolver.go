package install

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

const (
	nativePRAPIRoot       = "https://api.github.com/repos/tmt-ninja/tmt"
	nativePRRepositoryID  = 1118285740
	nativePRMetadataLimit = 2 << 20
	nativePRRequestLimit  = 32
	nativePRWorkflowID    = 380603134
	nativePRWorkflowPath  = ".github/workflows/pr-rc.yml"
	nativePRCatalogZIPMax = 2 << 20
	nativePRCatalogMax    = 1 << 20
	nativePRPayloadZIPMax = 69 << 20
	nativePRMaxLifetimeMS = 3 * 24 * 60 * 60 * 1000
)

type nativePRMetadataGET func(ctx context.Context, url, accept string, limit int) (body []byte, link string, err error)

type nativePRMetadataReader struct {
	get       nativePRMetadataGET
	getZIP    func(context.Context, string, int) ([]byte, error)
	deadline  time.Time
	requests  int
	remaining int
}

func newNativePRMetadataReader(get nativePRMetadataGET, getZIP func(context.Context, string, int) ([]byte, error), deadline time.Time) *nativePRMetadataReader {
	return &nativePRMetadataReader{get: get, getZIP: getZIP, deadline: deadline, remaining: nativePRMetadataLimit}
}

// metadata tracks native pr_resolver.rs::Api::metadata. It retains the raw
// document for evidence digests, while refusing incomplete API inventories.
func (r *nativePRMetadataReader) metadata(ctx context.Context, route string) (jsontext.Value, error) {
	if r.requests >= nativePRRequestLimit || r.remaining == 0 || !time.Now().Before(r.deadline) {
		return nil, errors.New("PR candidate metadata discovery exceeds its bound.")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.requests++
	ctx, cancel := context.WithDeadline(ctx, r.deadline)
	defer cancel()
	body, link, err := r.get(ctx, nativePRAPIRoot+"/"+route, "application/vnd.github+json", r.remaining)
	if err != nil {
		return nil, err
	}
	if link != "" {
		return nil, errors.New("PR candidate metadata inventory is incomplete.")
	}
	if len(body) > r.remaining {
		return nil, errors.New("PR candidate metadata exceeds its byte bound.")
	}
	r.remaining -= len(body)
	value := jsontext.Value(body)
	if _, err := scanNativePRJSON(body); err != nil || !value.IsValid() {
		return nil, errInvalidNativePRJSON
	}
	return bytes.Clone(value), nil
}

type nativePRInitialObservation struct {
	head     string
	epoch    nativePREligibility
	pull     jsontext.Value
	timeline jsontext.Value
}

func readNativePRInitialObservation(ctx context.Context, api *nativePRMetadataReader, pr uint32) (nativePRInitialObservation, error) {
	if pr == 0 || pr > math.MaxInt32 {
		return nativePRInitialObservation{}, errInvalidNativePRAPIIdentity
	}
	pull, err := api.metadata(ctx, fmt.Sprintf("pulls/%d", pr))
	if err != nil {
		return nativePRInitialObservation{}, err
	}
	head, err := nativePRPullHead(pull, pr)
	if err != nil {
		return nativePRInitialObservation{}, err
	}
	timeline, err := api.metadata(ctx, fmt.Sprintf("issues/%d/timeline?per_page=100&page=1", pr))
	if err != nil {
		return nativePRInitialObservation{}, err
	}
	epoch, err := nativePREligibilityFromAPI(pull, timeline)
	if err != nil {
		return nativePRInitialObservation{}, err
	}
	return nativePRInitialObservation{head: head, epoch: epoch, pull: pull, timeline: timeline}, nil
}

var (
	errInvalidNativePRAPIIdentity = errors.New("Invalid PR candidate API identity.")
	errInvalidNativePRAPIText     = errors.New("Invalid PR candidate API text.")
	errInvalidNativePRAPITimeline = errors.New("PR eligibility timeline is missing, ambiguous or inconsistent.")
)

func nativePRPullHead(pull jsontext.Value, pr uint32) (string, error) {
	headRepo := nativePRAPIField(pull, "head", "repo")
	labels := nativePRAPIBuildLabels(pull)
	if nativePRAPINumber(nativePRAPIField(pull, "number")) != uint64(pr) ||
		!nativePRAPITextIs(nativePRAPIField(pull, "state"), "open") ||
		nativePRAPINumber(nativePRAPIField(pull, "base", "repo", "id")) != nativePRRepositoryID ||
		nativePRAPINumber(nativePRAPIField(headRepo, "id")) != nativePRRepositoryID ||
		!nativePRAPITextIs(nativePRAPIField(headRepo, "full_name"), "tmt-ninja/tmt") ||
		len(labels) != 1 {
		return "", errors.New("PR is closed, disabled, ineligible or outside the official repository.")
	}
	head, err := nativePRAPIText(nativePRAPIField(pull, "head", "sha"))
	if err != nil {
		return "", err
	}
	if !lowerHexNativePR(head, 40) {
		return "", errors.New("PR head identity is unknown.")
	}
	return head, nil
}

func nativePREligibilityFromAPI(pull, timeline jsontext.Value) (nativePREligibility, error) {
	labels := nativePRAPIBuildLabels(pull)
	if len(labels) == 0 {
		return nativePREligibility{}, errInvalidNativePRAPITimeline
	}
	labelID := nativePRAPINumber(nativePRAPIField(labels[0], "id"))
	if labelID == 0 {
		return nativePREligibility{}, errInvalidNativePRAPIIdentity
	}
	var events []jsontext.Value
	if timeline.Kind() != '[' || json.Unmarshal(timeline, &events) != nil || len(events) > 100 {
		return nativePREligibility{}, errInvalidNativePRAPITimeline
	}
	seen := make(map[uint64]bool)
	var latestKind string
	var latestID, latestTime uint64
	ties := 0
	for _, event := range events {
		if !nativePRAPITextIs(nativePRAPIField(event, "label", "name"), "rc-build") {
			continue
		}
		kind, err := nativePRAPIText(nativePRAPIField(event, "event"))
		if err != nil {
			return nativePREligibility{}, err
		}
		if kind != "labeled" && kind != "unlabeled" {
			continue
		}
		id := nativePRAPINumber(nativePRAPIField(event, "id"))
		if id == 0 {
			return nativePREligibility{}, errInvalidNativePRAPIIdentity
		}
		if seen[id] {
			return nativePREligibility{}, errInvalidNativePRAPITimeline
		}
		seen[id] = true
		timestamp, err := nativePRAPIText(nativePRAPIField(event, "created_at"))
		if err != nil {
			return nativePREligibility{}, err
		}
		if len(timestamp) != 20 || !strings.HasSuffix(timestamp, "Z") {
			return nativePREligibility{}, errInvalidNativePRAPITimeline
		}
		millis, err := nativePREligibilityMillis(timestamp)
		if err != nil {
			return nativePREligibility{}, err
		}
		switch {
		case latestID == 0 || millis > latestTime:
			latestKind, latestID, latestTime, ties = kind, id, millis, 1
		case millis == latestTime:
			ties++
		}
	}
	if latestKind != "labeled" || ties != 1 {
		return nativePREligibility{}, errInvalidNativePRAPITimeline
	}
	epoch := nativePREligibility{Label: "rc-build", LabelID: labelID, EnabledEventID: latestID, EnabledAtMS: latestTime}
	if err := epoch.validate(); err != nil {
		return nativePREligibility{}, err
	}
	return epoch, nil
}

func nativePREligibilityMillis(timestamp string) (uint64, error) {
	const layout = "2006-01-02T15:04:05Z"
	parsed, err := time.Parse(layout, timestamp)
	if err != nil || parsed.Format(layout) != timestamp || parsed.UnixMilli() < 0 {
		return 0, errors.New("Eligibility timestamp must be canonical UTC seconds.")
	}
	return uint64(parsed.UnixMilli()), nil
}

func nativePRAPIBuildLabels(pull jsontext.Value) []jsontext.Value {
	var labels []jsontext.Value
	if json.Unmarshal(nativePRAPIField(pull, "labels"), &labels) != nil {
		return nil
	}
	var matches []jsontext.Value
	for _, label := range labels {
		if nativePRAPITextIs(nativePRAPIField(label, "name"), "rc-build") {
			matches = append(matches, label)
		}
	}
	return matches
}

func nativePRAPIField(value jsontext.Value, path ...string) jsontext.Value {
	for _, key := range path {
		var object map[string]jsontext.Value
		if value.Kind() != '{' || json.Unmarshal(value, &object) != nil {
			return nil
		}
		value = object[key]
	}
	return value
}

func nativePRAPINumber(value jsontext.Value) uint64 {
	number, ok := nativePRAPIUnsigned(value)
	if !ok || !positiveNativePR(number) {
		return 0
	}
	return number
}

func nativePRAPIText(value jsontext.Value) (string, error) {
	var text string
	if value.Kind() != '"' || json.Unmarshal(value, &text) != nil {
		return "", errInvalidNativePRAPIText
	}
	return text, nil
}

func nativePRAPITextIs(value jsontext.Value, expected string) bool {
	text, err := nativePRAPIText(value)
	return err == nil && text == expected
}

func nativePRAPIUnsigned(value jsontext.Value) (uint64, bool) {
	var number uint64
	if value.Kind() != '0' || json.Unmarshal(value, &number) != nil {
		return 0, false
	}
	return number, true
}

type nativePRCatalogEntry struct {
	id    uint64
	runID uint64
	api   jsontext.Value
}

type nativePRRunIdentity struct {
	id           uint64
	workflowID   uint64
	workflowPath string
	toolingSHA   string
	attempt      uint32
}

type nativePRCatalogSelection struct {
	producer       nativePRRunIdentity
	catalogID      uint64
	inventoryRoute string
	runRoute       string
	catalogRoute   string
	inventory      jsontext.Value
	run            jsontext.Value
	metadata       jsontext.Value
}

// selectNativePRCatalogMetadata freezes the newest trusted native catalog.
// Only unrelated workflows can be skipped; a trusted failure stops search.
func selectNativePRCatalogMetadata(ctx context.Context, api *nativePRMetadataReader, pr uint32) (nativePRCatalogSelection, error) {
	name := fmt.Sprintf("tmt-pr-rc-catalog-v2-pr%d", pr)
	inventoryRoute := "actions/artifacts?name=" + name + "&per_page=100&page=1"
	inventory, err := api.metadata(ctx, inventoryRoute)
	if err != nil {
		return nativePRCatalogSelection{}, err
	}
	entries, err := readNativePRCatalogInventory(inventory, name)
	if err != nil {
		return nativePRCatalogSelection{}, err
	}
	seen := make(map[uint64]bool)
	for _, entry := range entries {
		if seen[entry.runID] {
			continue
		}
		seen[entry.runID] = true
		runRoute := fmt.Sprintf("actions/runs/%d", entry.runID)
		run, err := api.metadata(ctx, runRoute)
		if err != nil {
			return nativePRCatalogSelection{}, err
		}
		producer, err := nativePRRunProducer(run, entry.runID)
		if err != nil {
			return nativePRCatalogSelection{}, err
		}
		if producer.id == 0 {
			continue
		}
		if slices.ContainsFunc(entries, func(other nativePRCatalogEntry) bool {
			return other.runID == entry.runID && other.id != entry.id
		}) {
			return nativePRCatalogSelection{}, errors.New("Newest trusted generation has duplicate catalogs.")
		}
		workflow, err := api.metadata(ctx, fmt.Sprintf("actions/workflows/%d", producer.workflowID))
		if err != nil {
			return nativePRCatalogSelection{}, err
		}
		if nativePRAPINumber(nativePRAPIField(workflow, "id")) != producer.workflowID ||
			!nativePRAPITextIs(nativePRAPIField(workflow, "path"), nativePRWorkflowPath) {
			return nativePRCatalogSelection{}, errors.New("PR producer workflow identity does not match pr-rc.yml.")
		}
		catalogRoute := fmt.Sprintf("actions/artifacts/%d", entry.id)
		metadata, err := api.metadata(ctx, catalogRoute)
		if err != nil {
			return nativePRCatalogSelection{}, err
		}
		if !sameNativePRMetadata(metadata, entry.api) {
			return nativePRCatalogSelection{}, errors.New("Catalog metadata changed during discovery.")
		}
		if err := validateNativePRArtifactMetadata(metadata, name, producer, nativePRCatalogZIPMax); err != nil {
			return nativePRCatalogSelection{}, err
		}
		return nativePRCatalogSelection{
			producer: producer, catalogID: entry.id, inventoryRoute: inventoryRoute, runRoute: runRoute, catalogRoute: catalogRoute,
			inventory: inventory, run: run, metadata: metadata,
		}, nil
	}
	return nativePRCatalogSelection{}, errors.New("No approved PR candidate is available for the current head.")
}

func readNativePRCatalogInventory(inventory jsontext.Value, name string) ([]nativePRCatalogEntry, error) {
	var entries []jsontext.Value
	value := nativePRAPIField(inventory, "artifacts")
	if value.Kind() != '[' || json.Unmarshal(value, &entries) != nil {
		return nil, errors.New("Missing named PR catalog inventory.")
	}
	total, ok := nativePRAPIUnsigned(nativePRAPIField(inventory, "total_count"))
	if !ok || len(entries) > 100 || total != uint64(len(entries)) {
		return nil, errors.New("Named PR catalog inventory is incomplete or excessive.")
	}
	ids, runs := make(map[uint64]bool), make(map[uint64]bool)
	result := make([]nativePRCatalogEntry, 0, len(entries))
	for _, entry := range entries {
		id := nativePRAPINumber(nativePRAPIField(entry, "id"))
		if id == 0 {
			return nil, errInvalidNativePRAPIIdentity
		}
		run := nativePRAPIField(entry, "workflow_run")
		expired := nativePRAPIField(entry, "expired").Kind()
		if ids[id] || !nativePRAPITextIs(nativePRAPIField(entry, "name"), name) ||
			(expired != 't' && expired != 'f') ||
			nativePRAPINumber(nativePRAPIField(run, "repository_id")) != nativePRRepositoryID ||
			nativePRAPINumber(nativePRAPIField(run, "head_repository_id")) != nativePRRepositoryID {
			return nil, errors.New("Ambiguous PR catalog artifact inventory.")
		}
		ids[id] = true
		if nativePRAPINumber(nativePRAPIField(entry, "size_in_bytes")) == 0 {
			return nil, errInvalidNativePRAPIIdentity
		}
		if _, err := nativePRArtifactDigest(entry); err != nil {
			return nil, err
		}
		runID := nativePRAPINumber(nativePRAPIField(run, "id"))
		if runID == 0 {
			return nil, errInvalidNativePRAPIIdentity
		}
		runs[runID] = true
		result = append(result, nativePRCatalogEntry{id: id, runID: runID, api: entry})
	}
	if len(runs) > 8 {
		return nil, errors.New("PR catalog run inventory exceeds its bound.")
	}
	slices.SortStableFunc(result, func(a, b nativePRCatalogEntry) int { return cmp.Compare(b.runID, a.runID) })
	return result, nil
}

func nativePRRunProducer(run jsontext.Value, id uint64) (nativePRRunIdentity, error) {
	if nativePRAPINumber(nativePRAPIField(run, "id")) != id ||
		nativePRAPINumber(nativePRAPIField(run, "repository", "id")) != nativePRRepositoryID ||
		nativePRAPINumber(nativePRAPIField(run, "head_repository", "id")) != nativePRRepositoryID {
		return nativePRRunIdentity{}, errors.New("Producer run repository identity is inconsistent.")
	}
	workflow := nativePRAPINumber(nativePRAPIField(run, "workflow_id"))
	if workflow == 0 {
		return nativePRRunIdentity{}, errInvalidNativePRAPIIdentity
	}
	tooling, err := nativePRAPIText(nativePRAPIField(run, "head_sha"))
	if err != nil {
		return nativePRRunIdentity{}, err
	}
	path, err := nativePRAPIText(nativePRAPIField(run, "path"))
	if err != nil {
		return nativePRRunIdentity{}, err
	}
	attempt := nativePRAPINumber(nativePRAPIField(run, "run_attempt"))
	if attempt == 0 {
		return nativePRRunIdentity{}, errInvalidNativePRAPIIdentity
	}
	if !lowerHexNativePR(tooling, 40) || attempt > 100 {
		return nativePRRunIdentity{}, errors.New("Malformed producer run identity.")
	}
	if workflow != nativePRWorkflowID || path != nativePRWorkflowPath {
		return nativePRRunIdentity{}, nil
	}
	if !nativePRAPITextIs(nativePRAPIField(run, "event"), "workflow_dispatch") ||
		!nativePRAPITextIs(nativePRAPIField(run, "head_branch"), "main") ||
		!nativePRAPITextIs(nativePRAPIField(run, "status"), "completed") ||
		!nativePRAPITextIs(nativePRAPIField(run, "conclusion"), "success") {
		return nativePRRunIdentity{}, errors.New("Newest trusted PR producer is not complete and successful.")
	}
	return nativePRRunIdentity{id: id, workflowID: workflow, workflowPath: path, toolingSHA: tooling, attempt: uint32(attempt)}, nil
}

func validateNativePRArtifactMetadata(value jsontext.Value, name string, producer nativePRRunIdentity, maximum uint64) error {
	if nativePRAPINumber(nativePRAPIField(value, "id")) == 0 {
		return errInvalidNativePRAPIIdentity
	}
	if _, err := nativePRArtifactDigest(value); err != nil {
		return err
	}
	bad := errors.New("Selected PR artifact membership or availability does not match.")
	if !nativePRAPITextIs(nativePRAPIField(value, "name"), name) || nativePRAPIField(value, "expired").Kind() != 'f' {
		return bad
	}
	size := nativePRAPINumber(nativePRAPIField(value, "size_in_bytes"))
	if size == 0 {
		return errInvalidNativePRAPIIdentity
	}
	run := nativePRAPIField(value, "workflow_run")
	if size > maximum || nativePRAPINumber(nativePRAPIField(run, "id")) != producer.id ||
		nativePRAPINumber(nativePRAPIField(run, "repository_id")) != nativePRRepositoryID ||
		nativePRAPINumber(nativePRAPIField(run, "head_repository_id")) != nativePRRepositoryID ||
		!nativePRAPITextIs(nativePRAPIField(run, "head_branch"), "main") ||
		!nativePRAPITextIs(nativePRAPIField(run, "head_sha"), producer.toolingSHA) {
		return bad
	}
	return nil
}

func nativePRArtifactDigest(value jsontext.Value) (string, error) {
	digest, err := nativePRAPIText(nativePRAPIField(value, "digest"))
	if err != nil {
		return "", err
	}
	hex, ok := strings.CutPrefix(digest, "sha256:")
	if !ok || !lowerHexNativePR(hex, 64) {
		return "", errors.New("Actions artifact has no authenticated SHA-256 digest.")
	}
	return hex, nil
}

func sameNativePRMetadata(a, b jsontext.Value) bool {
	a, b = a.Clone(), b.Clone()
	ints, floats := jsontext.CanonicalizeRawInts(false), jsontext.CanonicalizeRawFloats(false)
	return a.Canonicalize(ints, floats) == nil && b.Canonicalize(ints, floats) == nil && bytes.Equal(a, b)
}

// nativePRTargets are native pr_catalog.rs TARGETS; an older catalog may
// also list release.RetiredTarget, which is checked and never selected.
var nativePRTargets = [...]string{
	"aarch64-apple-darwin", "aarch64-unknown-linux-musl", "x86_64-unknown-linux-musl",
}

type nativePRCatalog struct {
	SchemaVersion uint32              `json:"schema_version"`
	Kind          string              `json:"kind"`
	Repository    string              `json:"repository"`
	PR            uint32              `json:"pr"`
	HeadSHA       string              `json:"head_sha"`
	Producer      nativePRProducer    `json:"producer"`
	Eligibility   nativePREligibility `json:"eligibility"`
	PublishedAtMS uint64              `json:"published_at_ms"`
	ExpiresAtMS   uint64              `json:"expires_at_ms"`
	Candidates    []nativePRCandidate `json:"candidates"`
}

type nativePRPayloadSelection struct {
	catalog          nativePRCatalog
	catalogZIPDigest string
	catalogDigest    string
	candidate        nativePRCandidate
	payloadRoute     string
	payloadMetadata  jsontext.Value
}

func selectNativePRPayloadMetadata(ctx context.Context, api *nativePRMetadataReader,
	frozen nativePRCatalogSelection, initial nativePRInitialObservation, pr uint32, target, exact string,
	now func() (uint64, error),
) (nativePRPayloadSelection, error) {
	archive, err := api.zip(ctx, frozen.metadata, nativePRCatalogZIPMax)
	if err != nil {
		return nativePRPayloadSelection{}, err
	}
	raw, err := readNativePRCatalogZIP(archive)
	if err != nil {
		return nativePRPayloadSelection{}, err
	}
	millis, err := now()
	if err != nil {
		return nativePRPayloadSelection{}, err
	}
	catalog, err := parseNativePRCatalog(raw, pr, initial.head, millis)
	if err != nil {
		return nativePRPayloadSelection{}, err
	}
	producer := frozen.producer
	if catalog.Producer.WorkflowID != producer.workflowID || catalog.Producer.WorkflowPath != producer.workflowPath ||
		catalog.Producer.RunID != producer.id || catalog.Producer.RunAttempt != producer.attempt ||
		catalog.Eligibility != initial.epoch {
		return nativePRPayloadSelection{}, errors.New("Catalog producer or eligibility epoch does not match current API evidence.")
	}
	index := slices.IndexFunc(catalog.Candidates, func(candidate nativePRCandidate) bool {
		return candidate.Product == "cli" && candidate.Target == target
	})
	if index < 0 {
		return nativePRPayloadSelection{}, errors.New("Current PR candidate does not contain this product and target.")
	}
	candidate := catalog.Candidates[index]
	if exact != "" && exact != candidate.Version {
		return nativePRPayloadSelection{}, errors.New("Current PR archive does not match the requested exact version.")
	}
	route := fmt.Sprintf("actions/artifacts/%d", candidate.PayloadArtifact.ID)
	metadata, err := api.metadata(ctx, route)
	if err != nil {
		return nativePRPayloadSelection{}, err
	}
	if err := validateNativePRArtifactMetadata(metadata, candidate.PayloadArtifact.Name, producer, nativePRPayloadZIPMax); err != nil {
		return nativePRPayloadSelection{}, err
	}
	digest, err := nativePRArtifactDigest(metadata)
	if err != nil {
		return nativePRPayloadSelection{}, err
	}
	if digest != candidate.PayloadArtifact.ZipSHA256 ||
		nativePRAPINumber(nativePRAPIField(metadata, "size_in_bytes")) != candidate.PayloadArtifact.ZipBytes {
		return nativePRPayloadSelection{}, errors.New("Payload metadata does not match the selected catalog.")
	}
	return nativePRPayloadSelection{
		catalog: catalog, catalogZIPDigest: nativePRDigest(archive), catalogDigest: nativePRDigest(raw),
		candidate: candidate, payloadRoute: route, payloadMetadata: metadata,
	}, nil
}

func (r *nativePRMetadataReader) zip(ctx context.Context, metadata jsontext.Value, maximum int) ([]byte, error) {
	id := nativePRAPINumber(nativePRAPIField(metadata, "id"))
	size := nativePRAPINumber(nativePRAPIField(metadata, "size_in_bytes"))
	if id == 0 || size == 0 {
		return nil, errInvalidNativePRAPIIdentity
	}
	digest, err := nativePRArtifactDigest(metadata)
	if err != nil {
		return nil, err
	}
	if size > uint64(maximum) {
		return nil, errors.New("Actions artifact exceeds its ZIP bound.")
	}
	ctx, cancel := context.WithDeadline(ctx, r.deadline)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	url := fmt.Sprintf("%s/actions/artifacts/%d/zip", nativePRAPIRoot, id)
	body, err := r.getZIP(ctx, url, maximum)
	if err != nil {
		return nil, err
	}
	if uint64(len(body)) != size || nativePRDigest(body) != digest {
		return nil, errors.New("Actions ZIP does not match authenticated artifact metadata.")
	}
	return body, nil
}

func nativePRDigest(body []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(body))
}

func readNativePRCatalogZIP(body []byte) ([]byte, error) {
	bad := errors.New("Invalid Actions catalog ZIP.")
	if len(body) > nativePRCatalogZIPMax {
		return nil, bad
	}
	if err := checkNativePRZIPInventory(body, 1); err != nil {
		return nil, err
	}
	archive, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil || len(archive.File) != 1 {
		return nil, bad
	}
	file := archive.File[0]
	mode := file.Mode()
	if file.Name != "catalog.json" || file.Flags&1 != 0 || !mode.IsRegular() ||
		mode&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 ||
		file.UncompressedSize64 == 0 || file.UncompressedSize64 > nativePRCatalogMax {
		return nil, bad
	}
	reader, err := file.Open()
	if err != nil {
		return nil, bad
	}
	defer reader.Close()
	result, err := io.ReadAll(io.LimitReader(reader, nativePRCatalogMax+1))
	if err != nil || uint64(len(result)) != file.UncompressedSize64 {
		return nil, bad
	}
	return result, nil
}

func checkNativePRZIPInventory(body []byte, expected int) error {
	bad := errors.New("Invalid or excessive Actions ZIP inventory.")
	const eocdSize = 22
	start := max(0, len(body)-eocdSize-math.MaxUint16)
	index := bytes.LastIndex(body[start:], []byte("PK\x05\x06"))
	if index < 0 || expected < 1 || expected > 2 {
		return bad
	}
	end := start + index
	if len(body)-end < eocdSize {
		return bad
	}
	record := body[end : end+eocdSize]
	short := binary.LittleEndian.Uint16
	long := binary.LittleEndian.Uint32
	if short(record[4:]) != 0 || short(record[6:]) != 0 ||
		int(short(record[8:])) != expected || int(short(record[10:])) != expected ||
		eocdSize+int(short(record[20:])) != len(body)-end ||
		uint64(long(record[16:]))+uint64(long(record[12:])) != uint64(end) {
		return bad
	}
	return nil
}

func parseNativePRCatalog(raw []byte, pr uint32, head string, millis uint64) (nativePRCatalog, error) {
	if len(raw) > nativePRCatalogMax {
		return nativePRCatalog{}, errors.New("PR catalog exceeds its bound.")
	}
	var catalog nativePRCatalog
	if kind, err := scanNativePRJSON(raw); err != nil || kind != '{' || !decodeRequiredNativePREvidence(raw, &catalog) {
		return nativePRCatalog{}, errInvalidNativePRJSON
	}
	if err := catalog.Eligibility.validate(); err != nil {
		return nativePRCatalog{}, err
	}
	p := catalog.Producer
	if catalog.SchemaVersion != 2 || catalog.Kind != "tmt-pr-rc-catalog" ||
		(catalog.Repository != "tmt-ninja/tmt" && catalog.Repository != "pj-tmt/tmt") || catalog.PR != pr ||
		catalog.HeadSHA != head || !lowerHexNativePR(head, 40) ||
		p.WorkflowID != nativePRWorkflowID || p.WorkflowPath != nativePRWorkflowPath ||
		!lowerHexNativePR(p.ToolingSHA, 40) || !lowerHexNativePR(p.WorkflowSHA256, 64) ||
		!positiveNativePR(p.RunID) || p.RunAttempt < 1 || p.RunAttempt > 100 ||
		!positiveNativePR(catalog.PublishedAtMS) || !positiveNativePR(catalog.ExpiresAtMS) ||
		catalog.PublishedAtMS > millis || catalog.Eligibility.EnabledAtMS > catalog.PublishedAtMS ||
		catalog.ExpiresAtMS <= millis || catalog.ExpiresAtMS-catalog.PublishedAtMS > nativePRMaxLifetimeMS ||
		len(catalog.Candidates) == 0 || len(catalog.Candidates) > 16 {
		return nativePRCatalog{}, errors.New("PR catalog source, producer or availability evidence does not match.")
	}
	previousProduct, previousTarget := "", ""
	ids := make(map[uint64]bool)
	groups := make(map[string][]nativePRCandidate)
	for _, candidate := range catalog.Candidates {
		if candidate.Product < previousProduct || candidate.Product == previousProduct && candidate.Target <= previousTarget ||
			ids[candidate.PayloadArtifact.ID] {
			return nativePRCatalog{}, errors.New("Duplicate or unordered PR candidate.")
		}
		if err := candidate.validate(pr, head, p); err != nil {
			return nativePRCatalog{}, err
		}
		ids[candidate.PayloadArtifact.ID] = true
		previousProduct, previousTarget = candidate.Product, candidate.Target
		groups[candidate.Product] = append(groups[candidate.Product], candidate)
	}
	for _, group := range groups {
		first := group[0]
		supported := 0
		for _, candidate := range group {
			if candidate.Target != release.RetiredTarget {
				supported++
			}
		}
		if supported != len(nativePRTargets) || len(group) > len(nativePRTargets)+1 || slices.ContainsFunc(group, func(candidate nativePRCandidate) bool {
			return candidate.Version != first.Version || !candidate.ApplicationSchema.equal(first.ApplicationSchema) ||
				candidate.Verification != first.Verification
		}) {
			return nativePRCatalog{}, errors.New("PR product verification does not cover all native targets.")
		}
	}
	return catalog, nil
}

type nativePRFreshObservation struct {
	pull, timeline, inventory, run, catalog, payload jsontext.Value
}

type nativePRPayload struct {
	manifest []byte
	archive  []byte
}

func observeNativePRAdmission(ctx context.Context, api *nativePRMetadataReader, pr uint32,
	initial nativePRInitialObservation, frozen nativePRCatalogSelection, selected nativePRPayloadSelection, apply bool,
) (nativePRPayload, nativePRFreshObservation, error) {
	var payload nativePRPayload
	if apply {
		var err error
		payload, err = downloadNativePRPayload(ctx, api, selected)
		if err != nil {
			return nativePRPayload{}, nativePRFreshObservation{}, err
		}
	}
	fresh, err := readNativePRFreshObservation(ctx, api, pr, initial, frozen, selected)
	if err != nil {
		return nativePRPayload{}, nativePRFreshObservation{}, err
	}
	return payload, fresh, nil
}

func downloadNativePRPayload(ctx context.Context, api *nativePRMetadataReader, selected nativePRPayloadSelection) (nativePRPayload, error) {
	body, err := api.zip(ctx, selected.payloadMetadata, nativePRPayloadZIPMax)
	if err != nil {
		return nativePRPayload{}, err
	}
	candidate := selected.candidate
	payload, err := readNativePRPayloadZIP(body, candidate.DistManifest, candidate.Archive)
	if err != nil {
		return nativePRPayload{}, err
	}
	name, version, err := release.SelectNativeCLIArchive(payload.manifest, candidate.Target)
	if err != nil {
		return nativePRPayload{}, err
	}
	if _, ok := parseExtensionVersion(version); !ok {
		return nativePRPayload{}, errors.New("Native release version is invalid.")
	}
	if name != candidate.Archive.Name || version != candidate.Version {
		return nativePRPayload{}, errors.New("Catalog and native cargo-dist selection disagree.")
	}
	return payload, nil
}

func readNativePRFreshObservation(ctx context.Context, api *nativePRMetadataReader, pr uint32,
	initial nativePRInitialObservation, frozen nativePRCatalogSelection, selected nativePRPayloadSelection,
) (nativePRFreshObservation, error) {
	pull, err := api.metadata(ctx, fmt.Sprintf("pulls/%d", pr))
	if err != nil {
		return nativePRFreshObservation{}, err
	}
	head, err := nativePRPullHead(pull, pr)
	if err != nil {
		return nativePRFreshObservation{}, err
	}
	if head != initial.head {
		return nativePRFreshObservation{}, errors.New("PR head changed before admission.")
	}
	timeline, err := api.metadata(ctx, fmt.Sprintf("issues/%d/timeline?per_page=100&page=1", pr))
	if err != nil {
		return nativePRFreshObservation{}, err
	}
	epoch, err := nativePREligibilityFromAPI(pull, timeline)
	if err != nil {
		return nativePRFreshObservation{}, err
	}
	if epoch != initial.epoch {
		return nativePRFreshObservation{}, errors.New("PR eligibility epoch changed before admission.")
	}
	inventory, err := api.metadata(ctx, frozen.inventoryRoute)
	if err != nil {
		return nativePRFreshObservation{}, err
	}
	if _, err := readNativePRCatalogInventory(inventory, fmt.Sprintf("tmt-pr-rc-catalog-v2-pr%d", pr)); err != nil {
		return nativePRFreshObservation{}, err
	}
	run, err := api.metadata(ctx, frozen.runRoute)
	if err != nil {
		return nativePRFreshObservation{}, err
	}
	catalog, err := api.metadata(ctx, frozen.catalogRoute)
	if err != nil {
		return nativePRFreshObservation{}, err
	}
	payload, err := api.metadata(ctx, selected.payloadRoute)
	if err != nil {
		return nativePRFreshObservation{}, err
	}
	if !sameNativePRMetadata(inventory, frozen.inventory) || !sameNativePRMetadata(run, frozen.run) ||
		!sameNativePRMetadata(catalog, frozen.metadata) || !sameNativePRMetadata(payload, selected.payloadMetadata) {
		return nativePRFreshObservation{}, errors.New("PR candidate changed before its admission snapshot.")
	}
	return nativePRFreshObservation{pull: pull, timeline: timeline, inventory: inventory, run: run, catalog: catalog, payload: payload}, nil
}

func readNativePRPayloadZIP(body []byte, manifest, archive nativePRArchiveMember) (nativePRPayload, error) {
	bad := errors.New("Actions ZIP does not match its fixed member inventory.")
	if len(body) > nativePRPayloadZIPMax {
		return nativePRPayload{}, bad
	}
	if err := checkNativePRZIPInventory(body, 2); err != nil {
		return nativePRPayload{}, err
	}
	decoded, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil || len(decoded.File) != 2 || !nativePRZIPRangesDisjoint(decoded.File, len(body)) {
		return nativePRPayload{}, bad
	}
	var payload nativePRPayload
	for _, file := range decoded.File {
		switch {
		case file.Name == manifest.Name && payload.manifest == nil:
			payload.manifest = readNativePRZIPMember(file, manifest, 4<<20)
		case file.Name == archive.Name && payload.archive == nil:
			payload.archive = readNativePRZIPMember(file, archive, 64<<20)
		default:
			return nativePRPayload{}, bad
		}
	}
	if payload.manifest == nil || payload.archive == nil {
		return nativePRPayload{}, bad
	}
	return payload, nil
}

// Like native zip::ZipArchive::has_overlapping_files, compare nonempty
// compressed ranges before permitting either member to expand.
func nativePRZIPRangesDisjoint(files []*zip.File, size int) bool {
	type span struct{ start, end uint64 }
	var ranges []span
	for _, file := range files {
		if file.CompressedSize64 == 0 {
			continue
		}
		offset, err := file.DataOffset()
		if err != nil || offset < 0 || offset > int64(size) || file.CompressedSize64 > uint64(int64(size)-offset) {
			return false
		}
		current := span{uint64(offset), uint64(offset) + file.CompressedSize64}
		for _, previous := range ranges {
			if previous.start <= current.end && current.start <= previous.end {
				return false
			}
		}
		ranges = append(ranges, current)
	}
	return true
}

func readNativePRZIPMember(file *zip.File, expected nativePRArchiveMember, bound uint64) []byte {
	mode := file.Mode()
	if file.Flags&1 != 0 || !mode.IsRegular() || mode&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 ||
		expected.Bytes == 0 || expected.Bytes > bound || file.UncompressedSize64 != expected.Bytes {
		return nil
	}
	reader, err := file.Open()
	if err != nil {
		return nil
	}
	defer reader.Close()
	contents, err := io.ReadAll(io.LimitReader(reader, int64(expected.Bytes)+1))
	if err != nil || uint64(len(contents)) != expected.Bytes || nativePRDigest(contents) != expected.SHA256 {
		return nil
	}
	return contents
}

type nativePRResolveRequest struct {
	root          home.Root
	pr            uint32
	target, exact string
	apply, optIn  bool
	deadline      time.Time
}

// resolveNativePR composes acquisition and admission for one invocation.
// The resolved evidence has no publication or child environment authority.
func resolveNativePR(ctx context.Context, request nativePRResolveRequest, invocation NativePRSource) (nativePRResolvedAdmission, error) {
	source, err := release.NewNativeActionsSource(invocation.Client, invocation.Lookup)
	if err != nil {
		return nativePRResolvedAdmission{}, err
	}
	alpha, now := source.ReadLatestAlphaManifest, invocation.clock()
	if invocation.alpha != nil {
		alpha = invocation.alpha
	}
	api := newNativePRMetadataReader(source.ReadMetadata, source.ReadArtifactZIP, request.deadline)
	initial, err := readNativePRInitialObservation(ctx, api, request.pr)
	if err != nil {
		return nativePRResolvedAdmission{}, err
	}
	frozen, err := selectNativePRCatalogMetadata(ctx, api, request.pr)
	if err != nil {
		return nativePRResolvedAdmission{}, err
	}
	selected, err := selectNativePRPayloadMetadata(ctx, api, frozen, initial, request.pr, request.target, request.exact, now)
	if err != nil {
		return nativePRResolvedAdmission{}, err
	}
	return resolveNativePRAdmission(ctx, api, request.pr, initial, frozen, selected, request.apply, request.optIn,
		nativePRAdmissionSources{
			alpha: alpha,
			local: func(ctx context.Context) ([]nativePRDatabaseSchema, error) {
				version, err := storage.ReadApplicationSchema(ctx, request.root)
				if err != nil {
					return nil, errUnknownNativePRSchema
				}
				return []nativePRDatabaseSchema{{Domain: "tmt-core-db", Version: version}}, nil
			},
			now: now,
		})
}

type nativePRAdmissionSources struct {
	alpha func(context.Context, string) (release.NativeAlphaManifest, error)
	local func(context.Context) ([]nativePRDatabaseSchema, error)
	now   func() (uint64, error)
}

type nativePRResolvedAdmission struct {
	provenance  nativePRActionsEvidence
	payload     nativePRPayload
	fingerprint string
}

func resolveNativePRAdmission(ctx context.Context, api *nativePRMetadataReader, pr uint32,
	initial nativePRInitialObservation, frozen nativePRCatalogSelection, selected nativePRPayloadSelection,
	apply, optIn bool, source nativePRAdmissionSources,
) (nativePRResolvedAdmission, error) {
	payload, fresh, err := observeNativePRAdmission(ctx, api, pr, initial, frozen, selected, apply)
	if err != nil {
		return nativePRResolvedAdmission{}, err
	}

	ctx, cancel := context.WithDeadline(ctx, api.deadline)
	defer cancel()
	candidate := selected.candidate
	alphaManifest, err := source.alpha(ctx, candidate.Target)
	if err != nil {
		return nativePRResolvedAdmission{}, err
	}
	alpha, err := readNativePRAlphaEvidence(alphaManifest)
	if err != nil {
		return nativePRResolvedAdmission{}, err
	}
	local, err := source.local(ctx)
	if err != nil {
		return nativePRResolvedAdmission{}, err
	}
	if _, err := release.AdmitNativeCLISchemas(
		nativePRSchemaDomains(candidate.ApplicationSchema.Databases), nativePRSchemaDomains(alpha.ApplicationSchema.Databases),
		nativePRSchemaDomains(local), optIn,
	); err != nil {
		return nativePRResolvedAdmission{}, err
	}
	millis, err := source.now()
	if err != nil {
		return nativePRResolvedAdmission{}, err
	}
	provenance := nativePRActionsEvidence{
		Repository: "tmt-ninja/tmt", RepositoryID: nativePRRepositoryID, PR: pr, HeadSHA: initial.head,
		Producer: selected.catalog.Producer, Eligibility: initial.epoch, CatalogArtifactID: frozen.catalogID,
		CatalogZipSHA256: selected.catalogZIPDigest, CatalogSHA256: selected.catalogDigest, Candidate: candidate,
		Admission: nativePRAdmission{
			ObservedAtMS: millis, PublishedAtMS: selected.catalog.PublishedAtMS, ExpiresAtMS: selected.catalog.ExpiresAtMS,
			PullSHA256: nativePRDigest(fresh.pull), TimelineSHA256: nativePRDigest(fresh.timeline),
			InitialPullSHA256: nativePRDigest(initial.pull), InitialTimelineSHA256: nativePRDigest(initial.timeline),
			CatalogInventorySHA256: nativePRDigest(fresh.inventory), ProducerRunSHA256: nativePRDigest(fresh.run),
			CatalogMetadataSHA256: nativePRDigest(fresh.catalog), PayloadMetadataSHA256: nativePRDigest(fresh.payload),
			LatestAlpha: alpha, LocalSchemas: slices.Clone(local), SchemaAheadOptIn: optIn,
		},
	}
	transfer := nativeHandoffRequest{
		Target: candidate.Target, Version: candidate.Version, Archive: candidate.Archive.Name,
		ArchiveSHA256: candidate.Archive.SHA256, Channel: release.NativeChannel(fmt.Sprintf("pr%d", pr)),
	}
	if err := provenance.validateHistorical(transfer); err != nil {
		return nativePRResolvedAdmission{}, err
	}
	if apply {
		if err := provenance.verifyDownloadedManifest(payload.manifest); err != nil {
			return nativePRResolvedAdmission{}, err
		}
	}
	fingerprint, err := provenance.fingerprint()
	if err != nil {
		return nativePRResolvedAdmission{}, err
	}
	return nativePRResolvedAdmission{provenance: provenance, payload: payload, fingerprint: fingerprint}, nil
}

func readNativePRAlphaEvidence(manifest release.NativeAlphaManifest) (nativePRAlphaEvidence, error) {
	schema, err := readNativePRManifestSchema(manifest.Bytes)
	if err != nil {
		return nativePRAlphaEvidence{}, err
	}
	if err := schema.validate("cli", manifest.SourceSHA); err != nil {
		return nativePRAlphaEvidence{}, err
	}
	return nativePRAlphaEvidence{
		ReleaseID: manifest.ReleaseID, Version: manifest.Version, ManifestSHA256: manifest.ManifestSHA256,
		ApplicationSchema: schema,
	}, nil
}

func (e nativePRActionsEvidence) verifyDownloadedManifest(manifest []byte) error {
	schema, err := readNativePRManifestSchema(manifest)
	if errors.Is(err, errInvalidNativePRJSON) {
		return err
	}
	if err != nil || nativePRDigest(manifest) != e.Candidate.DistManifest.SHA256 ||
		!schema.equal(e.Candidate.ApplicationSchema) {
		return errors.New("PR manifest application-schema evidence does not match its provenance.")
	}
	return nil
}

func (e nativePRActionsEvidence) fingerprint() (string, error) {
	// Native release.rs::pr_upgrade_fingerprint serializes this tuple in
	// declaration order. Admission timestamps and digests are excluded.
	wire, err := json.Marshal([]any{e.HeadSHA, e.Producer, e.Eligibility, e.Candidate})
	if err != nil {
		return "", err
	}
	return nativePRDigest(wire), nil
}
