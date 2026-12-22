package orchestration

import (
	"bytes"
	"crypto/rand"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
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

func newOrchUUID() string {
	var data [16]byte
	rand.Read(data[:])
	data[6] = data[6]&0x0f | 0x40
	data[8] = data[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", data[:4], data[4:6], data[6:8], data[8:10], data[10:])
}

func invalidPlanInput(field, reason, detail string) *core.RequestFailure {
	changed := false
	message := "Invalid plan input"
	if field != "" {
		message += " at " + field
	}
	message += ": " + detail + "."
	return &core.RequestFailure{
		Code:    "ORCH_INPUT_INVALID",
		Message: message,
		Status:  1,
		Field:   field,
		Reason:  reason,
		Changed: &changed,
	}
}

func joinField(base, name string) string {
	if base == "" {
		return name
	}
	return base + "." + name
}

func formatJSONPointer(ptr jsontext.Pointer) string {
	var b strings.Builder
	for tok := range ptr.Tokens() {
		if isDecimalToken(tok) && b.Len() > 0 {
			b.WriteByte('[')
			b.WriteString(tok)
			b.WriteByte(']')
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('.')
		}
		b.WriteString(tok)
	}
	if b.Len() == 0 {
		return "$"
	}
	return b.String()
}

func isDecimalToken(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func byteOffsetLineCol(data []byte, offset int64) (line, col int) {
	if offset < 0 {
		offset = 0
	}
	if offset > int64(len(data)) {
		offset = int64(len(data))
	}
	prefix := data[:offset]
	line = 1 + bytes.Count(prefix, []byte{'\n'})
	lastNL := bytes.LastIndexByte(prefix, '\n')
	col = 1 + utf8.RuneCount(prefix[lastNL+1:])
	return line, col
}

func validateJSONDocument(raw []byte) (jsontext.Value, *core.RequestFailure) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, invalidPlanInput("file", "empty", "file is empty")
	}
	dec := jsontext.NewDecoder(bytes.NewReader(raw))
	val, err := dec.ReadValue()
	if err != nil {
		var synErr *jsontext.SyntacticError
		if errors.As(err, &synErr) {
			if errors.Is(synErr.Err, jsontext.ErrDuplicateName) {
				field := formatJSONPointer(synErr.JSONPointer)
				return nil, invalidPlanInput(field, "duplicate", "duplicate field")
			}
			line, col := byteOffsetLineCol(raw, synErr.ByteOffset)
			return nil, invalidPlanInput(fmt.Sprintf("line %d, column %d", line, col), "invalid_json", "invalid JSON")
		}
		return nil, invalidPlanInput("line 1, column 1", "invalid_json", "invalid JSON")
	}
	cloned := bytes.Clone(val)
	after := dec.InputOffset()
	if _, err := dec.ReadToken(); err != io.EOF {
		offset := after
		var synErr *jsontext.SyntacticError
		if errors.As(err, &synErr) {
			offset = synErr.ByteOffset
		} else {
			for offset < int64(len(raw)) {
				switch raw[offset] {
				case ' ', '\t', '\r', '\n':
					offset++
				default:
					goto doneSkip
				}
			}
		}
	doneSkip:
		line, col := byteOffsetLineCol(raw, offset)
		return nil, invalidPlanInput(fmt.Sprintf("line %d, column %d", line, col), "invalid_json", "trailing content after JSON value")
	}
	return cloned, nil
}

// readObjectMembers decodes a validated JSON object into its members while
// preserving key order for deterministic error reporting.
func readObjectMembers(path string, raw jsontext.Value) ([]string, map[string]jsontext.Value, *core.RequestFailure) {
	label := path
	if label == "" {
		label = "$"
	}
	if raw.Kind() != '{' {
		return nil, nil, invalidPlanInput(label, "wrong_type", "expected object")
	}
	dec := jsontext.NewDecoder(bytes.NewReader(raw))
	if _, err := dec.ReadToken(); err != nil {
		return nil, nil, invalidPlanInput(label, "invalid_json", "invalid JSON")
	}
	var keys []string
	members := make(map[string]jsontext.Value)
	for dec.PeekKind() != '}' {
		tok, err := dec.ReadToken()
		if err != nil {
			return nil, nil, invalidPlanInput(label, "invalid_json", "invalid JSON")
		}
		key := tok.String()
		val, err := dec.ReadValue()
		if err != nil {
			return nil, nil, invalidPlanInput(joinField(path, key), "invalid_json", "invalid JSON")
		}
		keys = append(keys, key)
		members[key] = bytes.TrimSpace(bytes.Clone(val))
	}
	return keys, members, nil
}

func rejectUnknownMembers(path string, keys []string, allowed ...string) *core.RequestFailure {
	for _, key := range keys {
		if !slices.Contains(allowed, key) {
			return invalidPlanInput(joinField(path, key), "unknown", "unknown field")
		}
	}
	return nil
}

func decodeJSONString(field string, raw jsontext.Value) (string, *core.RequestFailure) {
	if raw.Kind() != '"' {
		return "", invalidPlanInput(field, "wrong_type", "expected string")
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return "", invalidPlanInput(field, "invalid", "invalid string")
	}
	return value, nil
}

func decodeJSONBool(field string, raw jsontext.Value) (bool, *core.RequestFailure) {
	if raw.Kind() != 't' && raw.Kind() != 'f' {
		return false, invalidPlanInput(field, "wrong_type", "expected boolean")
	}
	var value bool
	if json.Unmarshal(raw, &value) != nil {
		return false, invalidPlanInput(field, "invalid", "invalid boolean")
	}
	return value, nil
}

func decodeJSONInt32(field string, raw jsontext.Value) (int32, *core.RequestFailure) {
	if raw.Kind() != '0' || bytes.ContainsAny(raw, ".eE") {
		return 0, invalidPlanInput(field, "wrong_type", "expected 32-bit integer")
	}
	value, err := strconv.ParseInt(string(raw), 10, 32)
	if err != nil {
		return 0, invalidPlanInput(field, "invalid", "must be a 32-bit integer")
	}
	return int32(value), nil
}

func decodeJSONUint32(field string, raw jsontext.Value) (uint32, *core.RequestFailure) {
	if raw.Kind() != '0' || bytes.ContainsAny(raw, ".eE") {
		return 0, invalidPlanInput(field, "wrong_type", "expected positive integer")
	}
	if len(raw) > 0 && raw[0] == '-' {
		return 0, invalidPlanInput(field, "invalid", "must be a positive 32-bit integer")
	}
	value, err := strconv.ParseUint(string(raw), 10, 32)
	if err != nil {
		return 0, invalidPlanInput(field, "invalid", "must be a positive 32-bit integer")
	}
	return uint32(value), nil
}

func decodeJSONUint64(field string, raw jsontext.Value) (uint64, *core.RequestFailure) {
	if raw.Kind() != '0' || bytes.ContainsAny(raw, ".eE") {
		return 0, invalidPlanInput(field, "wrong_type", "expected non-negative integer")
	}
	if len(raw) > 0 && raw[0] == '-' {
		return 0, invalidPlanInput(field, "invalid", "must be a non-negative integer")
	}
	value, err := strconv.ParseUint(string(raw), 10, 64)
	if err != nil {
		return 0, invalidPlanInput(field, "invalid", "must be a non-negative integer")
	}
	return value, nil
}

func decodeJSONArray(field string, raw jsontext.Value) ([]jsontext.Value, *core.RequestFailure) {
	if raw.Kind() != '[' {
		return nil, invalidPlanInput(field, "wrong_type", "expected array")
	}
	var items []jsontext.Value
	if json.Unmarshal(raw, &items) != nil {
		return nil, invalidPlanInput(field, "invalid", "invalid array")
	}
	for i := range items {
		items[i] = bytes.TrimSpace(items[i])
	}
	return items, nil
}

func validClockHHMM(value string) bool {
	clock, err := time.Parse("15:04", value)
	return err == nil && clock.Format("15:04") == value
}

// DecodeReceiving admits the plan and Digest variants without accepting
// unknown fields, a null interval, or an interval on a fieldless mode.
func DecodeReceiving(raw jsontext.Value, digest bool) (core.OrchReceiving, bool) {
	val, problem := validateJSONDocument(raw)
	if problem != nil {
		return core.OrchReceiving{}, false
	}
	receiving, problem := decodeReceivingAt("", val, digest)
	return receiving, problem == nil
}

func decodeReceivingAt(path string, raw jsontext.Value, digest bool) (core.OrchReceiving, *core.RequestFailure) {
	keys, members, problem := readObjectMembers(path, raw)
	if problem != nil {
		return core.OrchReceiving{}, problem
	}
	if problem := rejectUnknownMembers(path, keys, "mode", "intervalMs"); problem != nil {
		return core.OrchReceiving{}, problem
	}
	modeField := joinField(path, "mode")
	rawMode, hasMode := members["mode"]
	if !hasMode {
		return core.OrchReceiving{}, invalidPlanInput(modeField, "missing", "missing required field")
	}
	modeText, problem := decodeJSONString(modeField, rawMode)
	if problem != nil {
		return core.OrchReceiving{}, problem
	}
	value := core.OrchReceiving{Mode: core.OrchReceivingMode(modeText)}
	rawInterval, hasInterval := members["intervalMs"]
	intervalField := joinField(path, "intervalMs")
	switch value.Mode {
	case core.OrchReceivingDirect, core.OrchReceivingAuto:
		if hasInterval {
			return core.OrchReceiving{}, invalidPlanInput(intervalField, "invalid", "not allowed for this receiving mode")
		}
		return value, nil
	case core.OrchReceivingUrgent, core.OrchReceivingHold:
		if digest {
			return core.OrchReceiving{}, invalidPlanInput(modeField, "invalid", "mode is not allowed here")
		}
		if hasInterval {
			return core.OrchReceiving{}, invalidPlanInput(intervalField, "invalid", "not allowed for this receiving mode")
		}
		return value, nil
	case core.OrchReceivingBatch:
		if !hasInterval {
			return core.OrchReceiving{}, invalidPlanInput(intervalField, "missing", "missing required field")
		}
		intervalMs, problem := decodeJSONUint64(intervalField, rawInterval)
		if problem != nil {
			return core.OrchReceiving{}, problem
		}
		if intervalMs == 0 || !core.ValidJSSafeInteger(intervalMs) {
			return core.OrchReceiving{}, invalidPlanInput(intervalField, "invalid", "must be a positive safe integer")
		}
		if !digest && (intervalMs > 86_400_000 || intervalMs%60_000 != 0) {
			return core.OrchReceiving{}, invalidPlanInput(intervalField, "invalid", "must be a positive whole-minute duration of at most 24 hours")
		}
		value.IntervalMs = intervalMs
		return value, nil
	default:
		return core.OrchReceiving{}, invalidPlanInput(modeField, "invalid", "must be \"direct\", \"auto\", \"urgent\", \"hold\", or \"batch\"")
	}
}

func decodeCandidateFieldsAt(path string, raw jsontext.Value) (core.OrchPolicyFields, *core.RequestFailure) {
	keys, members, problem := readObjectMembers(path, raw)
	if problem != nil {
		return core.OrchPolicyFields{}, problem
	}
	if problem := rejectUnknownMembers(path, keys, "state", "receiving", "sending", "routine", "talkLimit"); problem != nil {
		return core.OrchPolicyFields{}, problem
	}
	var fields core.OrchPolicyFields
	if rawState, ok := members["state"]; ok {
		field := joinField(path, "state")
		text, problem := decodeJSONString(field, rawState)
		if problem != nil {
			return fields, problem
		}
		state := core.OrchState(text)
		if state != "awake" && state != "low" && state != "focus" && state != "sleep" {
			return fields, invalidPlanInput(field, "invalid", "must be \"awake\", \"low\", \"focus\", or \"sleep\"")
		}
		fields.State = &state
	}
	if rawReceiving, ok := members["receiving"]; ok {
		receiving, problem := decodeReceivingAt(joinField(path, "receiving"), rawReceiving, false)
		if problem != nil {
			return fields, problem
		}
		fields.Receiving = &receiving
	}
	if rawSending, ok := members["sending"]; ok {
		field := joinField(path, "sending")
		text, problem := decodeJSONString(field, rawSending)
		if problem != nil {
			return fields, problem
		}
		sending := core.OrchSending(text)
		if sending != "anyone" && sending != "leads" && sending != "paused" {
			return fields, invalidPlanInput(field, "invalid", "must be \"anyone\", \"leads\", or \"paused\"")
		}
		fields.Sending = &sending
	}
	if rawRoutine, ok := members["routine"]; ok {
		field := joinField(path, "routine")
		text, problem := decodeJSONString(field, rawRoutine)
		if problem != nil {
			return fields, problem
		}
		routine := core.OrchRoutine(text)
		if routine != core.OrchRoutineRun && routine != core.OrchRoutineHold {
			return fields, invalidPlanInput(field, "invalid", "must be \"run\" or \"hold\"")
		}
		fields.Routine = &routine
	}
	if rawTalkLimit, ok := members["talkLimit"]; ok {
		field := joinField(path, "talkLimit")
		if rawTalkLimit.Kind() != 'n' {
			limit, problem := decodeJSONUint32(field, rawTalkLimit)
			if problem != nil {
				return fields, problem
			}
			if limit == 0 {
				return fields, invalidPlanInput(field, "invalid", "must be a positive 32-bit integer or null")
			}
			fields.TalkLimit = &limit
		}
		fields.TalkLimitPresent = true
	}
	return fields, nil
}

func candidateTargetAt(path string, raw jsontext.Value) (core.OrchTarget, *core.RequestFailure) {
	keys, members, problem := readObjectMembers(path, raw)
	if problem != nil {
		return core.OrchTarget{}, problem
	}
	if problem := rejectUnknownMembers(path, keys, "kind", "id", "pattern"); problem != nil {
		return core.OrchTarget{}, problem
	}
	kindField := joinField(path, "kind")
	rawKind, hasKind := members["kind"]
	if !hasKind {
		return core.OrchTarget{}, invalidPlanInput(kindField, "missing", "missing required field")
	}
	kind, problem := decodeJSONString(kindField, rawKind)
	if problem != nil {
		return core.OrchTarget{}, problem
	}
	rawID, hasID := members["id"]
	rawPattern, hasPattern := members["pattern"]
	target := core.OrchTarget{Kind: kind}
	switch kind {
	case "all":
		if hasID {
			return target, invalidPlanInput(joinField(path, "id"), "invalid", "not allowed for target kind \"all\"")
		}
		if hasPattern {
			return target, invalidPlanInput(joinField(path, "pattern"), "invalid", "not allowed for target kind \"all\"")
		}
		return target, nil
	case "identity":
		if hasPattern {
			return target, invalidPlanInput(joinField(path, "pattern"), "invalid", "not allowed for target kind \"identity\"")
		}
		idField := joinField(path, "id")
		if !hasID {
			return target, invalidPlanInput(idField, "missing", "missing required field")
		}
		id, problem := decodeJSONString(idField, rawID)
		if problem != nil {
			return target, problem
		}
		if !canonicalOrchID(id) {
			return target, invalidPlanInput(idField, "invalid", "must be a non-nil canonical UUID")
		}
		target.ID = core.IdentityID(id)
		return target, nil
	case "pattern":
		if hasID {
			return target, invalidPlanInput(joinField(path, "id"), "invalid", "not allowed for target kind \"pattern\"")
		}
		patternField := joinField(path, "pattern")
		if !hasPattern {
			return target, invalidPlanInput(patternField, "missing", "missing required field")
		}
		pattern, problem := decodeJSONString(patternField, rawPattern)
		if problem != nil {
			return target, problem
		}
		if !validOrchLabel(&pattern, 80) {
			return target, invalidPlanInput(patternField, "invalid", "must be a non-empty string of at most 80 bytes with no control characters")
		}
		target.Pattern = pattern
		return target, nil
	default:
		return target, invalidPlanInput(kindField, "invalid", "must be \"all\", \"identity\", or \"pattern\"")
	}
}

func candidateScheduleAt(path string, raw jsontext.Value) (core.OrchPlanSchedule, *core.RequestFailure) {
	keys, members, problem := readObjectMembers(path, raw)
	if problem != nil {
		return core.OrchPlanSchedule{}, problem
	}
	kindField := joinField(path, "kind")
	rawKind, hasKind := members["kind"]
	if !hasKind {
		return core.OrchPlanSchedule{}, invalidPlanInput(kindField, "missing", "missing required field")
	}
	kind, problem := decodeJSONString(kindField, rawKind)
	if problem != nil {
		return core.OrchPlanSchedule{}, problem
	}
	schedule := core.OrchPlanSchedule{Kind: kind}
	switch kind {
	case "always":
		if problem := rejectUnknownMembers(path, keys, "kind"); problem != nil {
			return schedule, problem
		}
	case "once":
		if problem := rejectUnknownMembers(path, keys, "kind", "startMs", "endMs"); problem != nil {
			return schedule, problem
		}
		startField := joinField(path, "startMs")
		rawStart, hasStart := members["startMs"]
		if !hasStart {
			return schedule, invalidPlanInput(startField, "missing", "missing required field")
		}
		startMs, problem := decodeJSONUint64(startField, rawStart)
		if problem != nil {
			return schedule, problem
		}
		if startMs == 0 || !core.ValidJSSafeInteger(startMs) {
			return schedule, invalidPlanInput(startField, "invalid", "must be a positive safe integer")
		}
		endField := joinField(path, "endMs")
		rawEnd, hasEnd := members["endMs"]
		if !hasEnd {
			return schedule, invalidPlanInput(endField, "missing", "missing required field")
		}
		endMs, problem := decodeJSONUint64(endField, rawEnd)
		if problem != nil {
			return schedule, problem
		}
		if !core.ValidJSSafeInteger(endMs) {
			return schedule, invalidPlanInput(endField, "invalid", "must be a positive safe integer")
		}
		if startMs >= endMs {
			return schedule, invalidPlanInput(endField, "invalid", "must be greater than startMs")
		}
		schedule.StartMs, schedule.EndMs = startMs, endMs
	case "daily", "weekly":
		if kind == "daily" {
			if problem := rejectUnknownMembers(path, keys, "kind", "start", "end", "allDay"); problem != nil {
				return schedule, problem
			}
		} else if problem := rejectUnknownMembers(path, keys, "kind", "start", "end", "allDay", "anchorDate", "intervalWeeks", "weekdays"); problem != nil {
			return schedule, problem
		}
		startField := joinField(path, "start")
		rawStart, hasStart := members["start"]
		if !hasStart {
			return schedule, invalidPlanInput(startField, "missing", "missing required field")
		}
		start, problem := decodeJSONString(startField, rawStart)
		if problem != nil {
			return schedule, problem
		}
		if !validClockHHMM(start) {
			return schedule, invalidPlanInput(startField, "invalid", "must be HH:MM (00:00-23:59)")
		}
		endField := joinField(path, "end")
		rawEnd, hasEnd := members["end"]
		if !hasEnd {
			return schedule, invalidPlanInput(endField, "missing", "missing required field")
		}
		end, problem := decodeJSONString(endField, rawEnd)
		if problem != nil {
			return schedule, problem
		}
		if !validClockHHMM(end) {
			return schedule, invalidPlanInput(endField, "invalid", "must be HH:MM (00:00-23:59)")
		}
		if rawAllDay, hasAllDay := members["allDay"]; hasAllDay {
			allDay, problem := decodeJSONBool(joinField(path, "allDay"), rawAllDay)
			if problem != nil {
				return schedule, problem
			}
			schedule.AllDay = allDay
		}
		if !schedule.AllDay && start == end {
			return schedule, invalidPlanInput(endField, "invalid", "must differ from start unless allDay is true")
		}
		schedule.Start, schedule.End = start, end
		if kind == "weekly" {
			anchorField := joinField(path, "anchorDate")
			rawAnchor, hasAnchor := members["anchorDate"]
			if !hasAnchor {
				return schedule, invalidPlanInput(anchorField, "missing", "missing required field")
			}
			anchor, problem := decodeJSONString(anchorField, rawAnchor)
			if problem != nil {
				return schedule, problem
			}
			day, err := time.Parse(time.DateOnly, anchor)
			if err != nil || day.Format(time.DateOnly) != anchor {
				return schedule, invalidPlanInput(anchorField, "invalid", "must be YYYY-MM-DD")
			}
			intervalField := joinField(path, "intervalWeeks")
			rawInterval, hasInterval := members["intervalWeeks"]
			if !hasInterval {
				return schedule, invalidPlanInput(intervalField, "missing", "missing required field")
			}
			interval, problem := decodeJSONUint64(intervalField, rawInterval)
			if problem != nil {
				return schedule, problem
			}
			if interval != 1 && interval != 2 {
				return schedule, invalidPlanInput(intervalField, "invalid", "must be 1 or 2")
			}
			weekdaysField := joinField(path, "weekdays")
			rawWeekdays, hasWeekdays := members["weekdays"]
			if !hasWeekdays {
				return schedule, invalidPlanInput(weekdaysField, "missing", "missing required field")
			}
			items, problem := decodeJSONArray(weekdaysField, rawWeekdays)
			if problem != nil {
				return schedule, problem
			}
			if len(items) == 0 || len(items) > 7 {
				return schedule, invalidPlanInput(weekdaysField, "invalid", "must contain 1 to 7 unique weekdays (1-7)")
			}
			var seen [8]bool
			weekdays := make([]int, 0, len(items))
			for i, item := range items {
				elemField := fmt.Sprintf("%s[%d]", weekdaysField, i)
				dayNum, problem := decodeJSONInt32(elemField, item)
				if problem != nil {
					return schedule, problem
				}
				if dayNum < 1 || dayNum > 7 {
					return schedule, invalidPlanInput(elemField, "invalid", "must be between 1 and 7")
				}
				if seen[dayNum] {
					return schedule, invalidPlanInput(elemField, "duplicate", "duplicate weekday")
				}
				seen[dayNum] = true
				weekdays = append(weekdays, int(dayNum))
			}
			schedule.AnchorDate = anchor
			schedule.IntervalWeeks = uint8(interval)
			schedule.Weekdays = weekdays
		}
	default:
		return schedule, invalidPlanInput(kindField, "invalid", "must be \"always\", \"once\", \"daily\", or \"weekly\"")
	}
	if _, err := core.NormalizeOrchSchedule(schedule); err != nil {
		return schedule, invalidPlanInput(path, "invalid", "invalid schedule")
	}
	return schedule, nil
}

// DecodeCandidate admits an exact plan document for an in-memory preview or update.
func DecodeCandidate(raw jsontext.Value) (core.OrchPlan, error) {
	return decodeCandidate(raw, false)
}

// DecodeNewCandidate admits a new plan document for plan add, generating a
// canonical UUID when id is omitted and starting at revision 1 when revision
// is omitted. Complete documents with an explicit id and revision 1 stay valid.
func DecodeNewCandidate(raw jsontext.Value) (core.OrchPlan, error) {
	return decodeCandidate(raw, true)
}

func decodeCandidate(raw jsontext.Value, allowDefaults bool) (core.OrchPlan, error) {
	val, problem := validateJSONDocument(raw)
	if problem != nil {
		return core.OrchPlan{}, problem
	}
	keys, members, problem := readObjectMembers("", val)
	if problem != nil {
		return core.OrchPlan{}, problem
	}
	if problem := rejectUnknownMembers("", keys, "id", "name", "revision", "priority", "enabled", "targets", "schedule", "fields", "members"); problem != nil {
		return core.OrchPlan{}, problem
	}

	var id string
	generatedID := false
	if rawID, hasID := members["id"]; !hasID {
		if !allowDefaults {
			return core.OrchPlan{}, invalidPlanInput("id", "missing", "missing required field")
		}
		id = newOrchUUID()
		generatedID = true
	} else {
		id, problem = decodeJSONString("id", rawID)
		if problem != nil {
			return core.OrchPlan{}, problem
		}
		if !canonicalOrchID(id) {
			return core.OrchPlan{}, invalidPlanInput("id", "invalid", "must be a non-nil canonical UUID")
		}
	}

	rawName, hasName := members["name"]
	if !hasName {
		return core.OrchPlan{}, invalidPlanInput("name", "missing", "missing required field")
	}
	name, problem := decodeJSONString("name", rawName)
	if problem != nil {
		return core.OrchPlan{}, problem
	}
	if !validOrchLabel(&name, 80) {
		return core.OrchPlan{}, invalidPlanInput("name", "invalid", "must be a non-empty string of at most 80 bytes with no control characters")
	}

	var revision uint64
	defaultedRevision := false
	if rawRevision, hasRevision := members["revision"]; !hasRevision {
		if !allowDefaults {
			return core.OrchPlan{}, invalidPlanInput("revision", "missing", "missing required field")
		}
		revision = 1
		defaultedRevision = true
	} else {
		revision, problem = decodeJSONUint64("revision", rawRevision)
		if problem != nil {
			return core.OrchPlan{}, problem
		}
		if revision == 0 || !core.ValidJSSafeInteger(revision) {
			return core.OrchPlan{}, invalidPlanInput("revision", "invalid", "must be a positive safe integer")
		}
		if allowDefaults && revision != 1 {
			return core.OrchPlan{}, invalidPlanInput("revision", "invalid", "must be 1 for a new plan")
		}
	}

	rawPriority, hasPriority := members["priority"]
	if !hasPriority {
		return core.OrchPlan{}, invalidPlanInput("priority", "missing", "missing required field")
	}
	priority, problem := decodeJSONInt32("priority", rawPriority)
	if problem != nil {
		return core.OrchPlan{}, problem
	}

	rawEnabled, hasEnabled := members["enabled"]
	if !hasEnabled {
		return core.OrchPlan{}, invalidPlanInput("enabled", "missing", "missing required field")
	}
	enabled, problem := decodeJSONBool("enabled", rawEnabled)
	if problem != nil {
		return core.OrchPlan{}, problem
	}

	rawTargets, hasTargets := members["targets"]
	if !hasTargets {
		return core.OrchPlan{}, invalidPlanInput("targets", "missing", "missing required field")
	}
	targetItems, problem := decodeJSONArray("targets", rawTargets)
	if problem != nil {
		return core.OrchPlan{}, problem
	}
	if len(targetItems) == 0 {
		return core.OrchPlan{}, invalidPlanInput("targets", "invalid", "must contain at least one target")
	}
	if len(targetItems) > core.OrchMaxMembers {
		return core.OrchPlan{}, invalidPlanInput("targets", "invalid", "exceeds maximum of 256 targets")
	}

	rawSchedule, hasSchedule := members["schedule"]
	if !hasSchedule {
		return core.OrchPlan{}, invalidPlanInput("schedule", "missing", "missing required field")
	}
	schedule, problem := candidateScheduleAt("schedule", rawSchedule)
	if problem != nil {
		return core.OrchPlan{}, problem
	}

	rawFields, hasFields := members["fields"]
	if !hasFields {
		return core.OrchPlan{}, invalidPlanInput("fields", "missing", "missing required field")
	}
	fields, problem := decodeCandidateFieldsAt("fields", rawFields)
	if problem != nil {
		return core.OrchPlan{}, problem
	}

	plan := core.OrchPlan{
		ID: id, Name: name, Revision: revision, Priority: priority,
		Enabled: enabled, Schedule: schedule, Fields: fields,
		Members: make(map[core.IdentityID]core.OrchPolicyFields),
	}
	for i, item := range targetItems {
		target, problem := candidateTargetAt(fmt.Sprintf("targets[%d]", i), item)
		if problem != nil {
			return core.OrchPlan{}, problem
		}
		plan.Targets = append(plan.Targets, target)
	}
	if rawMembers, hasMembers := members["members"]; hasMembers {
		memberItems, problem := decodeJSONArray("members", rawMembers)
		if problem != nil {
			return core.OrchPlan{}, problem
		}
		if len(memberItems) > core.OrchMaxMembers {
			return core.OrchPlan{}, invalidPlanInput("members", "invalid", "exceeds maximum of 256 members")
		}
		for i, item := range memberItems {
			memberPath := fmt.Sprintf("members[%d]", i)
			mKeys, mMembers, problem := readObjectMembers(memberPath, item)
			if problem != nil {
				return core.OrchPlan{}, problem
			}
			if problem := rejectUnknownMembers(memberPath, mKeys, "identityId", "fields"); problem != nil {
				return core.OrchPlan{}, problem
			}
			idField := joinField(memberPath, "identityId")
			rawMemberID, hasMemberID := mMembers["identityId"]
			if !hasMemberID {
				return core.OrchPlan{}, invalidPlanInput(idField, "missing", "missing required field")
			}
			memberIDText, problem := decodeJSONString(idField, rawMemberID)
			if problem != nil {
				return core.OrchPlan{}, problem
			}
			if !canonicalOrchID(memberIDText) {
				return core.OrchPlan{}, invalidPlanInput(idField, "invalid", "must be a non-nil canonical UUID")
			}
			memberID := core.IdentityID(memberIDText)
			if _, exists := plan.Members[memberID]; exists {
				return core.OrchPlan{}, invalidPlanInput(idField, "duplicate", "duplicate member identityId")
			}
			fieldsField := joinField(memberPath, "fields")
			rawMemberFields, hasMemberFields := mMembers["fields"]
			if !hasMemberFields {
				return core.OrchPlan{}, invalidPlanInput(fieldsField, "missing", "missing required field")
			}
			memberFields, problem := decodeCandidateFieldsAt(fieldsField, rawMemberFields)
			if problem != nil {
				return core.OrchPlan{}, problem
			}
			plan.Members[memberID] = memberFields
		}
	}
	var document map[string]any
	if json.Unmarshal(val, &document) != nil {
		return core.OrchPlan{}, invalidPlanInput("$", "invalid_json", "invalid JSON")
	}
	if generatedID {
		document["id"] = plan.ID
	}
	if defaultedRevision {
		document["revision"] = plan.Revision
	}
	if _, present := document["members"]; !present {
		document["members"] = []any{}
	}
	if schedule.Kind == "daily" || schedule.Kind == "weekly" {
		scheduleFields, ok := document["schedule"].(map[string]any)
		if !ok {
			return core.OrchPlan{}, invalidPlanInput("schedule", "wrong_type", "expected object")
		}
		scheduleFields["allDay"] = schedule.AllDay
	}
	canonical, err := json.Marshal(document)
	if err != nil {
		return core.OrchPlan{}, invalidPlanInput("$", "invalid", "invalid plan document")
	}
	if len(canonical) > PlanDocumentLimit {
		return core.OrchPlan{}, core.ErrOrchLimit
	}
	return plan, nil
}

func ReadCandidateFile(path string) (core.OrchPlan, *core.RequestFailure) {
	plan, err := readCandidateFile(path, false)
	if err != nil {
		return core.OrchPlan{}, readFailure(err)
	}
	return plan, nil
}

// ReadNewCandidateFile reads a bounded regular plan file for plan add,
// allowing id and revision to be omitted.
func ReadNewCandidateFile(path string) (core.OrchPlan, *core.RequestFailure) {
	plan, err := readCandidateFile(path, true)
	if err != nil {
		return core.OrchPlan{}, readFailure(err)
	}
	return plan, nil
}

func readCandidateFile(path string, allowDefaults bool) (core.OrchPlan, error) {
	data, err := readOrchFile(path, PlanDocumentLimit)
	if err != nil {
		if errors.Is(err, core.ErrOrchInput) {
			return core.OrchPlan{}, invalidPlanInput("file", "unreadable", "could not read a bounded regular plan file")
		}
		return core.OrchPlan{}, err
	}
	return decodeCandidate(data, allowDefaults)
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
