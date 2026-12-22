package orchestration

import (
	"bytes"
	"cmp"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"uuid"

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
	value, err := decodeReceiving(raw, "", digest)
	return value, err == nil
}

func inputProblem(field, reason, expected string) error {
	return &core.OrchInputProblem{Field: field, Reason: reason, Expected: expected}
}

func fieldPath(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

// planObject is one object of a plan document, named by its path.
type planObject struct {
	path   string
	values map[string]jsontext.Value
}

// readPlanObject reads an object of already valid JSON.
func readPlanObject(raw jsontext.Value, path string) (planObject, error) {
	object := planObject{path: path}
	if raw.Kind() != '{' || json.Unmarshal(raw, &object.values) != nil {
		return object, inputProblem(path, "wrong_type", "an object")
	}
	return object, nil
}

// only refuses the first field, in name order, outside allowed.
func (o planObject) only(allowed ...string) error {
	for _, key := range slices.Sorted(maps.Keys(o.values)) {
		if !slices.Contains(allowed, key) {
			return inputProblem(fieldPath(o.path, key), "unknown_field", "")
		}
	}
	return nil
}

func (o planObject) has(key string) bool { return len(o.values[key]) != 0 }

func (o planObject) required(key string) (jsontext.Value, error) {
	if !o.has(key) {
		return nil, inputProblem(fieldPath(o.path, key), "missing", "")
	}
	return o.values[key], nil
}

// read decodes one required, non-null field.
func (o planObject) read(key string, out any, expected string) error {
	raw, err := o.required(key)
	if err != nil {
		return err
	}
	return readPlanValue(raw, fieldPath(o.path, key), out, expected)
}

func readPlanValue(raw jsontext.Value, path string, out any, expected string) error {
	if raw.Kind() == 'n' || json.Unmarshal(raw, out) != nil {
		return inputProblem(path, "wrong_type", expected)
	}
	return nil
}

func readPlanList(raw jsontext.Value, path string) ([]jsontext.Value, error) {
	var list []jsontext.Value
	return list, readPlanValue(raw, path, &list, "an array")
}

// oneOf reads a required string field restricted to choices.
func oneOf[T ~string](o planObject, key string, choices ...T) (T, error) {
	var value T
	words := make([]string, len(choices))
	for i, choice := range choices {
		words[i] = string(choice)
	}
	expected := "one of " + strings.Join(words, ", ")
	if err := o.read(key, &value, expected); err != nil {
		return value, err
	}
	if !slices.Contains(choices, value) {
		return value, inputProblem(fieldPath(o.path, key), "invalid", expected)
	}
	return value, nil
}

func decodeReceiving(raw jsontext.Value, path string, digest bool) (core.OrchReceiving, error) {
	var value core.OrchReceiving
	object, err := readPlanObject(raw, path)
	if err == nil {
		err = object.only("mode", "intervalMs")
	}
	if err != nil {
		return value, err
	}
	modes := []core.OrchReceivingMode{core.OrchReceivingDirect, core.OrchReceivingAuto, core.OrchReceivingBatch}
	if !digest {
		modes = append(modes, core.OrchReceivingUrgent, core.OrchReceivingHold)
	}
	if value.Mode, err = oneOf(object, "mode", modes...); err != nil {
		return value, err
	}
	if value.Mode != core.OrchReceivingBatch {
		if object.has("intervalMs") {
			return value, inputProblem(fieldPath(path, "intervalMs"), "unknown_field", "")
		}
		return value, nil
	}
	const expected = "positive milliseconds, in whole minutes up to 24 hours for a plan"
	if err := object.read("intervalMs", &value.IntervalMs, expected); err != nil {
		return value, err
	}
	if value.IntervalMs == 0 || !core.ValidJSSafeInteger(value.IntervalMs) ||
		!digest && (value.IntervalMs > 86_400_000 || value.IntervalMs%60_000 != 0) {
		return value, inputProblem(fieldPath(path, "intervalMs"), "invalid", expected)
	}
	return value, nil
}

func decodeCandidateFields(raw jsontext.Value, path string) (core.OrchPolicyFields, error) {
	var fields core.OrchPolicyFields
	object, err := readPlanObject(raw, path)
	if err == nil {
		err = object.only("state", "receiving", "sending", "routine", "talkLimit")
	}
	if err != nil {
		return fields, err
	}
	if object.has("state") {
		state, err := oneOf[core.OrchState](object, "state", "awake", "low", "focus", "sleep")
		if err != nil {
			return fields, err
		}
		fields.State = &state
	}
	if object.has("receiving") {
		receiving, err := decodeReceiving(object.values["receiving"], fieldPath(path, "receiving"), false)
		if err != nil {
			return fields, err
		}
		fields.Receiving = &receiving
	}
	if object.has("sending") {
		sending, err := oneOf[core.OrchSending](object, "sending", "anyone", "leads", "paused")
		if err != nil {
			return fields, err
		}
		fields.Sending = &sending
	}
	if object.has("routine") {
		routine, err := oneOf(object, "routine", core.OrchRoutineRun, core.OrchRoutineHold)
		if err != nil {
			return fields, err
		}
		fields.Routine = &routine
	}
	if object.has("talkLimit") {
		const expected = "a positive hourly count, or null for unlimited"
		if json.Unmarshal(object.values["talkLimit"], &fields.TalkLimit) != nil {
			return fields, inputProblem(fieldPath(path, "talkLimit"), "wrong_type", expected)
		}
		if fields.TalkLimit != nil && *fields.TalkLimit == 0 {
			return fields, inputProblem(fieldPath(path, "talkLimit"), "invalid", expected)
		}
		fields.TalkLimitPresent = true
	}
	return fields, nil
}

func candidateTarget(raw jsontext.Value, path string) (core.OrchTarget, error) {
	var target core.OrchTarget
	object, err := readPlanObject(raw, path)
	if err == nil {
		err = object.only("kind", "id", "pattern")
	}
	if err != nil {
		return target, err
	}
	if target.Kind, err = oneOf(object, "kind", "all", "identity", "pattern"); err != nil {
		return target, err
	}
	switch target.Kind {
	case "all":
		return target, object.only("kind")
	case "identity":
		if err := object.only("kind", "id"); err != nil {
			return target, err
		}
		if err := object.read("id", &target.ID, "an identity UUID"); err != nil {
			return target, err
		}
		if !canonicalOrchID(string(target.ID)) {
			return target, inputProblem(fieldPath(path, "id"), "invalid", "an identity UUID")
		}
	default:
		const expected = "1 to 80 bytes of visible text"
		if err := object.only("kind", "pattern"); err != nil {
			return target, err
		}
		if err := object.read("pattern", &target.Pattern, expected); err != nil {
			return target, err
		}
		if !validOrchLabel(&target.Pattern, 80) {
			return target, inputProblem(fieldPath(path, "pattern"), "invalid", expected)
		}
	}
	return target, nil
}

func candidateSchedule(raw jsontext.Value) (core.OrchPlanSchedule, error) {
	var schedule core.OrchPlanSchedule
	object, err := readPlanObject(raw, "schedule")
	if err != nil {
		return schedule, err
	}
	if schedule.Kind, err = oneOf(object, "kind", "always", "once", "daily", "weekly"); err != nil {
		return schedule, err
	}
	switch schedule.Kind {
	case "always":
		err = object.only("kind")
	case "once":
		const expected = "a Unix millisecond instant"
		err = cmp.Or(object.only("kind", "startMs", "endMs"),
			object.read("startMs", &schedule.StartMs, expected), object.read("endMs", &schedule.EndMs, expected))
	default:
		allowed := []string{"kind", "start", "end", "allDay"}
		if schedule.Kind == "weekly" {
			allowed = append(allowed, "anchorDate", "intervalWeeks", "weekdays")
		}
		err = cmp.Or(object.only(allowed...),
			object.read("start", &schedule.Start, "HH:MM"), object.read("end", &schedule.End, "HH:MM"))
		if err == nil && object.has("allDay") {
			err = object.read("allDay", &schedule.AllDay, "true or false")
		}
		if err == nil && schedule.Kind == "weekly" {
			err = cmp.Or(object.read("anchorDate", &schedule.AnchorDate, "a YYYY-MM-DD date"),
				object.read("intervalWeeks", &schedule.IntervalWeeks, "1 or 2"),
				object.read("weekdays", &schedule.Weekdays, "an array of days from 1 to 7"))
		}
	}
	if err != nil {
		return schedule, err
	}
	_, err = core.NormalizeOrchSchedule(schedule)
	if problem := (*core.OrchInputProblem)(nil); errors.As(err, &problem) {
		problem.Field = fieldPath("schedule", problem.Field)
	}
	return schedule, err
}

// checkPlanJSON locates an empty file, a syntax error or a repeated name.
func checkPlanJSON(data []byte) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return &core.OrchInputProblem{Reason: "empty", Line: 1, Column: 1}
	}
	var value jsontext.Value
	err := json.Unmarshal(data, &value)
	if err == nil {
		return nil
	}
	problem := &core.OrchInputProblem{Reason: "invalid_json"}
	offset := len(data)
	if syntax := (*jsontext.SyntacticError)(nil); errors.As(err, &syntax) {
		if errors.Is(syntax.Err, jsontext.ErrDuplicateName) {
			problem.Reason = "duplicate"
			for token := range syntax.JSONPointer.Tokens() {
				if _, err := strconv.Atoi(token); err == nil {
					problem.Field += "[" + token + "]"
				} else {
					problem.Field = fieldPath(problem.Field, token)
				}
			}
			return problem
		}
		offset = min(int(syntax.ByteOffset), len(data))
	}
	problem.Line = 1 + bytes.Count(data[:offset], []byte("\n"))
	problem.Column = offset - bytes.LastIndexByte(data[:offset], '\n')
	return problem
}

// DecodeCandidate admits an exact plan document for an in-memory preview.
// A refusal is a *core.OrchInputProblem, or core.ErrOrchLimit.
func DecodeCandidate(raw jsontext.Value) (core.OrchPlan, error) {
	return decodePlan(raw, false)
}

// decodePlan admits a plan document. A new plan may omit id, which is then
// generated, and revision, which is then 1.
func decodePlan(raw jsontext.Value, isNew bool) (core.OrchPlan, error) {
	refused := func(err error) (core.OrchPlan, error) { return core.OrchPlan{}, err }
	if err := checkPlanJSON(raw); err != nil {
		return refused(err)
	}
	object, err := readPlanObject(raw, "")
	if err == nil {
		err = object.only("id", "name", "revision", "priority", "enabled", "targets", "schedule", "fields", "members")
	}
	if err != nil {
		return refused(err)
	}
	plan := core.OrchPlan{Revision: 1, Members: make(map[core.IdentityID]core.OrchPolicyFields)}
	if isNew && !object.has("id") {
		plan.ID = uuid.NewV4().String()
	} else if err := object.read("id", &plan.ID, "a UUID"); err != nil {
		return refused(err)
	} else if !canonicalOrchID(plan.ID) {
		return refused(inputProblem("id", "invalid", "a lowercase non-nil UUID"))
	}
	const nameRule = "1 to 80 bytes of visible text"
	if err := object.read("name", &plan.Name, nameRule); err != nil {
		return refused(err)
	}
	if !validOrchLabel(&plan.Name, 80) {
		return refused(inputProblem("name", "invalid", nameRule))
	}
	if !isNew || object.has("revision") {
		if err := object.read("revision", &plan.Revision, "a positive integer"); err != nil {
			return refused(err)
		}
		if plan.Revision == 0 || !core.ValidJSSafeInteger(plan.Revision) {
			return refused(inputProblem("revision", "invalid", "a positive integer"))
		}
		if isNew && plan.Revision != 1 {
			return refused(inputProblem("revision", "invalid", "1, or no revision, for a new plan"))
		}
	}
	if err := cmp.Or(object.read("priority", &plan.Priority, "a 32-bit integer"),
		object.read("enabled", &plan.Enabled, "true or false")); err != nil {
		return refused(err)
	}
	targetsRaw, err := object.required("targets")
	if err != nil {
		return refused(err)
	}
	targets, err := readPlanList(targetsRaw, "targets")
	if err != nil {
		return refused(err)
	}
	if len(targets) == 0 || len(targets) > core.OrchMaxMembers {
		return refused(inputProblem("targets", "invalid", "1 to 256 targets"))
	}
	for i, raw := range targets {
		target, err := candidateTarget(raw, "targets["+strconv.Itoa(i)+"]")
		if err != nil {
			return refused(err)
		}
		plan.Targets = append(plan.Targets, target)
	}
	scheduleRaw, err := object.required("schedule")
	if err != nil {
		return refused(err)
	}
	if plan.Schedule, err = candidateSchedule(scheduleRaw); err != nil {
		return refused(err)
	}
	fieldsRaw, err := object.required("fields")
	if err != nil {
		return refused(err)
	}
	if plan.Fields, err = decodeCandidateFields(fieldsRaw, "fields"); err != nil {
		return refused(err)
	}
	if object.has("members") {
		if err := decodeCandidateMembers(object.values["members"], plan.Members); err != nil {
			return refused(err)
		}
	}
	var document map[string]any
	if json.Unmarshal(raw, &document) != nil {
		return refused(core.ErrOrchInput)
	}
	document["id"], document["revision"] = plan.ID, plan.Revision
	if _, present := document["members"]; !present {
		document["members"] = []any{}
	}
	if plan.Schedule.Kind == "daily" || plan.Schedule.Kind == "weekly" {
		scheduleFields, ok := document["schedule"].(map[string]any)
		if !ok {
			return refused(core.ErrOrchInput)
		}
		scheduleFields["allDay"] = plan.Schedule.AllDay
	}
	canonical, err := json.Marshal(document)
	if err != nil {
		return refused(core.ErrOrchInput)
	}
	if len(canonical) > PlanDocumentLimit {
		return refused(core.ErrOrchLimit)
	}
	return plan, nil
}

func decodeCandidateMembers(raw jsontext.Value, into map[core.IdentityID]core.OrchPolicyFields) error {
	members, err := readPlanList(raw, "members")
	if err != nil {
		return err
	}
	if len(members) > core.OrchMaxMembers {
		return inputProblem("members", "invalid", "at most 256 members")
	}
	for i, raw := range members {
		object, err := readPlanObject(raw, "members["+strconv.Itoa(i)+"]")
		if err == nil {
			err = object.only("identityId", "fields")
		}
		if err != nil {
			return err
		}
		var id core.IdentityID
		if err := object.read("identityId", &id, "an identity UUID"); err != nil {
			return err
		}
		if !canonicalOrchID(string(id)) {
			return inputProblem(fieldPath(object.path, "identityId"), "invalid", "an identity UUID")
		}
		if _, exists := into[id]; exists {
			return inputProblem(fieldPath(object.path, "identityId"), "duplicate", "each member once")
		}
		fieldsRaw, err := object.required("fields")
		if err != nil {
			return err
		}
		if into[id], err = decodeCandidateFields(fieldsRaw, fieldPath(object.path, "fields")); err != nil {
			return err
		}
	}
	return nil
}

// ReadCandidateFile reads a complete plan document.
func ReadCandidateFile(path string) (core.OrchPlan, *core.RequestFailure) {
	return readCandidateFile(path, false)
}

// ReadNewCandidateFile reads the document of a plan to add.
func ReadNewCandidateFile(path string) (core.OrchPlan, *core.RequestFailure) {
	return readCandidateFile(path, true)
}

func readCandidateFile(path string, isNew bool) (core.OrchPlan, *core.RequestFailure) {
	data, err := readOrchFile(path, PlanDocumentLimit)
	if errors.Is(err, core.ErrOrchInput) {
		err = inputProblem("", "unreadable", "a regular file in --file")
	}
	var plan core.OrchPlan
	if err == nil {
		plan, err = decodePlan(data, isNew)
	}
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
