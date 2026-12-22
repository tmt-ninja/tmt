package core

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"strconv"
)

const OrchJobObservationMs = 5 * 60 * 1000
const OrchWakeSpacingMs = 1000

type OrchJobRunInput struct {
	JobID             string
	Revision          uint64
	SlotMs            int64
	ManualOperationID *DispatchOperationID
	Originator        Originator
	// Actor must be admitted to the job for a manual run; scheduled slots run
	// without one.
	Actor         *JobActor
	RetentionDays uint64
}

type OrchJobRunOutcome string

const (
	OrchJobRunPaused   OrchJobRunOutcome = "paused"
	OrchJobRunHeld     OrchJobRunOutcome = "held"
	OrchJobRunWaiting  OrchJobRunOutcome = "waiting"
	OrchJobRunAccepted OrchJobRunOutcome = "accepted"
)

func (o OrchJobRunOutcome) Valid() bool {
	switch o {
	case OrchJobRunPaused, OrchJobRunHeld, OrchJobRunWaiting, OrchJobRunAccepted:
		return true
	default:
		return false
	}
}

type OrchJobRunResult struct {
	Outcome           OrchJobRunOutcome
	NextAdmissionAtMs *uint64
	SlotMs            *int64
	JournalID         *uint64
	Acceptance        *OrchJobRunAcceptance
}

type OrchJobRunAcceptance struct {
	RunID   uint64
	Receipt DispatchReceipt
	Created bool
	Wake    *OrchJobRunWake
}

type OrchJobRunWake struct {
	SenderName string
	Message    string
}

// OrchJobOperationID keys a scheduled slot independently of the job revision.
// Adopted jobs keep the original room and c-number domain.
func OrchJobOperationID(job OrchJob, slotMs int64) DispatchOperationID {
	var domain string
	var fields []string
	if job.Legacy == nil {
		domain = "tmt-agent-job-slot-v1\x00"
		fields = []string{job.ID}
	} else {
		domain = "tmt-squad-cron-slot-v1\x00"
		fields = []string{job.Legacy.RoomID, "c" + strconv.FormatUint(job.Legacy.CronID, 10)}
	}
	hash := sha256.New()
	hash.Write([]byte(domain))
	for _, field := range fields {
		hash.Write(binary.BigEndian.AppendUint64(nil, uint64(len(field))))
		hash.Write([]byte(field))
	}
	hash.Write(binary.BigEndian.AppendUint64(nil, uint64(slotMs)))
	id := hash.Sum(nil)[:16]
	id[6] = id[6]&0x0f | 0x80
	id[8] = id[8]&0x3f | 0x80
	return DispatchOperationID(fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:]))
}
