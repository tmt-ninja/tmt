package orchestration

import (
	"encoding/json/jsontext"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const jobRunInputLimit = 8192

type JobRunRequest struct {
	JobID             string                    `json:"jobId"`
	Revision          uint64                    `json:"revision"`
	SlotMs            int64                     `json:"slotMs"`
	ManualOperationID *core.DispatchOperationID `json:"manualOperationId,omitzero"`
}

func DecodeJobRun(data jsontext.Value) (JobRunRequest, bool) {
	var wire struct {
		JobID             string                    `json:"jobId"`
		Revision          uint64                    `json:"revision"`
		SlotMs            *int64                    `json:"slotMs"`
		ManualOperationID *core.DispatchOperationID `json:"manualOperationId"`
		Consent           jsontext.Value            `json:"consent"`
	}
	if len(data) > jobRunInputLimit || data.Kind() != '{' || !readStrict(data, &wire) ||
		!canonicalOrchID(wire.JobID) || wire.Revision == 0 || !core.ValidJSSafeInteger(wire.Revision) ||
		wire.SlotMs == nil || *wire.SlotMs < -core.MaxJSSafeInteger || *wire.SlotMs > core.MaxJSSafeInteger {
		return JobRunRequest{}, false
	}
	consent := string(wire.Consent)
	if consent != "" && consent != "true" && consent != "false" {
		return JobRunRequest{}, false
	}
	if wire.ManualOperationID != nil && (!wire.ManualOperationID.Valid() || consent != "true") {
		return JobRunRequest{}, false
	}
	return JobRunRequest{
		JobID: wire.JobID, Revision: wire.Revision, SlotMs: *wire.SlotMs, ManualOperationID: wire.ManualOperationID,
	}, true
}
