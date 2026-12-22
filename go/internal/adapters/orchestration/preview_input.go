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
	"time"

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

func newOrchPlanID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", raw[0:4], raw[4:6], raw[6:8], raw[8:10], raw[10:16]), nil
}

func planInputFailure(field, reason string) *core.RequestFailure {
	changed := false
	return &core.RequestFailure{
		Code:    "ORCH_INPUT_INVALID",
		Message: fmt.Sprintf("Invalid plan input at %q: %s.", field, reason),
		Status:  1,
		Field:   field,
		Reason:  reason,
		Changed: &changed,
	}
}

func joinPath(prefix, key string) string {
	if prefix == "" {
		return key
	}
	return prefix + "." + key
}

func pathOr(fallback, path string) string {
	if path == "" {
		return fallback
	}
	return path
}

func bytePosition(raw []byte, offset int64) string {
	if offset < 0 {
		offset = 0
	}
	limit := min(int(offset), len(raw))
	line, col := 1, 1
	for _, b := range raw[:limit] {
		if b == '\n' {
			line++
			col = 1
		} else {
			col++
		}
	}
	return fmt.Sprintf("line %d, column %d", line, col)
}

func jsonPointerToPath(pointer string) string {
	pointer = strings.TrimPrefix(pointer, "/")
	if pointer == "" {
		return ""
	}
	parts := strings.Split(pointer, "/")
	var b strings.Builder
	for _, part := range parts {
		part = strings.NewReplacer("~1", "/", "~0", "~").Replace(part)
		if _, err := strconv.Atoi(part); err == nil && b.Len() > 0 {
			b.WriteByte('[')
			b.WriteString(part)
			b.WriteByte(']')
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('.')
		}
		b.WriteString(part)
	}
	return b.String()
}

func jsonSyntaxFailure(raw []byte, err error) *core.RequestFailure {
	var syn *jsontext.SyntacticError
	if errors.As(err, &syn) {
		if syn.Err != nil && strings.Contains(syn.Err.Error(), "duplicate") {
			field := jsonPointerToPath(string(syn.JSONPointer))
			if field == "" {
				field = bytePosition(raw, syn.ByteOffset)
			}
			return planInputFailure(field, "duplicate")
		}
		return planInputFailure(bytePosition(raw, syn.ByteOffset), "invalid json")
	}
	return planInputFailure("file", "invalid json")
}

func trimmedKind(raw jsontext.Value) jsontext.Kind {
	return jsontext.Value(bytes.TrimSpace(raw)).Kind()
}

func decodeObjectMap(raw jsontext.Value, prefix string) (map[string]jsontext.Value, *core.RequestFailure) {
	if trimmedKind(raw) != '{' {
		return nil, planInputFailure(pathOr("file", prefix), "expected object")
	}
	var obj map[string]jsontext.Value
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, jsonSyntaxFailure(raw, err)
	}
	return obj, nil
}

func checkAllowedKeys(obj map[string]jsontext.Value, prefix string, allowed ...string) *core.RequestFailure {
	for _, key := range slices.Sorted(maps.Keys(obj)) {
		if !slices.Contains(allowed, key) {
			return planInputFailure(joinPath(prefix, key), "unknown field")
		}
	}
	return nil
}

func decodeStringField(raw jsontext.Value, path string) (string, *core.RequestFailure) {
	if trimmedKind(raw) != '"' {
		return "", planInputFailure(path, "expected string")
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", planInputFailure(path, "expected string")
	}
	return value, nil
}

func decodeBoolField(raw jsontext.Value, path string) (bool, *core.RequestFailure) {
	kind := trimmedKind(raw)
	if kind != 't' && kind != 'f' {
		return false, planInputFailure(path, "expected boolean")
	}
	var value bool
	if err := json.Unmarshal(raw, &value); err != nil {
		return false, planInputFailure(path, "expected boolean")
	}
	return value, nil
}

func decodeInt32Field(raw jsontext.Value, path string) (int32, *core.RequestFailure) {
	if trimmedKind(raw) != '0' {
		return 0, planInputFailure(path, "expected integer")
	}
	var value int32
	if err := json.Unmarshal(raw, &value); err != nil {
		return 0, planInputFailure(path, "expected integer")
	}
	return value, nil
}

func decodeIntField(raw jsontext.Value, path string) (int, *core.RequestFailure) {
	if trimmedKind(raw) != '0' {
		return 0, planInputFailure(path, "expected integer")
	}
	var value int
	if err := json.Unmarshal(raw, &value); err != nil {
		return 0, planInputFailure(path, "expected integer")
	}
	return value, nil
}

func decodeUint64Field(raw jsontext.Value, path string) (uint64, *core.RequestFailure) {
	if trimmedKind(raw) != '0' {
		return 0, planInputFailure(path, "expected positive integer")
	}
	var value uint64
	if err := json.Unmarshal(raw, &value); err != nil {
		return 0, planInputFailure(path, "expected positive integer")
	}
	return value, nil
}

func decodeArrayField(raw jsontext.Value, path string) ([]jsontext.Value, *core.RequestFailure) {
	if trimmedKind(raw) != '[' {
		return nil, planInputFailure(path, "expected array")
	}
	var items []jsontext.Value
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, planInputFailure(path, "expected array")
	}
	return items, nil
}

// DecodeReceiving admits the plan and Digest variants without accepting
// unknown fields, a null interval, or an interval on a fieldless mode.
func DecodeReceiving(raw jsontext.Value, digest bool) (core.OrchReceiving, bool) {
	value, failure := decodeReceivingAt(raw, digest, "receiving")
	return value, failure == nil
}

func decodeReceivingAt(raw jsontext.Value, digest bool, prefix string) (core.OrchReceiving, *core.RequestFailure) {
	obj, failure := decodeObjectMap(raw, prefix)
	if failure != nil {
		return core.OrchReceiving{}, failure
	}
	modeRaw, ok := obj["mode"]
	if !ok {
		return core.OrchReceiving{}, planInputFailure(joinPath(prefix, "mode"), "missing")
	}
	modeStr, failure := decodeStringField(modeRaw, joinPath(prefix, "mode"))
	if failure != nil {
		return core.OrchReceiving{}, failure
	}
	value := core.OrchReceiving{Mode: core.OrchReceivingMode(modeStr)}
	switch value.Mode {
	case core.OrchReceivingDirect, core.OrchReceivingAuto:
		if failure := checkAllowedKeys(obj, prefix, "mode"); failure != nil {
			return core.OrchReceiving{}, failure
		}
		return value, nil
	case core.OrchReceivingUrgent, core.OrchReceivingHold:
		if digest {
			return core.OrchReceiving{}, planInputFailure(joinPath(prefix, "mode"), "must be direct, auto, or batch")
		}
		if failure := checkAllowedKeys(obj, prefix, "mode"); failure != nil {
			return core.OrchReceiving{}, failure
		}
		return value, nil
	case core.OrchReceivingBatch:
		if failure := checkAllowedKeys(obj, prefix, "mode", "intervalMs"); failure != nil {
			return core.OrchReceiving{}, failure
		}
		intervalRaw, ok := obj["intervalMs"]
		if !ok {
			return core.OrchReceiving{}, planInputFailure(joinPath(prefix, "intervalMs"), "missing")
		}
		interval, failure := decodeUint64Field(intervalRaw, joinPath(prefix, "intervalMs"))
		if failure != nil {
			return core.OrchReceiving{}, failure
		}
		if interval == 0 || !core.ValidJSSafeInteger(interval) {
			return core.OrchReceiving{}, planInputFailure(joinPath(prefix, "intervalMs"), "must be a positive safe integer")
		}
		if !digest && (interval > 86_400_000 || interval%60_000 != 0) {
			return core.OrchReceiving{}, planInputFailure(joinPath(prefix, "intervalMs"), "must be positive whole minutes up to 24 hours")
		}
		value.IntervalMs = interval
		return value, nil
	default:
		return core.OrchReceiving{}, planInputFailure(joinPath(prefix, "mode"), "must be direct, auto, urgent, hold, or batch")
	}
}

func decodeCandidateFieldsAt(raw jsontext.Value, prefix string) (core.OrchPolicyFields, *core.RequestFailure) {
	obj, failure := decodeObjectMap(raw, prefix)
	if failure != nil {
		return core.OrchPolicyFields{}, failure
	}
	if failure := checkAllowedKeys(obj, prefix, "state", "receiving", "sending", "routine", "talkLimit"); failure != nil {
		return core.OrchPolicyFields{}, failure
	}
	var fields core.OrchPolicyFields
	if stateRaw, ok := obj["state"]; ok {
		stateStr, failure := decodeStringField(stateRaw, joinPath(prefix, "state"))
		if failure != nil {
			return fields, failure
		}
		state := core.OrchState(stateStr)
		if state != "awake" && state != "low" && state != "focus" && state != "sleep" {
			return fields, planInputFailure(joinPath(prefix, "state"), "must be awake, low, focus, or sleep")
		}
		fields.State = &state
	}
	if recRaw, ok := obj["receiving"]; ok {
		receiving, failure := decodeReceivingAt(recRaw, false, joinPath(prefix, "receiving"))
		if failure != nil {
			return fields, failure
		}
		fields.Receiving = &receiving
	}
	if sendRaw, ok := obj["sending"]; ok {
		sendStr, failure := decodeStringField(sendRaw, joinPath(prefix, "sending"))
		if failure != nil {
			return fields, failure
		}
		sending := core.OrchSending(sendStr)
		if sending != "anyone" && sending != "leads" && sending != "paused" {
			return fields, planInputFailure(joinPath(prefix, "sending"), "must be anyone, leads, or paused")
		}
		fields.Sending = &sending
	}
	if routineRaw, ok := obj["routine"]; ok {
		routineStr, failure := decodeStringField(routineRaw, joinPath(prefix, "routine"))
		if failure != nil {
			return fields, failure
		}
		routine := core.OrchRoutine(routineStr)
		if routine != core.OrchRoutineRun && routine != core.OrchRoutineHold {
			return fields, planInputFailure(joinPath(prefix, "routine"), "must be run or hold")
		}
		fields.Routine = &routine
	}
	if limitRaw, ok := obj["talkLimit"]; ok {
		path := joinPath(prefix, "talkLimit")
		if trimmedKind(limitRaw) == 'n' {
			fields.TalkLimit = nil
		} else {
			if trimmedKind(limitRaw) != '0' {
				return fields, planInputFailure(path, "expected positive integer or null")
			}
			var limit uint32
			if err := json.Unmarshal(limitRaw, &limit); err != nil {
				return fields, planInputFailure(path, "expected positive integer or null")
			}
			if limit == 0 {
				return fields, planInputFailure(path, "must be greater than 0")
			}
			fields.TalkLimit = &limit
		}
		fields.TalkLimitPresent = true
	}
	return fields, nil
}

func candidateTargetAt(raw jsontext.Value, prefix string) (core.OrchTarget, *core.RequestFailure) {
	obj, failure := decodeObjectMap(raw, prefix)
	if failure != nil {
		return core.OrchTarget{}, failure
	}
	kindRaw, ok := obj["kind"]
	if !ok {
		return core.OrchTarget{}, planInputFailure(joinPath(prefix, "kind"), "missing")
	}
	kind, failure := decodeStringField(kindRaw, joinPath(prefix, "kind"))
	if failure != nil {
		return core.OrchTarget{}, failure
	}
	target := core.OrchTarget{Kind: kind}
	switch target.Kind {
	case "all":
		if failure := checkAllowedKeys(obj, prefix, "kind"); failure != nil {
			return target, failure
		}
		return target, nil
	case "identity":
		if failure := checkAllowedKeys(obj, prefix, "kind", "id"); failure != nil {
			return target, failure
		}
		idRaw, ok := obj["id"]
		if !ok {
			return target, planInputFailure(joinPath(prefix, "id"), "missing")
		}
		idStr, failure := decodeStringField(idRaw, joinPath(prefix, "id"))
		if failure != nil {
			return target, failure
		}
		if !canonicalOrchID(idStr) {
			return target, planInputFailure(joinPath(prefix, "id"), "must be a canonical non-nil UUID")
		}
		target.ID = core.IdentityID(idStr)
		return target, nil
	case "pattern":
		if failure := checkAllowedKeys(obj, prefix, "kind", "pattern"); failure != nil {
			return target, failure
		}
		patRaw, ok := obj["pattern"]
		if !ok {
			return target, planInputFailure(joinPath(prefix, "pattern"), "missing")
		}
		pattern, failure := decodeStringField(patRaw, joinPath(prefix, "pattern"))
		if failure != nil {
			return target, failure
		}
		if !validOrchLabel(&pattern, 80) {
			return target, planInputFailure(joinPath(prefix, "pattern"), "must be a non-empty string up to 80 bytes without control characters")
		}
		target.Pattern = pattern
		return target, nil
	default:
		return target, planInputFailure(joinPath(prefix, "kind"), "must be all, identity, or pattern")
	}
}

func validClockHHMM(value string) bool {
	clock, err := time.Parse("15:04", value)
	return err == nil && clock.Format("15:04") == value
}

func candidateScheduleAt(raw jsontext.Value, prefix string) (core.OrchPlanSchedule, *core.RequestFailure) {
	obj, failure := decodeObjectMap(raw, prefix)
	if failure != nil {
		return core.OrchPlanSchedule{}, failure
	}
	kindRaw, ok := obj["kind"]
	if !ok {
		return core.OrchPlanSchedule{}, planInputFailure(joinPath(prefix, "kind"), "missing")
	}
	kind, failure := decodeStringField(kindRaw, joinPath(prefix, "kind"))
	if failure != nil {
		return core.OrchPlanSchedule{}, failure
	}
	schedule := core.OrchPlanSchedule{Kind: kind}
	switch kind {
	case "always":
		if failure := checkAllowedKeys(obj, prefix, "kind"); failure != nil {
			return schedule, failure
		}
	case "once":
		if failure := checkAllowedKeys(obj, prefix, "kind", "startMs", "endMs"); failure != nil {
			return schedule, failure
		}
		startRaw, ok := obj["startMs"]
		if !ok {
			return schedule, planInputFailure(joinPath(prefix, "startMs"), "missing")
		}
		startMs, failure := decodeUint64Field(startRaw, joinPath(prefix, "startMs"))
		if failure != nil {
			return schedule, failure
		}
		if startMs == 0 || !core.ValidJSSafeInteger(startMs) {
			return schedule, planInputFailure(joinPath(prefix, "startMs"), "must be a positive safe integer")
		}
		endRaw, ok := obj["endMs"]
		if !ok {
			return schedule, planInputFailure(joinPath(prefix, "endMs"), "missing")
		}
		endMs, failure := decodeUint64Field(endRaw, joinPath(prefix, "endMs"))
		if failure != nil {
			return schedule, failure
		}
		if !core.ValidJSSafeInteger(endMs) {
			return schedule, planInputFailure(joinPath(prefix, "endMs"), "must be a safe integer")
		}
		if endMs <= startMs {
			return schedule, planInputFailure(joinPath(prefix, "endMs"), "must be after startMs")
		}
		schedule.StartMs, schedule.EndMs = startMs, endMs
	case "daily", "weekly":
		if kind == "daily" {
			if failure := checkAllowedKeys(obj, prefix, "kind", "start", "end", "allDay"); failure != nil {
				return schedule, failure
			}
		} else {
			if failure := checkAllowedKeys(obj, prefix, "kind", "start", "end", "allDay", "anchorDate", "intervalWeeks", "weekdays"); failure != nil {
				return schedule, failure
			}
		}
		startRaw, ok := obj["start"]
		if !ok {
			return schedule, planInputFailure(joinPath(prefix, "start"), "missing")
		}
		startStr, failure := decodeStringField(startRaw, joinPath(prefix, "start"))
		if failure != nil {
			return schedule, failure
		}
		if !validClockHHMM(startStr) {
			return schedule, planInputFailure(joinPath(prefix, "start"), "must be HH:MM")
		}
		endRaw, ok := obj["end"]
		if !ok {
			return schedule, planInputFailure(joinPath(prefix, "end"), "missing")
		}
		endStr, failure := decodeStringField(endRaw, joinPath(prefix, "end"))
		if failure != nil {
			return schedule, failure
		}
		if !validClockHHMM(endStr) {
			return schedule, planInputFailure(joinPath(prefix, "end"), "must be HH:MM")
		}
		if allDayRaw, ok := obj["allDay"]; ok {
			allDay, failure := decodeBoolField(allDayRaw, joinPath(prefix, "allDay"))
			if failure != nil {
				return schedule, failure
			}
			schedule.AllDay = allDay
		}
		if !schedule.AllDay && startStr == endStr {
			return schedule, planInputFailure(joinPath(prefix, "end"), "must differ from start unless allDay is true")
		}
		schedule.Start, schedule.End = startStr, endStr
		if kind == "weekly" {
			anchorRaw, ok := obj["anchorDate"]
			if !ok {
				return schedule, planInputFailure(joinPath(prefix, "anchorDate"), "missing")
			}
			anchorStr, failure := decodeStringField(anchorRaw, joinPath(prefix, "anchorDate"))
			if failure != nil {
				return schedule, failure
			}
			day, err := time.Parse(time.DateOnly, anchorStr)
			if err != nil || day.Format(time.DateOnly) != anchorStr {
				return schedule, planInputFailure(joinPath(prefix, "anchorDate"), "must be YYYY-MM-DD")
			}
			schedule.AnchorDate = anchorStr

			intervalRaw, ok := obj["intervalWeeks"]
			if !ok {
				return schedule, planInputFailure(joinPath(prefix, "intervalWeeks"), "missing")
			}
			intervalWeeks, failure := decodeIntField(intervalRaw, joinPath(prefix, "intervalWeeks"))
			if failure != nil {
				return schedule, failure
			}
			if intervalWeeks != 1 && intervalWeeks != 2 {
				return schedule, planInputFailure(joinPath(prefix, "intervalWeeks"), "must be 1 or 2")
			}
			schedule.IntervalWeeks = uint8(intervalWeeks)

			weekdaysRaw, ok := obj["weekdays"]
			if !ok {
				return schedule, planInputFailure(joinPath(prefix, "weekdays"), "missing")
			}
			items, failure := decodeArrayField(weekdaysRaw, joinPath(prefix, "weekdays"))
			if failure != nil {
				return schedule, failure
			}
			if len(items) == 0 || len(items) > 7 {
				return schedule, planInputFailure(joinPath(prefix, "weekdays"), "must have 1 to 7 entries")
			}
			var seen [8]bool
			schedule.Weekdays = make([]int, 0, len(items))
			for i, item := range items {
				itemPath := fmt.Sprintf("%s[%d]", joinPath(prefix, "weekdays"), i)
				w, failure := decodeIntField(item, itemPath)
				if failure != nil {
					return schedule, failure
				}
				if w < 1 || w > 7 {
					return schedule, planInputFailure(itemPath, "must be between 1 and 7")
				}
				if seen[w] {
					return schedule, planInputFailure(itemPath, "duplicate")
				}
				seen[w] = true
				schedule.Weekdays = append(schedule.Weekdays, w)
			}
		}
	default:
		return schedule, planInputFailure(joinPath(prefix, "kind"), "must be always, once, daily, or weekly")
	}
	if _, err := core.NormalizeOrchSchedule(schedule); err != nil {
		return schedule, planInputFailure(prefix, "invalid schedule")
	}
	return schedule, nil
}

// DecodeCandidate admits an exact plan document for an in-memory preview or plan set.
func DecodeCandidate(raw jsontext.Value) (core.OrchPlan, error) {
	return decodeCandidate(raw, false)
}

// DecodeCandidateForAdd admits a plan document for plan add, generating a canonical
// UUID when id is omitted and defaulting revision to 1 when omitted.
func DecodeCandidateForAdd(raw jsontext.Value) (core.OrchPlan, error) {
	return decodeCandidate(raw, true)
}

func decodeCandidate(raw jsontext.Value, forAdd bool) (core.OrchPlan, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return core.OrchPlan{}, planInputFailure("file", "empty")
	}
	var checked jsontext.Value
	if err := json.Unmarshal(raw, &checked); err != nil {
		return core.OrchPlan{}, jsonSyntaxFailure(raw, err)
	}
	obj, failure := decodeObjectMap(raw, "")
	if failure != nil {
		return core.OrchPlan{}, failure
	}
	if failure := checkAllowedKeys(obj, "", "id", "name", "revision", "priority", "enabled", "targets", "schedule", "fields", "members"); failure != nil {
		return core.OrchPlan{}, failure
	}

	var id string
	if idRaw, ok := obj["id"]; ok {
		id, failure = decodeStringField(idRaw, "id")
		if failure != nil {
			return core.OrchPlan{}, failure
		}
		if !canonicalOrchID(id) {
			return core.OrchPlan{}, planInputFailure("id", "must be a canonical non-nil UUID")
		}
	} else if forAdd {
		var err error
		id, err = newOrchPlanID()
		if err != nil {
			return core.OrchPlan{}, err
		}
	} else {
		return core.OrchPlan{}, planInputFailure("id", "missing")
	}

	nameRaw, ok := obj["name"]
	if !ok {
		return core.OrchPlan{}, planInputFailure("name", "missing")
	}
	name, failure := decodeStringField(nameRaw, "name")
	if failure != nil {
		return core.OrchPlan{}, failure
	}
	if !validOrchLabel(&name, 80) {
		return core.OrchPlan{}, planInputFailure("name", "must be a non-empty string up to 80 bytes without control characters")
	}

	var revision uint64
	if revRaw, ok := obj["revision"]; ok {
		revision, failure = decodeUint64Field(revRaw, "revision")
		if failure != nil {
			return core.OrchPlan{}, failure
		}
		if revision == 0 || !core.ValidJSSafeInteger(revision) {
			return core.OrchPlan{}, planInputFailure("revision", "must be a positive safe integer")
		}
		if forAdd && revision != 1 {
			return core.OrchPlan{}, planInputFailure("revision", "must be 1 for a new plan")
		}
	} else if forAdd {
		revision = 1
	} else {
		return core.OrchPlan{}, planInputFailure("revision", "missing")
	}

	prioRaw, ok := obj["priority"]
	if !ok {
		return core.OrchPlan{}, planInputFailure("priority", "missing")
	}
	priority, failure := decodeInt32Field(prioRaw, "priority")
	if failure != nil {
		return core.OrchPlan{}, failure
	}

	enabledRaw, ok := obj["enabled"]
	if !ok {
		return core.OrchPlan{}, planInputFailure("enabled", "missing")
	}
	enabled, failure := decodeBoolField(enabledRaw, "enabled")
	if failure != nil {
		return core.OrchPlan{}, failure
	}

	targetsRaw, ok := obj["targets"]
	if !ok {
		return core.OrchPlan{}, planInputFailure("targets", "missing")
	}
	targetItems, failure := decodeArrayField(targetsRaw, "targets")
	if failure != nil {
		return core.OrchPlan{}, failure
	}
	if len(targetItems) == 0 {
		return core.OrchPlan{}, planInputFailure("targets", "must not be empty")
	}
	if len(targetItems) > core.OrchMaxMembers {
		return core.OrchPlan{}, planInputFailure("targets", "too many targets")
	}

	schedRaw, ok := obj["schedule"]
	if !ok {
		return core.OrchPlan{}, planInputFailure("schedule", "missing")
	}
	schedule, failure := candidateScheduleAt(schedRaw, "schedule")
	if failure != nil {
		return core.OrchPlan{}, failure
	}

	fieldsRaw, ok := obj["fields"]
	if !ok {
		return core.OrchPlan{}, planInputFailure("fields", "missing")
	}
	fields, failure := decodeCandidateFieldsAt(fieldsRaw, "fields")
	if failure != nil {
		return core.OrchPlan{}, failure
	}

	plan := core.OrchPlan{
		ID:       id,
		Name:     name,
		Revision: revision,
		Priority: priority,
		Enabled:  enabled,
		Schedule: schedule,
		Fields:   fields,
		Members:  make(map[core.IdentityID]core.OrchPolicyFields),
	}
	for i, item := range targetItems {
		target, failure := candidateTargetAt(item, fmt.Sprintf("targets[%d]", i))
		if failure != nil {
			return core.OrchPlan{}, failure
		}
		plan.Targets = append(plan.Targets, target)
	}
	if membersRaw, ok := obj["members"]; ok {
		memberItems, failure := decodeArrayField(membersRaw, "members")
		if failure != nil {
			return core.OrchPlan{}, failure
		}
		if len(memberItems) > core.OrchMaxMembers {
			return core.OrchPlan{}, planInputFailure("members", "too many members")
		}
		for i, item := range memberItems {
			memberPrefix := fmt.Sprintf("members[%d]", i)
			memberObj, failure := decodeObjectMap(item, memberPrefix)
			if failure != nil {
				return core.OrchPlan{}, failure
			}
			if failure := checkAllowedKeys(memberObj, memberPrefix, "identityId", "fields"); failure != nil {
				return core.OrchPlan{}, failure
			}
			memberIDRaw, ok := memberObj["identityId"]
			if !ok {
				return core.OrchPlan{}, planInputFailure(joinPath(memberPrefix, "identityId"), "missing")
			}
			memberIDStr, failure := decodeStringField(memberIDRaw, joinPath(memberPrefix, "identityId"))
			if failure != nil {
				return core.OrchPlan{}, failure
			}
			if !canonicalOrchID(memberIDStr) {
				return core.OrchPlan{}, planInputFailure(joinPath(memberPrefix, "identityId"), "must be a canonical non-nil UUID")
			}
			memberID := core.IdentityID(memberIDStr)
			if _, exists := plan.Members[memberID]; exists {
				return core.OrchPlan{}, planInputFailure(joinPath(memberPrefix, "identityId"), "duplicate")
			}
			memberFieldsRaw, ok := memberObj["fields"]
			if !ok {
				return core.OrchPlan{}, planInputFailure(joinPath(memberPrefix, "fields"), "missing")
			}
			memberFields, failure := decodeCandidateFieldsAt(memberFieldsRaw, joinPath(memberPrefix, "fields"))
			if failure != nil {
				return core.OrchPlan{}, failure
			}
			plan.Members[memberID] = memberFields
		}
	}

	var document map[string]any
	if err := json.Unmarshal(raw, &document); err != nil {
		return core.OrchPlan{}, jsonSyntaxFailure(raw, err)
	}
	document["id"] = plan.ID
	document["revision"] = plan.Revision
	if _, present := document["members"]; !present {
		document["members"] = []any{}
	}
	if schedule.Kind == "daily" || schedule.Kind == "weekly" {
		scheduleFields, ok := document["schedule"].(map[string]any)
		if !ok {
			return core.OrchPlan{}, planInputFailure("schedule", "expected object")
		}
		scheduleFields["allDay"] = schedule.AllDay
	}
	canonical, err := json.Marshal(document)
	if err != nil {
		return core.OrchPlan{}, planInputFailure("file", "invalid json")
	}
	if len(canonical) > PlanDocumentLimit {
		return core.OrchPlan{}, core.ErrOrchLimit
	}
	return plan, nil
}

func ReadCandidateFile(path string) (core.OrchPlan, *core.RequestFailure) {
	return readCandidateFileWithMode(path, false)
}

func ReadPlanAddCandidateFile(path string) (core.OrchPlan, *core.RequestFailure) {
	return readCandidateFileWithMode(path, true)
}

func readCandidateFileWithMode(path string, forAdd bool) (core.OrchPlan, *core.RequestFailure) {
	data, err := readOrchFile(path, PlanDocumentLimit)
	if err != nil {
		if errors.Is(err, core.ErrOrchInput) {
			return core.OrchPlan{}, planInputFailure("file", "unreadable or not a regular file")
		}
		return core.OrchPlan{}, readFailure(err)
	}
	plan, err := decodeCandidate(data, forAdd)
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
