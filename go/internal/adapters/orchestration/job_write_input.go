package orchestration

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

type JobCandidate struct {
	OwnerID      *core.IdentityID `json:"ownerIdentityId"`
	RoomID       *core.RoomID     `json:"squadRoomId"`
	Title        *string          `json:"title"`
	Message      string           `json:"message"`
	Schedule     jobSchedule      `json:"schedule"`
	Priority     string           `json:"priority,omitempty"`
	LowMaxWaitMs *uint64          `json:"lowMaxWaitMs,omitzero"`
	// Kind is empty for a message job, so its document is unchanged.
	Kind  core.OrchJobKind `json:"kind,omitempty"`
	Check *jobCheck        `json:"check,omitzero"`
}

func ReadJobCandidateFile(path string, maximum int) (JobCandidate, *core.RequestFailure) {
	data, err := readOrchFile(path, maximum)
	if err != nil {
		return JobCandidate{}, &core.RequestFailure{Code: "ORCH_INPUT_INVALID", Message: "Could not read a bounded regular job definition file.", Status: 1}
	}
	candidate, ok := decodeJobCandidate(data, func(probe string) ([]byte, error) {
		if !filepath.IsAbs(probe) {
			probe = filepath.Join(filepath.Dir(path), probe)
		}
		return readOrchFile(probe, core.MaxCheckCodeBytes)
	})
	if !ok {
		return JobCandidate{}, &core.RequestFailure{Code: "ORCH_INPUT_INVALID", Message: "Invalid job definition JSON.", Status: 1}
	}
	return candidate, validateJobCheck(candidate)
}

// DecodeJobCandidate reads a definition that carries its probe's code. Only a
// local definition file may name a probe file.
func DecodeJobCandidate(data []byte) (JobCandidate, bool) { return decodeJobCandidate(data, nil) }

func decodeJobCandidate(data []byte, readProbe func(string) ([]byte, error)) (JobCandidate, bool) {
	var wire struct {
		OwnerID      *core.IdentityID  `json:"ownerIdentityId"`
		RoomID       *core.RoomID      `json:"squadRoomId"`
		Title        *string           `json:"title"`
		Message      *string           `json:"message"`
		Schedule     jsontext.Value    `json:"schedule"`
		Priority     jsontext.Value    `json:"priority"`
		LowMaxWaitMs *uint64           `json:"lowMaxWaitMs"`
		Kind         *core.OrchJobKind `json:"kind"`
		Check        jsontext.Value    `json:"check"`
	}
	if !readStrict(data, &wire) || wire.Message == nil {
		return JobCandidate{}, false
	}
	var priority string
	if len(wire.Priority) != 0 && (!readStrict(wire.Priority, &priority) || priority == "") {
		return JobCandidate{}, false
	}
	if !core.ValidJobPriority(priority, wire.LowMaxWaitMs) {
		return JobCandidate{}, false
	}
	kind := core.OrchJobMessage
	if wire.Kind != nil {
		kind = *wire.Kind
	}
	var check *jobCheck
	switch {
	case kind == core.OrchJobMessage && len(wire.Check) == 0:
	case kind == core.OrchJobChecks:
		var ok bool
		if check, ok = decodeJobCheck(wire.Check, readProbe); !ok {
			return JobCandidate{}, false
		}
	default:
		return JobCandidate{}, false
	}
	schedule, ok := decodeJobSchedule(wire.Schedule)
	return JobCandidate{Kind: checkKind((*core.JobCheck)(check)), Check: check,
		OwnerID: wire.OwnerID, RoomID: wire.RoomID, Title: wire.Title, Message: *wire.Message,
		Schedule: schedule, Priority: priority, LowMaxWaitMs: wire.LowMaxWaitMs}, ok
}

func decodeJobSchedule(data jsontext.Value) (jobSchedule, bool) {
	var tag struct {
		Kind core.OrchJobScheduleKind `json:"kind"`
		Zone *string                  `json:"zone"`
	}
	if json.Unmarshal(data, &tag) != nil || tag.Zone == nil {
		return jobSchedule{}, false
	}
	schedule := jobSchedule{Kind: tag.Kind, Zone: *tag.Zone}
	switch tag.Kind {
	case core.OrchJobEvery:
		var every struct {
			Kind     core.OrchJobScheduleKind `json:"kind"`
			Zone     string                   `json:"zone"`
			Seconds  *int64                   `json:"seconds"`
			AnchorMs *int64                   `json:"anchorMs"`
			From     *string                  `json:"from"`
		}
		if !readStrict(data, &every) || every.Seconds == nil || every.AnchorMs == nil {
			return jobSchedule{}, false
		}
		schedule.Seconds, schedule.AnchorMs, schedule.From = every.Seconds, every.AnchorMs, &every.From
	case core.OrchJobAt:
		var at struct {
			Kind core.OrchJobScheduleKind `json:"kind"`
			Zone string                   `json:"zone"`
			At   *string                  `json:"at"`
			On   *string                  `json:"on"`
		}
		if !readStrict(data, &at) || at.At == nil {
			return jobSchedule{}, false
		}
		schedule.At, schedule.On = *at.At, &at.On
	case core.OrchJobCron:
		var cron struct {
			Kind       core.OrchJobScheduleKind `json:"kind"`
			Zone       string                   `json:"zone"`
			Expression *string                  `json:"expression"`
		}
		if !readStrict(data, &cron) || cron.Expression == nil {
			return jobSchedule{}, false
		}
		schedule.Expression = *cron.Expression
	default:
		return jobSchedule{}, false
	}
	return schedule, true
}

type JobMutationKind string

const (
	JobAdd      JobMutationKind = "job.add"
	JobAddSquad JobMutationKind = "job.addSquad"
	JobSet      JobMutationKind = "job.set"
	JobPause    JobMutationKind = "job.pause"
	JobResume   JobMutationKind = "job.resume"
	JobRemove   JobMutationKind = "job.rm"
)

type JobMutation struct {
	Kind      JobMutationKind
	Candidate *JobCandidate
	JobID     string
	Revision  uint64
	By        string
	PausedBy  *string
}

func (m JobMutation) MarshalJSON() ([]byte, error) {
	wire := struct {
		Kind      JobMutationKind `json:"kind"`
		JobID     string          `json:"jobId,omitempty"`
		Revision  uint64          `json:"revision,omitzero"`
		Candidate *JobCandidate   `json:"candidate,omitzero"`
		PausedBy  **string        `json:"pausedBy,omitzero"`
		By        string          `json:"by,omitempty"`
	}{Kind: m.Kind, JobID: m.JobID, Revision: m.Revision, Candidate: m.Candidate, By: m.By}
	if m.Kind == JobAddSquad {
		wire.PausedBy = &m.PausedBy
	}
	return json.Marshal(wire)
}

func decodeJobMutation(data jsontext.Value) (JobMutation, bool) {
	var wire struct {
		Kind      JobMutationKind `json:"kind"`
		Candidate jsontext.Value  `json:"candidate"`
		JobID     jsontext.Value  `json:"jobId"`
		Revision  jsontext.Value  `json:"revision"`
		By        jsontext.Value  `json:"by"`
		PausedBy  jsontext.Value  `json:"pausedBy"`
	}
	if data.Kind() != '{' || !readStrict(data, &wire) {
		return JobMutation{}, false
	}
	m := JobMutation{Kind: wire.Kind}
	switch m.Kind {
	case JobAdd, JobAddSquad, JobSet:
		candidate, ok := DecodeJobCandidate(wire.Candidate)
		if !ok {
			return JobMutation{}, false
		}
		m.Candidate = &candidate
	default:
		if len(wire.Candidate) != 0 {
			return JobMutation{}, false
		}
	}
	switch m.Kind {
	case JobSet, JobPause, JobResume, JobRemove:
		if wire.JobID.Kind() != '"' || wire.Revision.Kind() != '0' ||
			!readStrict(wire.JobID, &m.JobID) || !readStrict(wire.Revision, &m.Revision) {
			return JobMutation{}, false
		}
	default:
		if len(wire.JobID) != 0 || len(wire.Revision) != 0 {
			return JobMutation{}, false
		}
	}
	if m.Kind == JobPause {
		if wire.By.Kind() != '"' || !readStrict(wire.By, &m.By) {
			return JobMutation{}, false
		}
	} else if len(wire.By) != 0 {
		return JobMutation{}, false
	}
	if len(wire.PausedBy) != 0 && (m.Kind != JobAddSquad || !readStrict(wire.PausedBy, &m.PausedBy)) {
		return JobMutation{}, false
	}
	return m, true
}

func (m JobMutation) validate() *core.RequestFailure {
	switch m.Kind {
	case JobAdd, JobAddSquad, JobSet:
		if m.Candidate == nil {
			return InvalidJob()
		}
	case JobPause, JobResume, JobRemove:
	default:
		return InvalidJob()
	}
	if m.Kind != JobAdd && m.Kind != JobAddSquad &&
		(!canonicalOrchID(m.JobID) || m.Revision == 0 || m.Revision >= core.MaxJSSafeInteger) {
		return InvalidJob()
	}
	if m.Kind == JobAddSquad && (m.Candidate.RoomID == nil || m.PausedBy != nil && !validJobAttribution(*m.PausedBy)) ||
		m.Kind == JobPause && !validJobAttribution(m.By) {
		return InvalidJob()
	}
	if m.Kind == JobAddSquad && m.Candidate.Check != nil {
		return InvalidJob()
	}
	if m.Candidate != nil {
		return validateJobCandidate(*m.Candidate)
	}
	return nil
}

func validateJobCandidate(c JobCandidate) *core.RequestFailure {
	if !core.ValidJobPriority(c.Priority, c.LowMaxWaitMs) || (c.OwnerID != nil && !canonicalOrchID(string(*c.OwnerID))) ||
		(c.RoomID != nil && !canonicalOrchID(string(*c.RoomID))) || !validOrchLabel(c.Title, 200) ||
		strings.TrimSpace(c.Message) == "" || !core.ValidExchangeText(c.Message) || len(c.Schedule.Zone) > 128 {
		return InvalidJob()
	}
	if failure := validateJobCheck(c); failure != nil {
		return failure
	}
	_, failure := parseJobCalendar(c.Schedule)
	return failure
}

func validJobAttribution(value string) bool {
	return value != "" && len(value) <= 128 && utf8.ValidString(value) && !strings.ContainsFunc(value, unicode.IsControl)
}

type JobWriteInput struct {
	Mutation JobMutation
	Apply    *JobApplyConsent
}

type JobApplyConsent struct {
	Revision uint64
	AtMs     uint64
	Digest   string
}

func DecodeJobWrite(data jsontext.Value) (JobWriteInput, bool) {
	raw, apply, ok := decodeOrchWriteEnvelope(data)
	if !ok {
		return JobWriteInput{}, false
	}
	mutation, ok := decodeJobMutation(raw)
	if !ok || mutation.validate() != nil {
		return JobWriteInput{}, false
	}
	return JobWriteInput{Mutation: mutation, Apply: apply}, true
}

func decodeOrchWriteEnvelope(data jsontext.Value) (jsontext.Value, *JobApplyConsent, bool) {
	var wire struct {
		Phase    string         `json:"phase"`
		Mutation jsontext.Value `json:"mutation"`
		Revision jsontext.Value `json:"expectedConfigurationRevision"`
		AtMs     jsontext.Value `json:"previewAtMs"`
		Digest   jsontext.Value `json:"previewDigest"`
		Consent  jsontext.Value `json:"consent"`
	}
	if data.Kind() != '{' || !readStrict(data, &wire) {
		return nil, nil, false
	}
	switch wire.Phase {
	case "preview":
		return wire.Mutation, nil, len(wire.Revision)+len(wire.AtMs)+len(wire.Digest)+len(wire.Consent) == 0
	case "apply":
		var approved JobApplyConsent
		if !bytes.Equal(wire.Consent, []byte("true")) || wire.Revision.Kind() != '0' ||
			!readStrict(wire.Revision, &approved.Revision) || !core.ValidJSSafeInteger(approved.Revision) ||
			wire.AtMs.Kind() != '0' || !readStrict(wire.AtMs, &approved.AtMs) ||
			approved.AtMs == 0 || !core.ValidJSSafeInteger(approved.AtMs) ||
			wire.Digest.Kind() != '"' || !readStrict(wire.Digest, &approved.Digest) || !validJobDigest(approved.Digest) {
			return nil, nil, false
		}
		return wire.Mutation, &approved, true
	default:
		return nil, nil, false
	}
}

func validJobDigest(digest string) bool {
	return len(digest) == sha256.Size*2 && !strings.ContainsFunc(digest, func(r rune) bool {
		return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f')
	})
}

// Native preserves the preview fields' insertion order and hashes the
// resulting compact UTF-8 document with an explicit length frame.
func jobPreviewDigest(preview any) (string, error) {
	data, err := json.Marshal(preview)
	if err != nil {
		return "", err
	}
	return framedOrchDigest("tmt-orchestration-job-preview-v1", data), nil
}

func framedOrchDigest(domain string, data []byte) string {
	digest := sha256.New()
	digest.Write([]byte(domain))
	digest.Write(binary.BigEndian.AppendUint64(nil, uint64(len(data))))
	digest.Write(data)
	return hex.EncodeToString(digest.Sum(nil))
}
