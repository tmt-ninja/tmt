package storage

import (
	"context"
	"encoding/hex"
	"encoding/json/v2"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const jobImportMaxBytes = 16 * 1024 * 1024

var _ ports.OrchJobImporter = (*Storage)(nil)

type preparedLegacyJob struct {
	input    core.OrchLegacyJob
	id       string
	schedule string
}

func (s *Storage) ReadJobImportReceipt(ctx context.Context, sourceID string) (*core.OrchJobImportReceipt, error) {
	if !validJobWriteID(&sourceID) {
		return nil, invalidJobWrite()
	}
	var receipt *core.OrchJobImportReceipt
	err := s.transact(ctx, true, func(r records) error {
		var err error
		receipt, err = readJobImportReceipt(r, sourceID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return receipt, nil
}

func readJobImportReceipt(r records, sourceID string) (*core.OrchJobImportReceipt, error) {
	var digest string
	var document []byte
	err := r.one(`SELECT source_digest,CASE WHEN length(CAST(receipt AS BLOB))<=?2 THEN receipt END
		FROM orchestration_job_imports WHERE source_id=?1`, sourceID, jobImportMaxBytes).Scan(&digest, &document)
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var receipt core.OrchJobImportReceipt
	if err := json.Unmarshal(document, &receipt, json.RejectUnknownMembers(true)); err != nil ||
		receipt.SourceID != sourceID || receipt.SourceDigest != digest || !validJobImportDigest(digest) ||
		receipt.Jobs == nil || receipt.Counters == nil {
		return nil, errInvalidOrchRow
	}
	return &receipt, nil
}

func (s *Storage) ImportJobs(ctx context.Context, input core.OrchJobImport) (core.OrchJobImportReceipt, error) {
	counters := slices.Sorted(maps.Keys(input.Counters))
	jobs, err := prepareJobImport(input, counters)
	if err != nil {
		return core.OrchJobImportReceipt{}, err
	}
	var result core.OrchJobImportReceipt
	err = s.transact(ctx, false, func(r records) error {
		previous, err := readJobImportReceipt(r, input.SourceID)
		if err != nil {
			return err
		}
		if previous != nil {
			if previous.SourceDigest != input.SourceDigest {
				return jobWriteConflict()
			}
			result = *previous
			return nil
		}
		result, err = recordJobImport(r, input, jobs, counters)
		return err
	})
	if err != nil {
		return core.OrchJobImportReceipt{}, err
	}
	return result, nil
}

// Calendar parsing and ID allocation happen before the writer. The caller owns
// the immutable source and the digest of its admitted bytes.
func prepareJobImport(input core.OrchJobImport, counters []core.RoomID) ([]preparedLegacyJob, error) {
	if !validJobWriteID(&input.SourceID) || !validJobImportDigest(input.SourceDigest) || !jobWriteTime(input.AtMs) {
		return nil, invalidJobWrite()
	}
	for _, room := range counters {
		if !validJobWriteID(&room) || !core.ValidJSSafeInteger(input.Counters[room]) {
			return nil, invalidJobWrite()
		}
	}
	keys := make(map[core.OrchJobLegacy]struct{}, len(input.Jobs))
	jobs := make([]preparedLegacyJob, 0, len(input.Jobs))
	for _, candidate := range input.Jobs {
		d := candidate.Definition
		if d.RoomID == nil || d.Title != nil || !validJobWriteDefinition(d) || !safeTime(candidate.Revision) ||
			!safeTime(candidate.CronID) || input.Counters[*d.RoomID] < candidate.CronID {
			return nil, invalidJobWrite()
		}
		key := core.OrchJobLegacy{RoomID: string(*d.RoomID), CronID: candidate.CronID}
		if _, duplicate := keys[key]; duplicate {
			return nil, invalidJobWrite()
		}
		keys[key] = struct{}{}
		schedule, err := encodeJobWriteSchedule(d.Schedule)
		if err != nil {
			return nil, err
		}
		id, err := newStorageUUID()
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, preparedLegacyJob{input: candidate, id: id, schedule: schedule})
	}
	return jobs, nil
}

func validJobImportDigest(digest string) bool {
	if len(digest) != 64 || strings.ToLower(digest) != digest {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}

func recordJobImport(r records, input core.OrchJobImport, jobs []preparedLegacyJob, rooms []core.RoomID) (core.OrchJobImportReceipt, error) {
	var receipt core.OrchJobImportReceipt
	for _, room := range rooms {
		var exists bool
		if err := r.one("SELECT EXISTS(SELECT 1 FROM orchestration_job_legacy_counters WHERE room_id=?)", room).Scan(&exists); err != nil {
			return receipt, err
		}
		if exists {
			return receipt, jobWriteConflict()
		}
	}
	receipt = core.OrchJobImportReceipt{
		SourceID: input.SourceID, SourceDigest: input.SourceDigest,
		Jobs: make([]core.OrchJobImportRef, 0, len(jobs)), Counters: make(map[core.RoomID]uint64, len(rooms)),
	}
	for _, candidate := range jobs {
		ref, err := recordLegacyJob(r, candidate, input.AtMs)
		if err != nil {
			return receipt, err
		}
		receipt.Jobs = append(receipt.Jobs, ref)
	}
	for _, room := range rooms {
		counter := input.Counters[room]
		if _, err := r.exec("INSERT INTO orchestration_job_legacy_counters(room_id,last_id) VALUES(?,?)", room, counter); err != nil {
			return receipt, err
		}
		receipt.Counters[room] = counter
	}
	encoded, err := json.Marshal(receipt, json.Deterministic(true))
	if err != nil {
		return receipt, err
	}
	if len(encoded) > jobImportMaxBytes {
		return receipt, jobWriteLimit()
	}
	if _, err := r.exec("INSERT INTO orchestration_job_imports(source_id,source_digest,receipt) VALUES(?,?,?)",
		input.SourceID, input.SourceDigest, string(encoded)); err != nil {
		return receipt, err
	}
	return receipt, advanceJobConfiguration(r)
}

func recordLegacyJob(r records, candidate preparedLegacyJob, now int64) (core.OrchJobImportRef, error) {
	definition := candidate.input.Definition
	active, err := jobOwnerActive(r, definition.OwnerID)
	if err != nil {
		return core.OrchJobImportRef{}, err
	}
	if !active {
		if definition.Pause == nil {
			definition.Pause = &core.OrchJobPause{By: string(*definition.OwnerID), AtMs: now}
		}
		definition.OwnerID = nil
	}
	legacy := core.OrchJobLegacy{RoomID: string(*definition.RoomID), CronID: candidate.input.CronID}
	number, err := insertJobDefinition(r, definition, candidate.id, candidate.schedule, candidate.input.Revision, &legacy)
	if err != nil {
		return core.OrchJobImportRef{}, err
	}
	return core.OrchJobImportRef{RoomID: *definition.RoomID, CronID: legacy.CronID,
		JobID: candidate.id, DisplayID: "j" + strconv.FormatUint(number, 10)}, nil
}
