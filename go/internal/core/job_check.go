package core

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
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
	CheckProbeExit          CheckErrorCode = "probe_exit"
	CheckProbeTimeout       CheckErrorCode = "probe_timeout"
	CheckProbeOutput        CheckErrorCode = "probe_output"
	CheckUnapproved         CheckErrorCode = "unapproved"
	CheckDailyCap           CheckErrorCode = "daily_cap"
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
	Status      CheckStatus               `json:"status"`
	Summary     string                    `json:"summary"`
	Items       []CheckItem               `json:"items"`
	Fields      map[string]jsontext.Value `json:"fields,omitempty"`
	Error       *CheckFailure             `json:"error,omitempty"`
	ProbeOutput string                    `json:"probeOutput,omitempty"`
}

func CheckFailed(code CheckErrorCode, message string) CheckResult {
	message = CutText(message, maxCheckSummary)
	return CheckResult{Status: CheckError, Summary: message, Items: []CheckItem{}, Error: &CheckFailure{Code: code, Message: message}}
}

// ProbeAlert is the result of a probe that reports a finding without a model.
// Its lines are not parsed into items.
func ProbeAlert(target, output string) CheckResult {
	line := ""
	for candidate := range strings.Lines(output) {
		if line = strings.TrimSpace(candidate); line != "" {
			break
		}
	}
	return CheckResult{
		Status: CheckAlert, Summary: CutText(line, maxCheckSummary), ProbeOutput: output,
		Items: []CheckItem{{Target: CutText(target, maxCheckValue), Reason: CutText(line, maxCheckValue)}},
	}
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
	Name   string `json:"name"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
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

// OrchJobKind selects what a due job does. An omitted kind is a message.
type OrchJobKind string

const (
	OrchJobMessage OrchJobKind = "message"
	OrchJobChecks  OrchJobKind = "check"
)

const (
	MaxCheckCodeBytes    = 32 * 1024
	MaxCheckMessageBytes = 16 * 1024
	MaxCheckProbeOutput  = 8 * 1024
	maxCheckBudgetMicros = 1_000_000
	maxCheckArgs         = 32
	maxCheckFields       = 16

	// maxCheckMs keeps a whole check inside one minute of the clock.
	maxCheckMs = 57_000
	// CheckReadyMs is the time to ask a CLI for its version and sign-in.
	CheckReadyMs = 10_000
	// checkCleanupMs is the time to confirm that the last process is gone and
	// to store the result.
	checkCleanupMs = 2_000
)

// JobCheck is what a check job runs. The user approves its exact contents; see
// JobCheckDigest.
type JobCheck struct {
	Probe     *JobCheckProbe     `json:"probe,omitempty"`
	Evaluator *JobCheckEvaluator `json:"evaluator,omitempty"`
	Fields    map[string]string  `json:"fields,omitempty"`
}

// JobKind derives a job's kind from its stored check.
func JobKind(check *JobCheck) OrchJobKind {
	if check == nil {
		return OrchJobMessage
	}
	return OrchJobChecks
}

// LimitMs is the longest a run may take: every timeout and the cleanup.
func (c JobCheck) LimitMs() int {
	limit := checkCleanupMs
	if c.Probe != nil {
		limit += c.Probe.TimeoutMs
	}
	if c.Evaluator != nil {
		limit += c.Evaluator.TimeoutMs
		if !c.Evaluator.Custom() {
			limit += CheckReadyMs
		}
	}
	return limit
}

// ProbeResult is the Output of a probe that prints the check's result itself.
// An empty Output is the default, text: "ok ..." or a finding.
const ProbeResult = "result"

type JobCheckProbe struct {
	Lang      string   `json:"lang"`
	Code      string   `json:"code"`
	Args      []string `json:"args,omitempty"`
	Output    string   `json:"output,omitempty"`
	TimeoutMs int      `json:"timeoutMs"`
}

// JobCheckEvaluator names who judges. Saving a job fills in the default, so a
// stored one always has a name. A nonzero budget is one the evaluator enforces.
type JobCheckEvaluator struct {
	EvaluatorChoice
	MaxBudgetMicro uint64 `json:"maxBudgetMicroUsd,omitempty"`
	TimeoutMs      int    `json:"timeoutMs"`
}

// Custom says that the user's own command judges. A built-in evaluator always
// has a model, and a custom one never does.
func (e JobCheckEvaluator) Custom() bool { return e.Model == "" }

// Budget is the money one run reserves, or nil when none can be stated.
func (e JobCheckEvaluator) Budget() *uint64 {
	if e.MaxBudgetMicro == 0 {
		return nil
	}
	return &e.MaxBudgetMicro
}

var checkFieldName = regexp.MustCompile(`^[a-z][A-Za-z0-9]{0,39}$`)

// InvalidJobCheck returns the first invalid field and why, or two empty
// strings. Whether a setting applies to its evaluator is decided on save.
func InvalidJobCheck(message string, check JobCheck) (field, reason string) {
	if len(message) == 0 || len(message) > MaxCheckMessageBytes {
		return "message", fmt.Sprintf("must be 1 to %d bytes for a check", MaxCheckMessageBytes)
	}
	if check.Probe == nil && check.Evaluator == nil {
		return "check", "needs a probe, an evaluator or both"
	}
	if p := check.Probe; p != nil {
		switch {
		case p.Lang != "sh" && p.Lang != "zsh":
			return "check.probe.lang", "must be sh or zsh"
		case strings.TrimSpace(p.Code) == "" || len(p.Code) > MaxCheckCodeBytes || !utf8.ValidString(p.Code) || strings.ContainsRune(p.Code, 0):
			return "check.probe.code", fmt.Sprintf("must be 1 to %d bytes of UTF-8 text", MaxCheckCodeBytes)
		case p.Output != "" && p.Output != ProbeResult:
			return "check.probe.output", "must be text or result"
		case p.TimeoutMs < 1 || p.TimeoutMs > maxCheckMs:
			return "check.probe.timeoutMs", fmt.Sprintf("must be 1 to %d", maxCheckMs)
		case len(p.Args) > maxCheckArgs:
			return "check.probe.args", fmt.Sprintf("must have at most %d values", maxCheckArgs)
		}
		for _, arg := range p.Args {
			if len(arg) > 1024 || !utf8.ValidString(arg) || strings.ContainsRune(arg, 0) {
				return "check.probe.args", "each value must be at most 1024 bytes of UTF-8 text"
			}
		}
	}
	if e := check.Evaluator; e != nil {
		switch {
		case e.Name == "" && (e.Model != "" || e.Effort != ""):
			return "check.evaluator.name", "is needed when you name a model or an effort"
		case e.Model != "" && !ValidEvaluatorModel(e.Model):
			return "check.evaluator.model", "must be a model name"
		case e.Effort != "" && !slices.Contains([]string{"low", "medium", "high"}, e.Effort):
			return "check.evaluator.effort", "must be low, medium or high"
		case e.MaxBudgetMicro > maxCheckBudgetMicros:
			return "check.evaluator.maxBudgetUsd", "must be more than 0 and at most 1"
		case e.TimeoutMs < 1 || e.TimeoutMs > maxCheckMs:
			return "check.evaluator.timeoutMs", fmt.Sprintf("must be 1 to %d", maxCheckMs)
		}
	} else if len(check.Fields) != 0 && check.Probe.Output != ProbeResult {
		return "check.fields", "needs an evaluator or a result probe to fill them"
	}
	if limit := check.LimitMs(); limit > maxCheckMs {
		return "check", fmt.Sprintf("may take %d ms with its sign-in check and cleanup; the most is %d, so lower a timeoutMs", limit, maxCheckMs)
	}
	if len(check.Fields) > maxCheckFields {
		return "check.fields", fmt.Sprintf("must have at most %d names", maxCheckFields)
	}
	for _, name := range slices.Sorted(maps.Keys(check.Fields)) {
		if !checkFieldName.MatchString(name) {
			return "check.fields", "each name must be 1 to 40 letters or digits and start with a lowercase letter"
		}
		if !slices.Contains([]string{"string", "integer", "number", "boolean"}, check.Fields[name]) {
			return "check.fields." + name, "must be string, integer, number or boolean"
		}
	}
	return "", ""
}

// JobCheckDigest identifies everything the user approves: the job, its
// instruction, the check, the command of a custom evaluator and the PATH. It
// does not cover the content of any program that these name or start.
func JobCheckDigest(jobID, message string, check JobCheck, argv []string, probePath string) string {
	fields := []string{"tmt-job-check-v1", jobID, message, probePath}
	if p := check.Probe; p != nil {
		fields = append(fields, "probe", p.Lang, p.Code, p.Output, strconv.Itoa(p.TimeoutMs), strconv.Itoa(len(p.Args)))
		fields = append(fields, p.Args...)
	}
	if e := check.Evaluator; e != nil {
		fields = append(fields, "evaluator", e.Name, e.Model, e.Effort,
			strconv.FormatUint(e.MaxBudgetMicro, 10), strconv.Itoa(e.TimeoutMs), strconv.Itoa(len(argv)))
		fields = append(fields, argv...)
	}
	for _, name := range slices.Sorted(maps.Keys(check.Fields)) {
		fields = append(fields, "field", name, check.Fields[name])
	}
	hash := sha256.New()
	for _, field := range fields {
		hash.Write(binary.BigEndian.AppendUint64(nil, uint64(len(field))))
		hash.Write([]byte(field))
	}
	return hex.EncodeToString(hash.Sum(nil))
}
