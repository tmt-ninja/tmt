package orchestration

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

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

// candidateRefusal names the plan field an input was refused for.
func candidateRefusal(field, reason, detail string) error {
	return &core.OrchInputError{Field: field, Reason: reason, Detail: detail, Cause: core.ErrOrchInput}
}

// candidateObject reads one object of a plan document. Every present member is
// admitted by name; prefix is the object's own path followed by a dot, or
// empty at the root.
func candidateObject(raw jsontext.Value, prefix string, names ...string) (map[string]jsontext.Value, error) {
	path := strings.TrimSuffix(prefix, ".")
	if len(raw) == 0 {
		return nil, candidateRefusal(path, "missing", "is missing")
	}
	var members map[string]jsontext.Value
	if raw.Kind() != '{' || json.Unmarshal(raw, &members) != nil {
		if path == "" {
			path = "plan"
		}
		return nil, candidateRefusal(path, "wrong-type", "must be a JSON object")
	}
	for _, name := range slices.Sorted(maps.Keys(members)) {
		if !slices.Contains(names, name) {
			return nil, candidateRefusal(prefix+name, "unknown", "is not a known field here")
		}
	}
	return members, nil
}

// candidateValue reads a required value. No plan value admits null here.
func candidateValue(raw jsontext.Value, field, kind string, out any) error {
	if len(raw) == 0 {
		return candidateRefusal(field, "missing", "is missing")
	}
	if raw.Kind() == 'n' || json.Unmarshal(raw, out) != nil {
		return candidateRefusal(field, "wrong-type", "must be "+kind)
	}
	return nil
}

// candidateChoice reads one of a closed set of words.
func candidateChoice[T ~string](raw jsontext.Value, field string, words ...T) (T, error) {
	var value T
	if err := candidateValue(raw, field, "a string", &value); err != nil {
		return "", err
	}
	if !slices.Contains(words, value) {
		list := make([]string, len(words))
		for i, word := range words {
			list[i] = string(word)
		}
		last := len(list) - 1
		return "", core.OrchFieldInvalid(field, "must be "+strings.Join(list[:last], ", ")+" or "+list[last])
	}
	return value, nil
}

func candidateID(raw jsontext.Value, field string) (string, error) {
	var id string
	if err := candidateValue(raw, field, "a string", &id); err != nil {
		return "", err
	}
	if !canonicalOrchID(id) {
		return "", core.OrchFieldInvalid(field, "must be a canonical UUID")
	}
	return id, nil
}

func candidateLabel(raw jsontext.Value, field string) (string, error) {
	var label string
	if err := candidateValue(raw, field, "a string", &label); err != nil {
		return "", err
	}
	if !validOrchLabel(&label, 80) {
		return "", core.OrchFieldInvalid(field, "must be 1 to 80 bytes of text without control characters")
	}
	return label, nil
}

// DecodeReceiving admits the plan and Digest variants without accepting
// unknown fields, a null interval, or an interval on a fieldless mode.
func DecodeReceiving(raw jsontext.Value, digest bool) (core.OrchReceiving, bool) {
	value, err := decodeReceiving(raw, "receiving", digest)
	return value, err == nil
}

func decodeReceiving(raw jsontext.Value, field string, digest bool) (core.OrchReceiving, error) {
	wire, err := candidateObject(raw, field+".", "mode", "intervalMs")
	if err != nil {
		return core.OrchReceiving{}, err
	}
	modes := []core.OrchReceivingMode{core.OrchReceivingDirect, core.OrchReceivingAuto, core.OrchReceivingBatch}
	if !digest {
		modes = append(modes, core.OrchReceivingUrgent, core.OrchReceivingHold)
	}
	var value core.OrchReceiving
	if value.Mode, err = candidateChoice(wire["mode"], field+".mode", modes...); err != nil {
		return core.OrchReceiving{}, err
	}
	field += ".intervalMs"
	interval := wire["intervalMs"]
	if value.Mode != core.OrchReceivingBatch {
		if len(interval) != 0 {
			return core.OrchReceiving{}, core.OrchFieldInvalid(field, "applies only to the batch mode")
		}
		return value, nil
	}
	if err := candidateValue(interval, field, "a whole number of milliseconds", &value.IntervalMs); err != nil {
		return core.OrchReceiving{}, err
	}
	if value.IntervalMs == 0 || !core.ValidJSSafeInteger(value.IntervalMs) {
		return core.OrchReceiving{}, core.OrchFieldInvalid(field, "must be a positive safe integer")
	}
	if !digest && (value.IntervalMs > 86_400_000 || value.IntervalMs%60_000 != 0) {
		return core.OrchReceiving{}, core.OrchFieldInvalid(field, "must be whole minutes, at most 24 hours")
	}
	return value, nil
}

func decodeCandidateFields(raw jsontext.Value, field string) (core.OrchPolicyFields, error) {
	prefix := field + "."
	wire, err := candidateObject(raw, prefix, "state", "receiving", "sending", "routine", "talkLimit")
	if err != nil {
		return core.OrchPolicyFields{}, err
	}
	var fields core.OrchPolicyFields
	if raw, ok := wire["state"]; ok {
		state, err := candidateChoice[core.OrchState](raw, prefix+"state", "awake", "low", "focus", "sleep")
		if err != nil {
			return fields, err
		}
		fields.State = &state
	}
	if raw, ok := wire["receiving"]; ok {
		receiving, err := decodeReceiving(raw, prefix+"receiving", false)
		if err != nil {
			return fields, err
		}
		fields.Receiving = &receiving
	}
	if raw, ok := wire["sending"]; ok {
		sending, err := candidateChoice[core.OrchSending](raw, prefix+"sending", "anyone", "leads", "paused")
		if err != nil {
			return fields, err
		}
		fields.Sending = &sending
	}
	if raw, ok := wire["routine"]; ok {
		routine, err := candidateChoice(raw, prefix+"routine", core.OrchRoutineRun, core.OrchRoutineHold)
		if err != nil {
			return fields, err
		}
		fields.Routine = &routine
	}
	if raw, ok := wire["talkLimit"]; ok {
		const kind = "a positive whole number, or null for unlimited"
		if raw.Kind() != 'n' {
			if err := candidateValue(raw, prefix+"talkLimit", kind, &fields.TalkLimit); err != nil {
				return fields, err
			}
			if *fields.TalkLimit == 0 {
				return fields, core.OrchFieldInvalid(prefix+"talkLimit", "must be "+kind)
			}
		}
		fields.TalkLimitPresent = true
	}
	return fields, nil
}

func candidateTarget(raw jsontext.Value, field string) (core.OrchTarget, error) {
	var target core.OrchTarget
	prefix := field + "."
	wire, err := candidateObject(raw, prefix, "kind", "id", "pattern")
	if err != nil {
		return target, err
	}
	if target.Kind, err = candidateChoice(wire["kind"], prefix+"kind", "all", "identity", "pattern"); err != nil {
		return target, err
	}
	if len(wire["id"]) != 0 && target.Kind != "identity" {
		return target, core.OrchFieldInvalid(prefix+"id", "applies only to an identity target")
	}
	if len(wire["pattern"]) != 0 && target.Kind != "pattern" {
		return target, core.OrchFieldInvalid(prefix+"pattern", "applies only to a pattern target")
	}
	switch target.Kind {
	case "identity":
		id, err := candidateID(wire["id"], prefix+"id")
		target.ID = core.IdentityID(id)
		return target, err
	case "pattern":
		target.Pattern, err = candidateLabel(wire["pattern"], prefix+"pattern")
	}
	return target, err
}

func candidateSchedule(raw jsontext.Value) (core.OrchPlanSchedule, error) {
	var schedule core.OrchPlanSchedule
	wire, err := candidateObject(raw, "schedule.", "kind", "startMs", "endMs", "start", "end", "allDay",
		"anchorDate", "intervalWeeks", "weekdays")
	if err != nil {
		return schedule, err
	}
	if schedule.Kind, err = candidateChoice(wire["kind"], "schedule.kind", "always", "once", "daily", "weekly"); err != nil {
		return schedule, err
	}
	const milliseconds = "a whole number of Unix milliseconds"
	const clock = `a string such as "09:30"`
	type member struct {
		name, kind string
		out        any
	}
	var members []member
	switch schedule.Kind {
	case "once":
		members = []member{{"startMs", milliseconds, &schedule.StartMs}, {"endMs", milliseconds, &schedule.EndMs}}
	case "daily", "weekly":
		members = []member{{"start", clock, &schedule.Start}, {"end", clock, &schedule.End}}
		if len(wire["allDay"]) != 0 {
			members = append(members, member{"allDay", "true or false", &schedule.AllDay})
		}
		if schedule.Kind == "weekly" {
			members = append(members, member{"anchorDate", "a YYYY-MM-DD string", &schedule.AnchorDate},
				member{"intervalWeeks", "1 or 2", &schedule.IntervalWeeks},
				member{"weekdays", "a list of whole numbers from 1 to 7", &schedule.Weekdays})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(wire)) {
		if name != "kind" && !slices.ContainsFunc(members, func(m member) bool { return m.name == name }) {
			return schedule, core.OrchFieldInvalid("schedule."+name, "does not apply to the "+schedule.Kind+" kind")
		}
	}
	for _, m := range members {
		if err := candidateValue(wire[m.name], "schedule."+m.name, m.kind, m.out); err != nil {
			return schedule, err
		}
	}
	_, err = core.NormalizeOrchSchedule(schedule)
	return schedule, err
}

// candidateSyntax requires exactly one JSON value without duplicate members,
// and locates the first defect in the text.
func candidateSyntax(raw []byte) error {
	refuse := func(offset int64, field, reason, detail string) error {
		before := raw[:min(max(offset, 0), int64(len(raw)))]
		return &core.OrchInputError{Field: field, Reason: reason, Detail: detail, Cause: core.ErrOrchInput,
			Line:   bytes.Count(before, []byte{'\n'}) + 1,
			Column: utf8.RuneCount(before[bytes.LastIndexByte(before, '\n')+1:]) + 1}
	}
	decoder := jsontext.NewDecoder(bytes.NewReader(raw))
	_, err := decoder.ReadValue()
	if err == nil {
		end := decoder.InputOffset()
		if _, err = decoder.ReadToken(); errors.Is(err, io.EOF) {
			return nil
		}
		end += int64(len(raw[end:]) - len(bytes.TrimLeft(raw[end:], " \t\r\n")))
		return refuse(end, "", "invalid-json", "expected the end of the file")
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return refuse(0, "", "empty", "the file is empty")
	}
	var syntax *jsontext.SyntacticError
	if !errors.As(err, &syntax) {
		return refuse(int64(len(raw)), "", "invalid-json", "the JSON ends too early")
	}
	switch {
	case errors.Is(err, jsontext.ErrDuplicateName):
		return refuse(syntax.ByteOffset, candidatePath(syntax.JSONPointer), "duplicate", "appears more than once")
	case errors.Is(err, io.ErrUnexpectedEOF):
		return refuse(int64(len(raw)), "", "invalid-json", "the JSON ends too early")
	default:
		return refuse(syntax.ByteOffset, "", "invalid-json", "the text is not valid JSON")
	}
}

// candidatePath turns /targets/0/id into targets[0].id.
func candidatePath(pointer jsontext.Pointer) string {
	var path strings.Builder
	for token := range pointer.Tokens() {
		if token != "" && strings.Trim(token, "0123456789") == "" {
			path.WriteString("[" + token + "]")
			continue
		}
		if path.Len() > 0 {
			path.WriteByte('.')
		}
		path.WriteString(token)
	}
	return path.String()
}

// DecodeCandidate admits an exact plan document for an in-memory preview.
func DecodeCandidate(raw jsontext.Value) (core.OrchPlan, error) {
	return decodeCandidate(raw, "")
}

// decodeCandidate reads a plan document. A nonempty newID completes a new
// plan: it stands in for an omitted id, and revision 1 for an omitted revision.
func decodeCandidate(raw jsontext.Value, newID string) (core.OrchPlan, error) {
	if err := candidateSyntax(raw); err != nil {
		return core.OrchPlan{}, err
	}
	wire, err := candidateObject(raw, "", "id", "name", "revision", "priority", "enabled", "targets", "schedule", "fields", "members")
	if err != nil {
		return core.OrchPlan{}, err
	}
	plan := core.OrchPlan{ID: newID, Revision: 1, Members: make(map[core.IdentityID]core.OrchPolicyFields)}
	if len(wire["id"]) != 0 || newID == "" {
		if plan.ID, err = candidateID(wire["id"], "id"); err != nil {
			return core.OrchPlan{}, err
		}
	}
	if plan.Name, err = candidateLabel(wire["name"], "name"); err != nil {
		return core.OrchPlan{}, err
	}
	if len(wire["revision"]) != 0 || newID == "" {
		if err := candidateValue(wire["revision"], "revision", "a positive whole number", &plan.Revision); err != nil {
			return core.OrchPlan{}, err
		}
		if plan.Revision == 0 || !core.ValidJSSafeInteger(plan.Revision) {
			return core.OrchPlan{}, core.OrchFieldInvalid("revision", "must be a positive safe integer")
		}
	}
	if err := candidateValue(wire["priority"], "priority", "a 32-bit whole number", &plan.Priority); err != nil {
		return core.OrchPlan{}, err
	}
	if err := candidateValue(wire["enabled"], "enabled", "true or false", &plan.Enabled); err != nil {
		return core.OrchPlan{}, err
	}
	var targets []jsontext.Value
	if err := candidateValue(wire["targets"], "targets", "a list", &targets); err != nil {
		return core.OrchPlan{}, err
	}
	if len(targets) == 0 || len(targets) > core.OrchMaxMembers {
		return core.OrchPlan{}, core.OrchFieldInvalid("targets", fmt.Sprintf("must list 1 to %d targets", core.OrchMaxMembers))
	}
	for i, raw := range targets {
		target, err := candidateTarget(raw, fmt.Sprintf("targets[%d]", i))
		if err != nil {
			return core.OrchPlan{}, err
		}
		plan.Targets = append(plan.Targets, target)
	}
	if plan.Schedule, err = candidateSchedule(wire["schedule"]); err != nil {
		return core.OrchPlan{}, err
	}
	if plan.Fields, err = decodeCandidateFields(wire["fields"], "fields"); err != nil {
		return core.OrchPlan{}, err
	}
	if raw, ok := wire["members"]; ok {
		if err := candidateMembers(raw, plan.Members); err != nil {
			return core.OrchPlan{}, err
		}
	}
	return plan, boundCandidate(raw, plan)
}

func candidateMembers(raw jsontext.Value, out map[core.IdentityID]core.OrchPolicyFields) error {
	var members []jsontext.Value
	if err := candidateValue(raw, "members", "a list", &members); err != nil {
		return err
	}
	if len(members) > core.OrchMaxMembers {
		return core.OrchFieldInvalid("members", fmt.Sprintf("must list at most %d members", core.OrchMaxMembers))
	}
	for i, raw := range members {
		prefix := fmt.Sprintf("members[%d].", i)
		wire, err := candidateObject(raw, prefix, "identityId", "fields")
		if err != nil {
			return err
		}
		id, err := candidateID(wire["identityId"], prefix+"identityId")
		if err != nil {
			return err
		}
		if _, exists := out[core.IdentityID(id)]; exists {
			return candidateRefusal(prefix+"identityId", "duplicate", "is already listed in members")
		}
		if out[core.IdentityID(id)], err = decodeCandidateFields(wire["fields"], prefix+"fields"); err != nil {
			return err
		}
	}
	return nil
}

// boundCandidate applies the document limit to the canonical plan, with the
// members it may omit filled in.
func boundCandidate(raw jsontext.Value, plan core.OrchPlan) error {
	var document map[string]any
	if json.Unmarshal(raw, &document) != nil {
		return core.ErrOrchInput
	}
	document["id"], document["revision"] = plan.ID, plan.Revision
	if _, present := document["members"]; !present {
		document["members"] = []any{}
	}
	if plan.Schedule.Kind == "daily" || plan.Schedule.Kind == "weekly" {
		scheduleFields, ok := document["schedule"].(map[string]any)
		if !ok {
			return core.ErrOrchInput
		}
		scheduleFields["allDay"] = plan.Schedule.AllDay
	}
	canonical, err := json.Marshal(document)
	if err != nil {
		return core.ErrOrchInput
	}
	if len(canonical) > PlanDocumentLimit {
		return core.ErrOrchLimit
	}
	return nil
}

func ReadCandidateFile(path string) (core.OrchPlan, *core.RequestFailure) {
	return readCandidateFile(path, "")
}

// ReadNewPlanFile reads a plan to add. The file may omit id, which becomes
// newID, and revision, which becomes 1.
func ReadNewPlanFile(path, newID string) (core.OrchPlan, *core.RequestFailure) {
	return readCandidateFile(path, newID)
}

func readCandidateFile(path, newID string) (core.OrchPlan, *core.RequestFailure) {
	data, err := readOrchFile(path, PlanDocumentLimit)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		err = candidateRefusal("--file", "unreadable", "names "+path+", and there is no such file")
	case errors.Is(err, core.ErrOrchInput):
		err = candidateRefusal("--file", "unreadable", "must name a readable regular file, not a symbolic link")
	}
	var plan core.OrchPlan
	if err == nil {
		plan, err = decodeCandidate(data, newID)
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
		return nil, errors.Join(core.ErrOrchInput, err)
	}
	defer parent.Close()
	dir, err := parent.Open(".")
	if err != nil {
		return nil, core.ErrOrchInput
	}
	defer dir.Close()
	file, err := sys.OpenEntryNoFollow(dir, filepath.Base(path), os.O_RDONLY, 0)
	if err != nil {
		return nil, errors.Join(core.ErrOrchInput, err)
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
