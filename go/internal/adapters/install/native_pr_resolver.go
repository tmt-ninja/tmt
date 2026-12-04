package install

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

const (
	nativePRAPIRoot       = "https://api.github.com/repos/tmt-ninja/tmt"
	nativePRRepositoryID  = 1118285740
	nativePRMetadataLimit = 2 << 20
	nativePRRequestLimit  = 32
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
	var number uint64
	if value.Kind() != '0' || json.Unmarshal(value, &number) != nil || !positiveNativePR(number) {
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
