package orchestration

import (
	"bytes"
	"crypto/rand"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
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

// invalidField is the refusal of one plan input member.
func invalidField(field, reason string) error {
	return &core.OrchInputError{Field: field, Reason: reason}
}

// objectFields reads raw as an object holding only the known members.
func objectFields(raw jsontext.Value, path string, known ...string) (map[string]jsontext.Value, error) {
	var members map[string]jsontext.Value
	if raw.Kind() != '{' || json.Unmarshal(raw, &members) != nil {
		return nil, invalidField(path, "expected an object")
	}
	for _, name := range slices.Sorted(maps.Keys(members)) {
		if !slices.Contains(known, name) {
			return nil, invalidField(memberPath(path, name), "unknown field")
		}
	}
	return members, nil
}

func memberPath(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

// requiredField decodes the required member name of the object at path.
func requiredField(members map[string]jsontext.Value, path, name, expected string, out any) error {
	raw, present := members[name]
	if !present {
		return invalidField(memberPath(path, name), "missing")
	}
	if json.Unmarshal(raw, out) != nil {
		return invalidField(memberPath(path, name), "expected "+expected)
	}
	return nil
}

// DecodeReceiving admits the plan and Digest variants without accepting
// unknown fields, a null interval, or an interval on a fieldless mode.
func DecodeReceiving(raw jsontext.Value, digest bool) (core.OrchReceiving, bool) {
	value, err := decodeReceiving(raw, "receiving", digest)
	return value, err == nil
}

func decodeReceiving(raw jsontext.Value, path string, digest bool) (core.OrchReceiving, error) {
	var value core.OrchReceiving
	members, err := objectFields(raw, path, "mode", "intervalMs")
	if err != nil {
		return value, err
	}
	if err := requiredField(members, path, "mode", "a string", &value.Mode); err != nil {
		return value, err
	}
	interval, present := members["intervalMs"]
	switch {
	case value.Mode == core.OrchReceivingDirect || value.Mode == core.OrchReceivingAuto ||
		!digest && (value.Mode == core.OrchReceivingUrgent || value.Mode == core.OrchReceivingHold):
		if present {
			return value, invalidField(path+".intervalMs", "not allowed for this mode")
		}
	case value.Mode == core.OrchReceivingBatch:
		if !present {
			return value, invalidField(path+".intervalMs", "missing")
		}
		if json.Unmarshal(interval, &value.IntervalMs) != nil || value.IntervalMs == 0 ||
			!core.ValidJSSafeInteger(value.IntervalMs) {
			return value, invalidField(path+".intervalMs", "expected a positive integer")
		}
		if !digest && (value.IntervalMs > 86_400_000 || value.IntervalMs%60_000 != 0) {
			return value, invalidField(path+".intervalMs", "must be whole minutes of at most 24 hours")
		}
	default:
		return value, invalidField(path+".mode", "unsupported value")
	}
	return value, nil
}

// optionalChoice decodes a member that is absent or one of the allowed strings.
func optionalChoice[T ~string](members map[string]jsontext.Value, path, name string, allowed ...T) (*T, error) {
	raw, present := members[name]
	if !present {
		return nil, nil
	}
	var value T
	if json.Unmarshal(raw, &value) != nil || !slices.Contains(allowed, value) {
		choices := make([]string, len(allowed))
		for i, choice := range allowed {
			choices[i] = string(choice)
		}
		return nil, invalidField(memberPath(path, name), "expected one of "+strings.Join(choices, ", "))
	}
	return &value, nil
}

func decodeCandidateFields(raw jsontext.Value, path string) (fields core.OrchPolicyFields, err error) {
	members, err := objectFields(raw, path, "state", "receiving", "sending", "routine", "talkLimit")
	if err != nil {
		return fields, err
	}
	if fields.State, err = optionalChoice[core.OrchState](members, path, "state", "awake", "low", "focus", "sleep"); err != nil {
		return fields, err
	}
	if raw, present := members["receiving"]; present {
		receiving, err := decodeReceiving(raw, path+".receiving", false)
		if err != nil {
			return fields, err
		}
		fields.Receiving = &receiving
	}
	if fields.Sending, err = optionalChoice[core.OrchSending](members, path, "sending", "anyone", "leads", "paused"); err != nil {
		return fields, err
	}
	if fields.Routine, err = optionalChoice(members, path, "routine", core.OrchRoutineRun, core.OrchRoutineHold); err != nil {
		return fields, err
	}
	if raw, present := members["talkLimit"]; present {
		if json.Unmarshal(raw, &fields.TalkLimit) != nil || fields.TalkLimit != nil && *fields.TalkLimit == 0 {
			return fields, invalidField(path+".talkLimit", "expected null or a positive integer")
		}
		fields.TalkLimitPresent = true
	}
	return fields, nil
}

func candidateTarget(raw jsontext.Value, path string) (core.OrchTarget, error) {
	var target core.OrchTarget
	members, err := objectFields(raw, path, "kind", "id", "pattern")
	if err != nil {
		return target, err
	}
	if err := requiredField(members, path, "kind", "a string", &target.Kind); err != nil {
		return target, err
	}
	var own string
	switch target.Kind {
	case "all":
	case "identity":
		own = "id"
	case "pattern":
		own = "pattern"
	default:
		return target, invalidField(path+".kind", "expected one of all, identity, pattern")
	}
	for _, name := range []string{"id", "pattern"} {
		if _, present := members[name]; present && name != own {
			return target, invalidField(path+"."+name, "not allowed for this kind")
		}
	}
	switch own {
	case "id":
		if err := requiredField(members, path, own, "a string", &target.ID); err != nil {
			return target, err
		}
		if !canonicalOrchID(string(target.ID)) {
			return target, invalidField(path+".id", "expected a lowercase non-nil UUID")
		}
	case "pattern":
		if err := requiredField(members, path, own, "a string", &target.Pattern); err != nil {
			return target, err
		}
		if !validOrchLabel(&target.Pattern, 80) {
			return target, invalidField(path+".pattern", "expected 1 to 80 bytes without control characters")
		}
	}
	return target, nil
}

func candidateSchedule(raw jsontext.Value) (core.OrchPlanSchedule, error) {
	const path = "schedule"
	var schedule core.OrchPlanSchedule
	var tag map[string]jsontext.Value
	if raw.Kind() != '{' || json.Unmarshal(raw, &tag) != nil {
		return schedule, invalidField(path, "expected an object")
	}
	if err := requiredField(tag, path, "kind", "a string", &schedule.Kind); err != nil {
		return schedule, err
	}
	known := []string{"kind"}
	switch schedule.Kind {
	case "always":
	case "once":
		known = append(known, "startMs", "endMs")
	case "daily":
		known = append(known, "start", "end", "allDay")
	case "weekly":
		known = append(known, "start", "end", "allDay", "anchorDate", "intervalWeeks", "weekdays")
	default:
		return schedule, invalidField(path+".kind", "expected one of always, once, daily, weekly")
	}
	members, err := objectFields(raw, path, known...)
	if err != nil {
		return schedule, err
	}
	for _, field := range []struct {
		name, expected string
		out            any
	}{
		{"startMs", "a non-negative integer", &schedule.StartMs},
		{"endMs", "a non-negative integer", &schedule.EndMs},
		{"start", "a string", &schedule.Start},
		{"end", "a string", &schedule.End},
		{"anchorDate", "a string", &schedule.AnchorDate},
		{"intervalWeeks", "1 or 2", &schedule.IntervalWeeks},
		{"weekdays", "a list of integers", &schedule.Weekdays},
	} {
		if !slices.Contains(known, field.name) {
			continue
		}
		if err := requiredField(members, path, field.name, field.expected, field.out); err != nil {
			return schedule, err
		}
	}
	if raw, present := members["allDay"]; present &&
		(raw.Kind() == 'n' || json.Unmarshal(raw, &schedule.AllDay) != nil) {
		return schedule, invalidField(path+".allDay", "expected a boolean")
	}
	_, err = core.NormalizeOrchSchedule(schedule)
	var input *core.OrchInputError
	if errors.As(err, &input) {
		return schedule, invalidField(path+"."+input.Field, input.Reason)
	}
	return schedule, err
}

// checkDocument refuses an empty file and JSON syntax errors, including a
// repeated member name, by the member path or the line and column.
func checkDocument(raw []byte) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return invalidField("file", "empty")
	}
	decoder := jsontext.NewDecoder(bytes.NewReader(raw))
	_, err := decoder.ReadValue()
	if err == nil {
		offset := decoder.InputOffset()
		if _, err = decoder.ReadToken(); err == io.EOF {
			return nil
		} else if err == nil {
			return invalidField("file", "unexpected data after the document at "+position(raw, offset))
		}
	}
	var syntax *jsontext.SyntacticError
	if !errors.As(err, &syntax) {
		return invalidField("file", "invalid JSON at "+position(raw, int64(len(raw))))
	}
	if errors.Is(err, jsontext.ErrDuplicateName) {
		var path string
		for token := range syntax.JSONPointer.Tokens() {
			if _, err := strconv.Atoi(token); err == nil && path != "" {
				path += "[" + token + "]"
			} else {
				path = memberPath(path, token)
			}
		}
		return invalidField(path, "duplicate field")
	}
	return invalidField("file", "invalid JSON at "+position(raw, syntax.ByteOffset))
}

func position(raw []byte, offset int64) string {
	before := raw[:min(max(offset, 0), int64(len(raw)))]
	return fmt.Sprintf("line %d, column %d", bytes.Count(before, []byte("\n"))+1, len(before)-bytes.LastIndexByte(before, '\n'))
}

// DecodeCandidate admits an exact plan document for an in-memory preview.
func DecodeCandidate(raw jsontext.Value) (core.OrchPlan, error) {
	return decodeCandidate(raw, false)
}

// decodeCandidate reads a plan document. A new plan may omit id, which is then
// generated here once, and revision, which is then 1.
func decodeCandidate(raw jsontext.Value, isNew bool) (plan core.OrchPlan, err error) {
	none := core.OrchPlan{}
	if err := checkDocument(raw); err != nil {
		return none, err
	}
	if raw.Kind() != '{' {
		return none, invalidField("file", "expected a JSON object")
	}
	members, err := objectFields(raw, "", "id", "name", "revision", "priority", "enabled",
		"targets", "schedule", "fields", "members")
	if err != nil {
		return none, err
	}
	if _, present := members["id"]; isNew && !present {
		if plan.ID, err = newPlanID(); err != nil {
			return none, err
		}
	} else if err := requiredField(members, "", "id", "a string", &plan.ID); err != nil {
		return none, err
	}
	if !canonicalOrchID(plan.ID) {
		return none, invalidField("id", "expected a lowercase non-nil UUID")
	}
	if err := requiredField(members, "", "name", "a string", &plan.Name); err != nil {
		return none, err
	}
	if !validOrchLabel(&plan.Name, 80) {
		return none, invalidField("name", "expected 1 to 80 bytes without control characters")
	}
	if _, present := members["revision"]; isNew && !present {
		plan.Revision = 1
	} else if err := requiredField(members, "", "revision", "a positive integer", &plan.Revision); err != nil {
		return none, err
	}
	if plan.Revision == 0 || !core.ValidJSSafeInteger(plan.Revision) {
		return none, invalidField("revision", "expected a positive integer")
	}
	if isNew && plan.Revision != 1 {
		return none, invalidField("revision", "must be 1 or omitted for a new plan")
	}
	var priority *int32
	if err := requiredField(members, "", "priority", "a 32-bit integer", &priority); err != nil {
		return none, err
	}
	if priority == nil {
		return none, invalidField("priority", "expected a 32-bit integer")
	}
	var enabled *bool
	if err := requiredField(members, "", "enabled", "a boolean", &enabled); err != nil {
		return none, err
	}
	if enabled == nil {
		return none, invalidField("enabled", "expected a boolean")
	}
	plan.Priority, plan.Enabled = *priority, *enabled
	var targets []jsontext.Value
	if err := requiredField(members, "", "targets", "a list", &targets); err != nil {
		return none, err
	}
	if len(targets) == 0 || len(targets) > core.OrchMaxMembers {
		return none, invalidField("targets", fmt.Sprintf("expected 1 to %d entries", core.OrchMaxMembers))
	}
	for i, raw := range targets {
		target, err := candidateTarget(raw, fmt.Sprintf("targets[%d]", i))
		if err != nil {
			return none, err
		}
		plan.Targets = append(plan.Targets, target)
	}
	for _, name := range []string{"schedule", "fields"} {
		if _, present := members[name]; !present {
			return none, invalidField(name, "missing")
		}
	}
	if plan.Schedule, err = candidateSchedule(members["schedule"]); err != nil {
		return none, err
	}
	if plan.Fields, err = decodeCandidateFields(members["fields"], "fields"); err != nil {
		return none, err
	}
	plan.Members = make(map[core.IdentityID]core.OrchPolicyFields)
	if raw, present := members["members"]; present {
		var entries []jsontext.Value
		if raw.Kind() != '[' || json.Unmarshal(raw, &entries) != nil || len(entries) > core.OrchMaxMembers {
			return none, invalidField("members", fmt.Sprintf("expected a list of at most %d entries", core.OrchMaxMembers))
		}
		for i, entry := range entries {
			path := fmt.Sprintf("members[%d]", i)
			member, err := objectFields(entry, path, "identityId", "fields")
			if err != nil {
				return none, err
			}
			var id core.IdentityID
			if err := requiredField(member, path, "identityId", "a string", &id); err != nil {
				return none, err
			}
			if !canonicalOrchID(string(id)) {
				return none, invalidField(path+".identityId", "expected a lowercase non-nil UUID")
			}
			if _, exists := plan.Members[id]; exists {
				return none, invalidField(path+".identityId", "duplicate")
			}
			if _, present := member["fields"]; !present {
				return none, invalidField(path+".fields", "missing")
			}
			if plan.Members[id], err = decodeCandidateFields(member["fields"], path+".fields"); err != nil {
				return none, err
			}
		}
	}
	var document map[string]any
	if json.Unmarshal(raw, &document) != nil {
		return none, core.ErrOrchInput
	}
	document["id"], document["revision"] = plan.ID, plan.Revision
	if _, present := document["members"]; !present {
		document["members"] = []any{}
	}
	if plan.Schedule.Kind == "daily" || plan.Schedule.Kind == "weekly" {
		scheduleFields, ok := document["schedule"].(map[string]any)
		if !ok {
			return none, core.ErrOrchInput
		}
		scheduleFields["allDay"] = plan.Schedule.AllDay
	}
	canonical, err := json.Marshal(document)
	if err != nil {
		return none, core.ErrOrchInput
	}
	if len(canonical) > PlanDocumentLimit {
		return none, core.ErrOrchLimit
	}
	return plan, nil
}

// newPlanID is a random version 4 UUID.
func newPlanID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	id[6] = (id[6] & 0x0f) | 0x40
	id[8] = (id[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:]), nil
}

// ReadCandidateFile reads a complete plan document.
func ReadCandidateFile(path string) (core.OrchPlan, *core.RequestFailure) {
	return readCandidateFile(path, false)
}

// ReadNewCandidateFile reads the document of a plan being added.
func ReadNewCandidateFile(path string) (core.OrchPlan, *core.RequestFailure) {
	return readCandidateFile(path, true)
}

func readCandidateFile(path string, isNew bool) (core.OrchPlan, *core.RequestFailure) {
	data, err := readOrchFile(path, PlanDocumentLimit)
	if errors.Is(err, core.ErrOrchInput) {
		err = invalidField("file", "could not read a regular file")
	}
	var plan core.OrchPlan
	if err == nil {
		plan, err = decodeCandidate(data, isNew)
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
