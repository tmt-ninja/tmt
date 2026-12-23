package orchestration

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/jobcalendar"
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
		message := "Could not read the job file. Check that it exists, is a plain file and is not too large."
		if errors.Is(err, fs.ErrNotExist) {
			message = "Cannot read " + path + ": there is no such file."
		}
		return JobCandidate{}, &core.RequestFailure{Code: "ORCH_INPUT_INVALID", Message: message, Status: 1}
	}
	candidate, err := decodeJobCandidate(data, func(probe string) ([]byte, error) {
		if !filepath.IsAbs(probe) {
			probe = filepath.Join(filepath.Dir(path), probe)
		}
		return readOrchFile(probe, core.MaxCheckCodeBytes)
	})
	if err != nil {
		failure := &core.RequestFailure{Code: "ORCH_INPUT_INVALID", Status: 1,
			Message: "The job file needs a change: " + err.Error() + " For an example: tmt orch job add --help"}
		errors.As(err, &failure.Input)
		return JobCandidate{}, failure
	}
	return candidate, validateJobCandidate(candidate)
}

// DecodeJobCandidate reads a definition that carries its probe's code. Only a
// local definition file may name a probe file.
func DecodeJobCandidate(data []byte) (JobCandidate, bool) {
	candidate, err := decodeJobCandidate(data, nil)
	return candidate, err == nil
}

func decodeJobCandidate(data []byte, readProbe func(string) ([]byte, error)) (JobCandidate, error) {
	if err := candidateSyntax(data); err != nil {
		return JobCandidate{}, err
	}
	if jsontext.Value(data).Kind() != '{' {
		return JobCandidate{}, core.OrchFieldInvalid("the file", "must be a JSON object")
	}
	wire, err := candidateObject(data, "", "ownerIdentityId", "squadRoomId", "title", "message", "schedule",
		"priority", "lowMaxWaitMs", "kind", "check")
	if err != nil {
		return JobCandidate{}, err
	}
	candidate := JobCandidate{}
	if err := candidateValue(wire["message"], "message", "a string", &candidate.Message); err != nil {
		return JobCandidate{}, err
	}
	kind := core.OrchJobMessage
	for _, member := range []struct {
		name, kind string
		out        any
	}{
		{"ownerIdentityId", "an agent ID or null", &candidate.OwnerID},
		{"squadRoomId", "a squad's room ID or null", &candidate.RoomID},
		{"title", "a string or null", &candidate.Title},
		{"lowMaxWaitMs", "a whole number of milliseconds", &candidate.LowMaxWaitMs},
		{"kind", "a string", &kind},
	} {
		if raw := wire[member.name]; len(raw) != 0 && raw.Kind() != 'n' {
			if err := candidateValue(raw, member.name, member.kind, member.out); err != nil {
				return JobCandidate{}, err
			}
		}
	}
	if raw := wire["priority"]; len(raw) != 0 {
		if candidate.Priority, err = candidateChoice(raw, "priority", "normal", "low", "urgent"); err != nil {
			return JobCandidate{}, err
		}
	}
	if !core.ValidJobPriority(candidate.Priority, candidate.LowMaxWaitMs) {
		return JobCandidate{}, core.OrchFieldInvalid("lowMaxWaitMs", "applies only to the priority low, from 30000 to 3600000")
	}
	switch {
	case kind == core.OrchJobMessage && len(wire["check"]) == 0:
	case kind == core.OrchJobMessage:
		return JobCandidate{}, core.OrchFieldInvalid("check", `applies only with "kind": "check"`)
	case kind == core.OrchJobChecks:
		if candidate.Check, err = decodeJobCheck(wire["check"], readProbe); err != nil {
			return JobCandidate{}, err
		}
	default:
		return JobCandidate{}, core.OrchFieldInvalid("kind", "must be message or check")
	}
	candidate.Kind = checkKind((*core.JobCheck)(candidate.Check))
	candidate.Schedule, err = decodeJobSchedule(wire["schedule"])
	return candidate, err
}

func decodeJobSchedule(raw jsontext.Value) (jobSchedule, error) {
	names := map[core.OrchJobScheduleKind][]string{
		core.OrchJobEvery: {"seconds", "anchorMs", "from"}, core.OrchJobAt: {"at", "on"}, core.OrchJobCron: {"expression"},
	}
	wire, err := candidateObject(raw, "schedule.", "kind", "zone", "seconds", "anchorMs", "from", "at", "on", "expression")
	if err != nil {
		return jobSchedule{}, err
	}
	var schedule jobSchedule
	if schedule.Kind, err = candidateChoice(wire["kind"], "schedule.kind", core.OrchJobEvery, core.OrchJobAt, core.OrchJobCron); err != nil {
		return jobSchedule{}, err
	}
	if err := candidateValue(wire["zone"], "schedule.zone", `a time zone such as "Asia/Tokyo"`, &schedule.Zone); err != nil {
		return jobSchedule{}, err
	}
	for _, name := range slices.Sorted(maps.Keys(wire)) {
		if name != "kind" && name != "zone" && !slices.Contains(names[schedule.Kind], name) {
			return jobSchedule{}, core.OrchFieldInvalid("schedule."+name, "does not apply to the "+string(schedule.Kind)+" kind")
		}
	}
	const clock = `a string such as "09:30"`
	optional := func(name, kind string) (*string, error) {
		if len(wire[name]) == 0 || wire[name].Kind() == 'n' {
			return nil, nil
		}
		var text string
		return &text, candidateValue(wire[name], "schedule."+name, kind, &text)
	}
	switch schedule.Kind {
	case core.OrchJobEvery:
		if err := candidateValue(wire["seconds"], "schedule.seconds", "a whole number of seconds", &schedule.Seconds); err != nil {
			return jobSchedule{}, err
		}
		if err := candidateValue(wire["anchorMs"], "schedule.anchorMs", "a whole number of Unix milliseconds", &schedule.AnchorMs); err != nil {
			return jobSchedule{}, err
		}
		from, err := optional("from", clock)
		schedule.From = &from
		return schedule, err
	case core.OrchJobAt:
		if err := candidateValue(wire["at"], "schedule.at", clock, &schedule.At); err != nil {
			return jobSchedule{}, err
		}
		on, err := optional("on", `a string such as "weekdays" or "mon,thu"`)
		schedule.On = &on
		return schedule, err
	default:
		return schedule, candidateValue(wire["expression"], "schedule.expression", `a string such as "0 9 * * 1"`, &schedule.Expression)
	}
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
	switch {
	case !core.ValidJobPriority(c.Priority, c.LowMaxWaitMs):
		return invalidJobField("priority", "must be normal, low or urgent, and only low takes lowMaxWaitMs")
	case c.OwnerID != nil && !canonicalOrchID(string(*c.OwnerID)):
		return invalidJobField("ownerIdentityId", "must be an agent's ID, as tmt identity ls --json shows it")
	case c.RoomID != nil && !canonicalOrchID(string(*c.RoomID)):
		return invalidJobField("squadRoomId", "must be a squad's room ID, as tmt room ls --json shows it")
	case !validOrchLabel(c.Title, 200):
		return invalidJobField("title", "must be 1 to 200 bytes of text without control characters")
	case strings.TrimSpace(c.Message) == "" || !core.ValidExchangeText(c.Message):
		return invalidJobField("message", "must be text that is not empty and at most 1 MiB")
	case len(c.Schedule.Zone) > 128:
		return invalidJobField("schedule.zone", "must be a time zone")
	}
	if failure := validateJobCheck(c); failure != nil {
		return failure
	}
	return validateJobSchedule(c.Schedule)
}

// validateJobSchedule says what is wrong with a schedule that somebody wrote.
func validateJobSchedule(schedule jobSchedule) *core.RequestFailure {
	encoded, err := json.Marshal(schedule)
	if err != nil {
		return InvalidJob()
	}
	if len(encoded) > 4096 {
		return jobLimit()
	}
	var parsed jobcalendar.Schedule
	if err := parsed.UnmarshalJSON(encoded); err != nil {
		return invalidJobField("schedule", "is not a schedule: "+strings.TrimSuffix(err.Error(), "."))
	}
	return nil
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
