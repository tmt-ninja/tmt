package install

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

const (
	nativePRAPIRoot       = "https://api.github.com/repos/tmt-ninja/tmt"
	nativePRRepositoryID  = 1118285740
	nativePRMetadataLimit = 2 << 20
	nativePRRequestLimit  = 32
	nativePRWorkflowID    = 380603134
	nativePRWorkflowPath  = ".github/workflows/pr-rc.yml"
	nativePRCatalogZIPMax = 2 << 20
)

type nativePRMetadataGET func(ctx context.Context, url, accept string, limit int) (body []byte, link string, err error)

type nativePRMetadataReader struct {
	get       nativePRMetadataGET
	deadline  time.Time
	requests  int
	remaining int
}

func newNativePRMetadataReader(get nativePRMetadataGET, deadline time.Time) *nativePRMetadataReader {
	return &nativePRMetadataReader{get: get, deadline: deadline, remaining: nativePRMetadataLimit}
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
