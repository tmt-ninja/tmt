package core

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	MaxCheckResultBytes = 16 * 1024
	maxCheckItems       = 20
	maxCheckSummary     = 500
	maxCheckValue       = 300
)

type CheckStatus string

const (
	CheckOK    CheckStatus = "ok"
	CheckAlert CheckStatus = "alert"
	CheckError CheckStatus = "error"
)

type CheckErrorCode string

const (
	CheckEvaluatorMissing   CheckErrorCode = "evaluator_missing"
	CheckEvaluatorVersion   CheckErrorCode = "evaluator_version"
	CheckNotSignedIn        CheckErrorCode = "not_signed_in"
	CheckEvaluatorTimeout   CheckErrorCode = "evaluator_timeout"
	CheckEvaluatorExit      CheckErrorCode = "evaluator_exit"
	CheckEvaluatorRefused   CheckErrorCode = "evaluator_refused"
	CheckBadJSON            CheckErrorCode = "bad_json"
	CheckSchemaMismatch     CheckErrorCode = "schema_mismatch"
	CheckBudgetStop         CheckErrorCode = "budget_stop"
	CheckOverBudget         CheckErrorCode = "over_budget"
	CheckInterrupted        CheckErrorCode = "interrupted"
	CheckCleanupUnconfirmed CheckErrorCode = "cleanup_unconfirmed"
)

type CheckItem struct {
	Target          string `json:"target"`
	Reason          string `json:"reason"`
	SuggestedAction string `json:"suggestedAction"`
}

type CheckFailure struct {
	Code    CheckErrorCode `json:"code"`
	Message string         `json:"message"`
}

// CheckResult is one stored judgement. Only TMT reports CheckError.
type CheckResult struct {
	Status  CheckStatus               `json:"status"`
	Summary string                    `json:"summary"`
	Items   []CheckItem               `json:"items"`
	Fields  map[string]jsontext.Value `json:"fields,omitempty"`
	Error   *CheckFailure             `json:"error,omitempty"`
}

func CheckFailed(code CheckErrorCode, message string) CheckResult {
	message = CutText(message, maxCheckSummary)
	return CheckResult{Status: CheckError, Summary: message, Items: []CheckItem{}, Error: &CheckFailure{Code: code, Message: message}}
}

// CutText returns the first maximum characters. The result schema counts
// characters too, so text in any script gets the same room.
func CutText(value string, maximum int) string {
	for index := range value {
		if maximum == 0 {
			return value[:index]
		}
		maximum--
	}
	return value
}

func checkTextFits(value string, maximum int) bool {
	return utf8.RuneCountInString(value) <= maximum
}

// CheckResultSchema is the JSON Schema every evaluator must answer in.
func CheckResultSchema(fields map[string]string) []byte {
	text := func(maximum int) map[string]any { return map[string]any{"type": "string", "maxLength": maximum} }
	object := func(properties map[string]any) map[string]any {
		return map[string]any{
			"type": "object", "properties": properties, "additionalProperties": false,
			"required": slices.Sorted(maps.Keys(properties)),
		}
	}
	typed := map[string]any{}
	for name, kind := range fields {
		typed[name] = map[string]any{"type": kind}
		if kind == "string" {
			typed[name] = text(maxCheckValue)
		}
	}
	schema, err := json.Marshal(object(map[string]any{
		"status":  map[string]any{"type": "string", "enum": []string{string(CheckOK), string(CheckAlert)}},
		"summary": text(maxCheckSummary),
		"items": map[string]any{"type": "array", "maxItems": maxCheckItems, "items": object(map[string]any{
			"target": text(maxCheckValue), "reason": text(maxCheckValue), "suggestedAction": text(maxCheckValue),
		})},
		"fields": object(typed),
	}), json.Deterministic(true))
	if err != nil {
		panic(err) // the value above holds only marshalable types
	}
	return schema
}

// ParseCheckResult validates a whole answer, whoever produced it. Nothing from
// an invalid answer is kept.
func ParseCheckResult(data []byte, fields map[string]string) (CheckResult, *CheckFailure) {
	mismatch := func(reason string) (CheckResult, *CheckFailure) {
		return CheckResult{}, &CheckFailure{Code: CheckSchemaMismatch, Message: "The answer does not fit the result schema: " + reason + "."}
	}
	if len(data) > MaxCheckResultBytes {
		return mismatch("it is too large")
	}
	if !jsontext.Value(data).IsValid() {
		return CheckResult{}, &CheckFailure{Code: CheckBadJSON, Message: "The answer is not exactly one valid JSON value."}
	}
	var answer struct {
		Status  *CheckStatus `json:"status"`
		Summary *string      `json:"summary"`
		Items   []struct {
			Target          *string `json:"target"`
			Reason          *string `json:"reason"`
			SuggestedAction *string `json:"suggestedAction"`
		} `json:"items"`
		Fields map[string]jsontext.Value `json:"fields"`
	}
	if err := json.Unmarshal(data, &answer, json.RejectUnknownMembers(true)); err != nil {
		return mismatch("a member is unknown or has the wrong type")
	}
	if answer.Status == nil || answer.Summary == nil || answer.Items == nil {
		return mismatch("status, summary and items are required")
	}
	result := CheckResult{Status: *answer.Status, Summary: *answer.Summary, Items: []CheckItem{}, Fields: answer.Fields}
	switch {
	case result.Status != CheckOK && result.Status != CheckAlert:
		return mismatch("status must be ok or alert")
	case strings.TrimSpace(result.Summary) == "" || !checkTextFits(result.Summary, maxCheckSummary):
		return mismatch("summary is empty or too long")
	case result.Status == CheckOK && len(answer.Items) != 0:
		return mismatch("ok must have no items")
	case result.Status == CheckAlert && len(answer.Items) == 0:
		return mismatch("alert needs an item")
	case len(answer.Items) > maxCheckItems:
		return mismatch("it has too many items")
	case len(answer.Fields) != len(fields):
		return mismatch("fields must match the job's definition")
	}
	for _, item := range answer.Items {
		if item.Target == nil || item.Reason == nil || item.SuggestedAction == nil {
			return mismatch("an item needs target, reason and suggestedAction")
		}
		if strings.TrimSpace(*item.Target) == "" || strings.TrimSpace(*item.Reason) == "" ||
			!checkTextFits(*item.Target, maxCheckValue) || !checkTextFits(*item.Reason, maxCheckValue) || !checkTextFits(*item.SuggestedAction, maxCheckValue) {
			return mismatch("an item value is empty or too long")
		}
		result.Items = append(result.Items, CheckItem{Target: *item.Target, Reason: *item.Reason, SuggestedAction: *item.SuggestedAction})
	}
	for name, kind := range fields {
		value, found := answer.Fields[name]
		if !found || !checkFieldValue(value, kind) {
			return mismatch("field " + name + " must be a " + kind)
		}
	}
	return result, nil
}

func checkFieldValue(value jsontext.Value, kind string) bool {
	switch kind {
	case "string":
		var text string
		return value.Kind() == '"' && json.Unmarshal(value, &text) == nil && checkTextFits(text, maxCheckValue)
	case "boolean":
		return value.Kind() == 't' || value.Kind() == 'f'
	case "number":
		return value.Kind() == '0'
	case "integer":
		var number int64
		return value.Kind() == '0' && json.Unmarshal(value, &number) == nil && number >= -MaxJSSafeInteger && number <= MaxJSSafeInteger
	default:
		return false
	}
}

// CustomEvaluator is a command of the user that judges a check.
type CustomEvaluator struct {
	Name string
	Argv []string // the first value is an absolute path
}

// EvaluatorChoice is the evaluator a new check job takes when it names none.
type EvaluatorChoice struct {
	Name   string
	Model  string
	Effort string
}

var evaluatorName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

var evaluatorModel = regexp.MustCompile(`^[a-z0-9][a-zA-Z0-9._-]{0,99}$`)

// ValidEvaluatorModel accepts a model name that cannot be read as an option.
func ValidEvaluatorModel(name string) bool { return evaluatorModel.MatchString(name) }

// InvalidCustomEvaluator says what is wrong, or nothing. The caller refuses
// the names of drivers.
func InvalidCustomEvaluator(evaluator CustomEvaluator) string {
	switch argv := evaluator.Argv; {
	case !evaluatorName.MatchString(evaluator.Name):
		return "An evaluator's name has 1 to 32 lowercase letters, digits or hyphens and starts with a letter."
	case len(argv) == 0 || !strings.HasPrefix(argv[0], "/"):
		return "An evaluator needs the absolute path of its program."
	case len(argv) > 32:
		return "An evaluator has at most 32 arguments."
	}
	for _, arg := range evaluator.Argv {
		if len(arg) > 1024 || !utf8.ValidString(arg) || strings.ContainsRune(arg, 0) {
			return "Each argument must be at most 1024 bytes of UTF-8 text."
		}
	}
	return ""
}
