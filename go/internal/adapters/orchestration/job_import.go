package orchestration

import (
	"context"
	"encoding/json/jsontext"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const jobImportLimit = 16 * 1024 * 1024

type JobImportPlan struct {
	SourceID     string
	SourceDigest string
	Jobs         []core.OrchLegacyJob
	Counters     map[core.RoomID]uint64
}

func AdmitJobImportSource(sourceID string) *core.RequestFailure {
	if !canonicalOrchID(sourceID) {
		return invalidJobImportSource()
	}
	return nil
}

func invalidJobImportSource() *core.RequestFailure {
	return &core.RequestFailure{
		Code: "ORCH_INPUT_INVALID", Message: "Expected an exact source UUID, SHA-256 digest and bounded regular legacy jobs file.", Status: 1,
	}
}

func ReadJobImportFile(path, sourceID, expectedDigest string) (JobImportPlan, *core.RequestFailure) {
	if !canonicalOrchID(sourceID) || !validJobDigest(expectedDigest) {
		return JobImportPlan{}, invalidJobImportSource()
	}
	data, err := readOrchFile(path, jobImportLimit)
	if err != nil {
		return JobImportPlan{}, invalidJobImportSource()
	}
	plan, failure := decodeJobImport(data)
	if failure != nil {
		return JobImportPlan{}, failure
	}
	if plan.SourceDigest != expectedDigest {
		return JobImportPlan{}, &core.RequestFailure{
			Code: "ORCH_CONFLICT", Message: "The immutable import source does not match its expected digest.", Status: 5,
		}
	}
	plan.SourceID = sourceID
	return plan, nil
}

type legacyJobWire struct {
	ID       string           `json:"id"`
	RoomID   core.RoomID      `json:"roomId"`
	OwnerID  *core.IdentityID `json:"ownerId"`
	Message  *string          `json:"message"`
	Schedule jsontext.Value   `json:"schedule"`
	Revision uint64           `json:"revision"`
	State    string           `json:"state"`
	Pause    *struct {
		By   *string `json:"by"`
		AtMs *int64  `json:"atMs"`
	} `json:"pause"`
}

func decodeJobImport(data []byte) (JobImportPlan, *core.RequestFailure) {
	var wire struct {
		Version  uint32                  `json:"version"`
		Counters map[core.RoomID]*uint64 `json:"counters"`
		Jobs     []legacyJobWire         `json:"jobs"`
	}
	if !readStrict(data, &wire) || wire.Version != 2 || wire.Counters == nil || wire.Jobs == nil {
		return JobImportPlan{}, InvalidJob()
	}
	counters := make(map[core.RoomID]uint64, len(wire.Counters))
	for room, count := range wire.Counters {
		if !canonicalOrchID(string(room)) || count == nil || !core.ValidJSSafeInteger(*count) {
			return JobImportPlan{}, InvalidJob()
		}
		counters[room] = *count
	}
	seen := make(map[struct {
		room core.RoomID
		cron uint64
	}]bool, len(wire.Jobs))
	jobs := make([]core.OrchLegacyJob, 0, len(wire.Jobs))
	for _, row := range wire.Jobs {
		job, failure := decodeLegacyJob(row)
		if failure != nil {
			return JobImportPlan{}, failure
		}
		key := struct {
			room core.RoomID
			cron uint64
		}{row.RoomID, job.CronID}
		if seen[key] || counters[row.RoomID] < job.CronID {
			return JobImportPlan{}, InvalidJob()
		}
		seen[key] = true
		jobs = append(jobs, job)
	}
	return JobImportPlan{
		SourceDigest: framedOrchDigest("tmt:orchestration:legacy-jobs:v1\x00", data),
		Jobs:         jobs, Counters: counters,
	}, nil
}

func decodeLegacyJob(row legacyJobWire) (core.OrchLegacyJob, *core.RequestFailure) {
	number, prefixed := strings.CutPrefix(row.ID, "c")
	cronID, err := strconv.ParseUint(strings.TrimPrefix(number, "+"), 10, 64)
	schedule, ok := decodeJobSchedule(row.Schedule)
	if err != nil || !prefixed || cronID == 0 || !core.ValidJSSafeInteger(cronID) ||
		!ok || row.Message == nil || row.Revision == 0 || !core.ValidJSSafeInteger(row.Revision) {
		return core.OrchLegacyJob{}, InvalidJob()
	}
	state := "on"
	var pause *core.OrchJobPause
	if row.Pause != nil {
		if row.Pause.By == nil || !validJobAttribution(*row.Pause.By) || row.Pause.AtMs == nil ||
			*row.Pause.AtMs < -core.MaxJSSafeInteger || *row.Pause.AtMs > core.MaxJSSafeInteger {
			return core.OrchLegacyJob{}, InvalidJob()
		}
		state = "paused"
		pause = &core.OrchJobPause{By: *row.Pause.By, AtMs: *row.Pause.AtMs}
	}
	if row.OwnerID == nil {
		if pause == nil {
			return core.OrchLegacyJob{}, InvalidJob()
		}
		state = "no owner"
	}
	if state != row.State {
		return core.OrchLegacyJob{}, InvalidJob()
	}
	candidate := JobCandidate{OwnerID: row.OwnerID, RoomID: &row.RoomID, Message: *row.Message, Schedule: schedule}
	if failure := validateJobCandidate(candidate); failure != nil {
		return core.OrchLegacyJob{}, failure
	}
	return core.OrchLegacyJob{
		Definition: core.OrchJobDefinition{
			OwnerID: candidate.OwnerID, RoomID: candidate.RoomID,
			Message: candidate.Message, Schedule: candidate.Schedule.coreSchedule(), Pause: pause,
		},
		Revision: row.Revision, CronID: cronID,
	}, nil
}

func (plan JobImportPlan) Apply(ctx context.Context, importer ports.OrchJobImporter, atMs int64) (core.OrchJobImportReceipt, *core.RequestFailure) {
	receipt, err := importer.ImportJobs(ctx, core.OrchJobImport{
		SourceID: plan.SourceID, SourceDigest: plan.SourceDigest, AtMs: atMs, Jobs: plan.Jobs, Counters: plan.Counters,
	})
	if err != nil {
		return core.OrchJobImportReceipt{}, jobReadFailure(err)
	}
	return receipt, nil
}

func RecoverJobImport(ctx context.Context, importer ports.OrchJobImporter, sourceID string) (*core.OrchJobImportReceipt, *core.RequestFailure) {
	receipt, err := importer.ReadJobImportReceipt(ctx, sourceID)
	if err != nil {
		return nil, jobReadFailure(err)
	}
	if receipt == nil {
		return nil, &core.RequestFailure{Code: "ORCH_JOB_IMPORT_NOT_FOUND", Message: "No accepted import receipt is recorded for this source.", Status: 3}
	}
	return receipt, nil
}
