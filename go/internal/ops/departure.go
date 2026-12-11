package ops

import (
	"strconv"
	"time"
)

// Pausing a departing member's squad timers (cron_service.rs
// with_departure_pause over canonical.rs). Until the cron port (S6) this
// reads only what a pause needs; schedules are not decoded here.

type departingJob struct {
	jobID, id, roomID, ownerID string
	revision                   uint64
	paused                     bool
}

func cronMalformed() *SquadError {
	return unavailable("Core returned an invalid canonical job projection.")
}

func cronRead(core *Core, input *Object, deadline time.Time) (any, *SquadError) {
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return nil, unavailable("The bounded timer projection did not finish; reload to observe current state.")
	}
	return core.apiRequest(Obj("version", Num(1), "operation", "orchestration.read", "input", input), remaining)
}

func decodeDepartingJob(row any) (departingJob, *SquadError) {
	jobID, ok := Str(Path(row, "jobId"))
	if !ok || !uuidLike(jobID) {
		return departingJob{}, cronMalformed()
	}
	room, ok := Str(Path(row, "legacy", "roomId"))
	if !ok || !uuidLike(room) {
		return departingJob{}, cronMalformed()
	}
	number, ok := U64(Path(row, "legacy", "cronId"))
	if !ok || number == 0 {
		return departingJob{}, cronMalformed()
	}
	definition := Path(row, "definition")
	squadRoom, _ := Str(Path(definition, "squadRoomId"))
	revision, revisionOK := U64(Path(row, "revision"))
	_, messageOK := Str(Path(definition, "message"))
	if squadRoom != room || !revisionOK || !messageOK || revision == 0 {
		return departingJob{}, cronMalformed()
	}
	job := departingJob{jobID: jobID, id: "c" + strconv.FormatUint(number, 10), roomID: room, revision: revision}
	if owner := Path(definition, "ownerIdentityId"); owner != nil {
		if job.ownerID, ok = Str(owner); !ok {
			return departingJob{}, cronMalformed()
		}
	}
	if pause := Path(definition, "pause"); pause != nil {
		_, byOK := Str(Path(pause, "by"))
		if _, atOK := I64(Path(pause, "atMs")); !byOK || !atOK {
			return departingJob{}, cronMalformed()
		}
		job.paused = true
	}
	return job, nil
}

// roomJobs lists the room's legacy squad timers, as canonical.rs list.
func roomJobs(core *Core, room string) ([]departingJob, *SquadError) {
	deadline := time.Now().Add(15 * time.Second)
	var cursor any
	seenCursors := map[string]bool{}
	seenIDs := map[string]bool{}
	bytes := 0
	tooLarge := func() *SquadError {
		return newError("SQUAD_CRON_STORE_INVALID", "The projected timers exceed 16 MiB; select a squad to narrow the read.")
	}
	var jobs []departingJob
	for {
		document, err := cronRead(core, Obj("view", "jobs", "squadRoomId", room, "limit", Num(128), "cursor", cursor), deadline)
		if err != nil {
			return nil, err
		}
		rows, ok := Arr(Path(document, "jobs"))
		if Encode(Path(document, "schemaVersion")) != "1" || !ok || len(rows) > 128 {
			return nil, cronMalformed()
		}
		for _, row := range rows {
			if bytes += len(Encode(row)); bytes > 16<<20 {
				return nil, tooLarge()
			}
			id, ok := Str(Path(row, "jobId"))
			if !ok || !uuidLike(id) || seenIDs[id] {
				return nil, cronMalformed()
			}
			seenIDs[id] = true
			if Path(row, "legacy") == nil {
				continue
			}
			shown, err := cronRead(core, Obj("view", "job", "jobId", id), deadline)
			if err != nil {
				return nil, err
			}
			if shownID, _ := Str(Path(shown, "job", "jobId")); Encode(Path(shown, "schemaVersion")) != "1" || shownID != id {
				return nil, cronMalformed()
			}
			job, err := decodeDepartingJob(Path(shown, "job"))
			if err != nil {
				return nil, err
			}
			if job.roomID != room {
				return nil, cronMalformed()
			}
			if bytes += len(Encode(Path(shown, "job"))); bytes > 16<<20 {
				return nil, tooLarge()
			}
			jobs = append(jobs, job)
		}
		cursor = Path(document, "nextCursor")
		if cursor == nil {
			break
		}
		token, ok := Str(cursor)
		if !ok || token == "" || len(token) > 512 || len(rows) == 0 || seenCursors[token] {
			return nil, cronMalformed()
		}
		seenCursors[token] = true
	}
	return jobs, nil
}

// pauseJob previews and applies one job.pause, checking both answers.
func pauseJob(core *Core, job departingJob, by string) *SquadError {
	mutation := Obj("kind", "job.pause", "jobId", job.jobID, "revision", Num(job.revision), "by", by)
	preview, err := core.API("orchestration.write", Obj("phase", "preview", "mutation", mutation))
	if err != nil {
		return err
	}
	consent, _ := Path(preview, "requiresConsent").(bool)
	_, revisionOK := U64(Path(preview, "configurationRevision"))
	_, atOK := U64(Path(preview, "previewAtMs"))
	_, digestOK := Str(Path(preview, "previewDigest"))
	if Encode(Path(preview, "schemaVersion")) != "1" || !Equal(Path(preview, "mutation"), mutation) || !consent || !revisionOK || !atOK || !digestOK {
		return cronMalformed()
	}
	applied, err := core.API("orchestration.write", Obj("phase", "apply", "mutation", Path(preview, "mutation"),
		"expectedConfigurationRevision", Path(preview, "configurationRevision"), "previewAtMs", Path(preview, "previewAtMs"),
		"previewDigest", Path(preview, "previewDigest"), "consent", true))
	if err != nil {
		return err
	}
	needsConsent, consentOK := Path(applied, "requiresConsent").(bool)
	_, changedOK := Path(applied, "changed").(bool)
	_, removedOK := Path(applied, "removed").(bool)
	if Encode(Path(applied, "schemaVersion")) != "1" || !Equal(Path(applied, "preview"), preview) || !consentOK || needsConsent || !changedOK || !removedOK {
		return cronMalformed()
	}
	return nil
}

// withDeparturePause pauses the member's running timers in the room, runs
// leave, then pauses again to catch a job added meanwhile.
func withDeparturePause(core *Core, room, identity string, leave func() (any, *SquadError)) ([]any, any, *SquadError, *SquadError) {
	pause := func() ([]any, *SquadError) {
		jobs, err := roomJobs(core, room)
		if err != nil {
			return nil, err
		}
		paused := []any{}
		for _, job := range jobs {
			if job.ownerID == identity && !job.paused {
				if err := pauseJob(core, job, identity); err != nil {
					return nil, err
				}
				paused = append(paused, job.id)
			}
		}
		return paused, nil
	}
	paused, err := pause()
	if err != nil {
		return nil, nil, nil, err
	}
	result, leaveErr := leave()
	pause()
	return paused, result, leaveErr, nil
}
