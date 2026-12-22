package orchestration

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const PlanDocumentLimit = 32_768

func readStrict(data []byte, out any) bool {
	return json.Unmarshal(data, out, json.RejectUnknownMembers(true)) == nil
}

func canonicalOrchID(value string) bool {
	return core.ValidUUID(value) && value != "00000000-0000-0000-0000-000000000000"
}

// DecodeReceiving admits the plan and Digest variants without accepting
// unknown fields, a null interval, or an interval on a fieldless mode.
func DecodeReceiving(raw jsontext.Value, digest bool) (core.OrchReceiving, bool) {
	value, err := decodeReceiving(raw, "receiving", digest)
	return value, err == nil
}

func decodeReceiving(raw jsontext.Value, path string, digest bool) (core.OrchReceiving, error) {
	var wire struct {
		Mode       jsontext.Value `json:"mode"`
		IntervalMs jsontext.Value `json:"intervalMs"`
	}
	if err := readMembers(raw, path, &wire); err != nil {
		return core.OrchReceiving{}, err
	}
	modes := []core.OrchReceivingMode{core.OrchReceivingDirect, core.OrchReceivingAuto, core.OrchReceivingBatch}
	if !digest {
		modes = append(modes, core.OrchReceivingUrgent, core.OrchReceivingHold)
	}
	var value core.OrchReceiving
	var err error
	if value.Mode, err = readChoice(wire.Mode, memberPath(path, "mode"), modes...); err != nil {
		return core.OrchReceiving{}, err
	}
	interval := memberPath(path, "intervalMs")
	if value.Mode != core.OrchReceivingBatch {
		if len(wire.IntervalMs) != 0 {
			return core.OrchReceiving{}, fieldFailure(interval, reasonUnknown, "only batch receiving takes an interval")
		}
		return value, nil
	}
	if err := readMember(wire.IntervalMs, interval, numberType, &value.IntervalMs); err != nil {
		return core.OrchReceiving{}, err
	}
	if value.IntervalMs == 0 || !core.ValidJSSafeInteger(value.IntervalMs) ||
		!digest && (value.IntervalMs > 86_400_000 || value.IntervalMs%60_000 != 0) {
		return core.OrchReceiving{}, fieldFailure(interval, reasonInvalid, "expected whole minutes in milliseconds, from 60000 to 86400000")
	}
	return value, nil
}

// readChoice reads one required string that must be one of choices.
func readChoice[T ~string](raw jsontext.Value, path string, choices ...T) (T, error) {
	var value T
	if err := readMember(raw, path, textType, &value); err != nil {
		return value, err
	}
	if slices.Contains(choices, value) {
		return value, nil
	}
	names := make([]string, len(choices))
	for i, choice := range choices {
		names[i] = string(choice)
	}
	return value, fieldFailure(path, reasonInvalid, "expected one of "+strings.Join(names, ", "))
}

func decodeCandidateFields(raw jsontext.Value, path string) (core.OrchPolicyFields, error) {
	var wire struct {
		State     jsontext.Value `json:"state"`
		Receiving jsontext.Value `json:"receiving"`
		Sending   jsontext.Value `json:"sending"`
		Routine   jsontext.Value `json:"routine"`
		TalkLimit jsontext.Value `json:"talkLimit"`
	}
	var fields core.OrchPolicyFields
	if err := readMembers(raw, path, &wire); err != nil {
		return fields, err
	}
	if len(wire.State) != 0 {
		state, err := readChoice[core.OrchState](wire.State, memberPath(path, "state"), "awake", "low", "focus", "sleep")
		if err != nil {
			return fields, err
		}
		fields.State = &state
	}
	if len(wire.Receiving) != 0 {
		receiving, err := decodeReceiving(wire.Receiving, memberPath(path, "receiving"), false)
		if err != nil {
			return fields, err
		}
		fields.Receiving = &receiving
	}
	if len(wire.Sending) != 0 {
		sending, err := readChoice[core.OrchSending](wire.Sending, memberPath(path, "sending"), "anyone", "leads", "paused")
		if err != nil {
			return fields, err
		}
		fields.Sending = &sending
	}
	if len(wire.Routine) != 0 {
		routine, err := readChoice(wire.Routine, memberPath(path, "routine"), core.OrchRoutineRun, core.OrchRoutineHold)
		if err != nil {
			return fields, err
		}
		fields.Routine = &routine
	}
	if len(wire.TalkLimit) != 0 {
		// An explicit null means unlimited.
		if wire.TalkLimit.Kind() != 'n' {
			limit := memberPath(path, "talkLimit")
			if err := readMember(wire.TalkLimit, limit, numberType, &fields.TalkLimit); err != nil {
				return fields, err
			}
			if *fields.TalkLimit == 0 {
				return fields, fieldFailure(limit, reasonInvalid, "expected a positive number, or null for unlimited")
			}
		}
		fields.TalkLimitPresent = true
	}
	return fields, nil
}

func candidateTarget(raw jsontext.Value, path string) (core.OrchTarget, error) {
	var wire struct {
		Kind    jsontext.Value `json:"kind"`
		ID      jsontext.Value `json:"id"`
		Pattern jsontext.Value `json:"pattern"`
	}
	var target core.OrchTarget
	err := readMembers(raw, path, &wire)
	if err == nil {
		target.Kind, err = readChoice(wire.Kind, memberPath(path, "kind"), "all", "identity", "pattern")
	}
	if err != nil {
		return target, err
	}
	id, pattern := memberPath(path, "id"), memberPath(path, "pattern")
	if target.Kind != "identity" && len(wire.ID) != 0 {
		return target, fieldFailure(id, reasonUnknown, "only an identity target takes an id")
	}
	if target.Kind != "pattern" && len(wire.Pattern) != 0 {
		return target, fieldFailure(pattern, reasonUnknown, "only a pattern target takes a pattern")
	}
	switch target.Kind {
	case "identity":
		target.ID, err = readOrchID[core.IdentityID](wire.ID, id)
	case "pattern":
		target.Pattern, err = readOrchLabel(wire.Pattern, pattern)
	}
	return target, err
}

func readOrchID[T ~string](raw jsontext.Value, path string) (T, error) {
	var value T
	err := readMember(raw, path, textType, &value)
	if err == nil && !canonicalOrchID(string(value)) {
		err = fieldFailure(path, reasonInvalid, "expected a lowercase, non-nil UUID")
	}
	return value, err
}

func readOrchLabel(raw jsontext.Value, path string) (string, error) {
	var value string
	err := readMember(raw, path, textType, &value)
	if err == nil && !validOrchLabel(&value, 80) {
		err = fieldFailure(path, reasonInvalid, "expected 1 to 80 bytes of text without control characters")
	}
	return value, err
}

func candidateSchedule(raw jsontext.Value, path string) (core.OrchPlanSchedule, error) {
	var tag struct {
		Kind jsontext.Value `json:"kind"`
	}
	var schedule core.OrchPlanSchedule
	if len(raw) == 0 || raw.Kind() != '{' {
		return schedule, readMembers(raw, path, &tag)
	}
	// The kind decides which other members are known.
	if json.Unmarshal(raw, &tag) != nil {
		return schedule, fieldFailure(path, reasonInvalid, "could not read this value")
	}
	var err error
	if schedule.Kind, err = readChoice(tag.Kind, memberPath(path, "kind"), "always", "once", "daily", "weekly"); err != nil {
		return schedule, err
	}
	type member struct {
		name string
		raw  *jsontext.Value
		want jsonType
		out  any
	}
	var members []member
	switch schedule.Kind {
	case "always":
		err = readMembers(raw, path, &tag)
	case "once":
		var wire struct {
			Kind    jsontext.Value `json:"kind"`
			StartMs jsontext.Value `json:"startMs"`
			EndMs   jsontext.Value `json:"endMs"`
		}
		err = readMembers(raw, path, &wire)
		members = []member{{"startMs", &wire.StartMs, numberType, &schedule.StartMs}, {"endMs", &wire.EndMs, numberType, &schedule.EndMs}}
	default:
		type clock struct {
			Kind   jsontext.Value `json:"kind"`
			Start  jsontext.Value `json:"start"`
			End    jsontext.Value `json:"end"`
			AllDay jsontext.Value `json:"allDay"`
		}
		var wire struct {
			clock
			AnchorDate    jsontext.Value `json:"anchorDate"`
			IntervalWeeks jsontext.Value `json:"intervalWeeks"`
			Weekdays      jsontext.Value `json:"weekdays"`
		}
		if schedule.Kind == "daily" {
			err = readMembers(raw, path, &wire.clock)
		} else {
			err = readMembers(raw, path, &wire)
			members = []member{{"anchorDate", &wire.AnchorDate, textType, &schedule.AnchorDate},
				{"intervalWeeks", &wire.IntervalWeeks, numberType, &schedule.IntervalWeeks},
				{"weekdays", &wire.Weekdays, daysType, &schedule.Weekdays}}
		}
		members = append(members, member{"start", &wire.Start, textType, &schedule.Start}, member{"end", &wire.End, textType, &schedule.End})
		if len(wire.AllDay) != 0 {
			members = append(members, member{"allDay", &wire.AllDay, booleanType, &schedule.AllDay})
		}
	}
	if err != nil {
		return schedule, err
	}
	for _, member := range members {
		if err := readMember(*member.raw, memberPath(path, member.name), member.want, member.out); err != nil {
			return schedule, err
		}
	}
	_, err = core.NormalizeOrchSchedule(schedule)
	var invalid *core.OrchScheduleError
	if errors.As(err, &invalid) {
		return schedule, fieldFailure(memberPath(path, invalid.Field), reasonInvalid, invalid.Expected)
	}
	return schedule, err
}

// DecodeCandidate admits an exact plan document for an in-memory preview.
func DecodeCandidate(raw jsontext.Value) (core.OrchPlan, error) {
	return decodeCandidate(raw, "")
}

// decodeCandidate reads a complete plan document. A non-empty newID instead
// reads a new plan, which may omit its id, then newID, and its revision, then 1.
func decodeCandidate(raw jsontext.Value, newID string) (core.OrchPlan, error) {
	var wire struct {
		ID       jsontext.Value `json:"id"`
		Name     jsontext.Value `json:"name"`
		Revision jsontext.Value `json:"revision"`
		Priority jsontext.Value `json:"priority"`
		Enabled  jsontext.Value `json:"enabled"`
		Targets  jsontext.Value `json:"targets"`
		Schedule jsontext.Value `json:"schedule"`
		Fields   jsontext.Value `json:"fields"`
		Members  jsontext.Value `json:"members"`
	}
	if err := checkDocument(raw); err != nil {
		return core.OrchPlan{}, err
	}
	if err := readMembers(raw, "", &wire); err != nil {
		return core.OrchPlan{}, err
	}
	plan := core.OrchPlan{ID: newID, Revision: 1, Members: make(map[core.IdentityID]core.OrchPolicyFields)}
	var err error
	if newID == "" || len(wire.ID) != 0 {
		if plan.ID, err = readOrchID[string](wire.ID, "id"); err != nil {
			return core.OrchPlan{}, err
		}
	}
	if plan.Name, err = readOrchLabel(wire.Name, "name"); err != nil {
		return core.OrchPlan{}, err
	}
	if newID == "" || len(wire.Revision) != 0 {
		if err := readMember(wire.Revision, "revision", numberType, &plan.Revision); err != nil {
			return core.OrchPlan{}, err
		}
		if newID != "" && plan.Revision != 1 {
			return core.OrchPlan{}, fieldFailure("revision", reasonInvalid, "a new plan starts at revision 1")
		}
		if plan.Revision == 0 || !core.ValidJSSafeInteger(plan.Revision) {
			return core.OrchPlan{}, fieldFailure("revision", reasonInvalid, "expected a positive safe integer")
		}
	}
	if err := readMember(wire.Priority, "priority", numberType, &plan.Priority); err != nil {
		return core.OrchPlan{}, err
	}
	if err := readMember(wire.Enabled, "enabled", booleanType, &plan.Enabled); err != nil {
		return core.OrchPlan{}, err
	}
	var targets []jsontext.Value
	if err := readMember(wire.Targets, "targets", arrayType, &targets); err != nil {
		return core.OrchPlan{}, err
	}
	if len(targets) == 0 || len(targets) > core.OrchMaxMembers {
		return core.OrchPlan{}, fieldFailure("targets", reasonInvalid, "expected 1 to "+strconv.Itoa(core.OrchMaxMembers)+" targets")
	}
	for i, raw := range targets {
		target, err := candidateTarget(raw, elementPath("targets", i))
		if err != nil {
			return core.OrchPlan{}, err
		}
		plan.Targets = append(plan.Targets, target)
	}
	if plan.Schedule, err = candidateSchedule(wire.Schedule, "schedule"); err != nil {
		return core.OrchPlan{}, err
	}
	if plan.Fields, err = decodeCandidateFields(wire.Fields, "fields"); err != nil {
		return core.OrchPlan{}, err
	}
	if len(wire.Members) != 0 {
		if err := decodeCandidateMembers(wire.Members, plan.Members); err != nil {
			return core.OrchPlan{}, err
		}
	}
	var document map[string]any
	if json.Unmarshal(raw, &document) != nil {
		return core.OrchPlan{}, core.ErrOrchInput
	}
	document["id"], document["revision"] = plan.ID, plan.Revision
	if _, present := document["members"]; !present {
		document["members"] = []any{}
	}
	if plan.Schedule.Kind == "daily" || plan.Schedule.Kind == "weekly" {
		scheduleFields, ok := document["schedule"].(map[string]any)
		if !ok {
			return core.OrchPlan{}, core.ErrOrchInput
		}
		scheduleFields["allDay"] = plan.Schedule.AllDay
	}
	canonical, err := json.Marshal(document)
	if err != nil {
		return core.OrchPlan{}, core.ErrOrchInput
	}
	if len(canonical) > PlanDocumentLimit {
		return core.OrchPlan{}, core.ErrOrchLimit
	}
	return plan, nil
}

func decodeCandidateMembers(raw jsontext.Value, out map[core.IdentityID]core.OrchPolicyFields) error {
	var members []jsontext.Value
	if err := readMember(raw, "members", arrayType, &members); err != nil {
		return err
	}
	if len(members) > core.OrchMaxMembers {
		return fieldFailure("members", reasonInvalid, "expected at most "+strconv.Itoa(core.OrchMaxMembers)+" members")
	}
	for i, raw := range members {
		path := elementPath("members", i)
		var wire struct {
			IdentityID jsontext.Value `json:"identityId"`
			Fields     jsontext.Value `json:"fields"`
		}
		if err := readMembers(raw, path, &wire); err != nil {
			return err
		}
		identity := memberPath(path, "identityId")
		id, err := readOrchID[core.IdentityID](wire.IdentityID, identity)
		if err != nil {
			return err
		}
		if _, exists := out[id]; exists {
			return fieldFailure(identity, reasonDuplicate, "an earlier member has this identity")
		}
		if out[id], err = decodeCandidateFields(wire.Fields, memberPath(path, "fields")); err != nil {
			return err
		}
	}
	return nil
}

// ReadCandidateFile reads a complete plan document.
func ReadCandidateFile(path string) (core.OrchPlan, *core.RequestFailure) {
	return readCandidateFile(path, "")
}

// ReadNewPlanFile reads a plan to add: id is used when the file names none,
// and its revision is 1.
func ReadNewPlanFile(path, id string) (core.OrchPlan, *core.RequestFailure) {
	return readCandidateFile(path, id)
}

func readCandidateFile(path, newID string) (core.OrchPlan, *core.RequestFailure) {
	data, err := readOrchFile(path, PlanDocumentLimit)
	if errors.Is(err, core.ErrOrchInput) {
		return core.OrchPlan{}, fieldFailure("--file", reasonUnreadable, "could not read a regular file there")
	}
	if err != nil {
		return core.OrchPlan{}, readFailure(err)
	}
	plan, err := decodeCandidate(data, newID)
	if err != nil {
		return core.OrchPlan{}, readFailure(err)
	}
	return plan, nil
}

func readOrchFile(path string, maximum int) ([]byte, error) {
	if path == "" || strings.HasSuffix(path, string(os.PathSeparator)) || filepath.Base(path) == "." || filepath.Base(path) == ".." {
		return nil, core.ErrOrchInput
	}
	parent, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, core.ErrOrchInput
	}
	defer parent.Close()
	dir, err := parent.Open(".")
	if err != nil {
		return nil, core.ErrOrchInput
	}
	defer dir.Close()
	file, err := sys.OpenEntryNoFollow(dir, filepath.Base(path), os.O_RDONLY, 0)
	if err != nil {
		return nil, core.ErrOrchInput
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, core.ErrOrchInput
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(maximum)+1))
	if err != nil {
		return nil, core.ErrOrchInput
	}
	if len(data) > maximum {
		return nil, core.ErrOrchLimit
	}
	return data, nil
}
