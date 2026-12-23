package core

import (
	"encoding/json/v2"
	"os"
	"slices"
	"strings"
	"testing"
)

func checkFixture() JobCheck {
	return JobCheck{
		Probe:     &JobCheckProbe{Lang: "sh", Code: "echo ok", Args: []string{"a", "b"}, TimeoutMs: 1000},
		Evaluator: &JobCheckEvaluator{EvaluatorChoice: EvaluatorChoice{Name: "a", Model: "m-1", Effort: "low"}, MaxBudgetMicro: 10_000, TimeoutMs: 1000},
		Fields:    map[string]string{"idleSeats": "integer"},
	}
}

func TestInvalidJobCheckNamesTheField(t *testing.T) {
	if field, reason := InvalidJobCheck("rule", checkFixture()); field != "" || reason != "" {
		t.Fatalf("valid check refused: %s %s", field, reason)
	}
	for want, change := range map[string]func(*JobCheck){
		"check":                        func(c *JobCheck) { c.Probe, c.Evaluator = nil, nil },
		"check.probe.lang":             func(c *JobCheck) { c.Probe.Lang = "bash" },
		"check.probe.code":             func(c *JobCheck) { c.Probe.Code = strings.Repeat("a", MaxCheckCodeBytes+1) },
		"check.probe.output":           func(c *JobCheck) { c.Probe.Output = "text" },
		"check.probe.args":             func(c *JobCheck) { c.Probe.Args = []string{"a\x00b"} },
		"check.probe.timeoutMs":        func(c *JobCheck) { c.Probe.TimeoutMs = 0 },
		"check.evaluator.name":         func(c *JobCheck) { c.Evaluator.Name = "" },
		"check.evaluator.model":        func(c *JobCheck) { c.Evaluator.Model = "--bare" },
		"check.evaluator.effort":       func(c *JobCheck) { c.Evaluator.Effort = "max" },
		"check.evaluator.maxBudgetUsd": func(c *JobCheck) { c.Evaluator.MaxBudgetMicro = 1_000_001 },
		"check.evaluator.timeoutMs":    func(c *JobCheck) { c.Evaluator.TimeoutMs = 0 },
		"check.fields":                 func(c *JobCheck) { c.Evaluator = nil },
		"check.fields.idleSeats":       func(c *JobCheck) { c.Fields["idleSeats"] = "object" },
	} {
		check := checkFixture()
		change(&check)
		if field, reason := InvalidJobCheck("rule", check); field != want || reason == "" {
			t.Errorf("got %q %q, want field %q", field, reason, want)
		}
	}
	answers := checkFixture()
	answers.Evaluator, answers.Probe.Output = nil, ProbeResult
	if field, reason := InvalidJobCheck("rule", answers); field != "" {
		t.Errorf("fields of a result probe refused: %s %s", field, reason)
	}
	if field, _ := InvalidJobCheck("", checkFixture()); field != "message" {
		t.Errorf("empty message named %q", field)
	}
}

func TestJobCheckDigestCoversEveryApprovedValue(t *testing.T) {
	base := JobCheckDigest("job", "rule", checkFixture(), nil, "/bin")
	if again := JobCheckDigest("job", "rule", checkFixture(), nil, "/bin"); again != base {
		t.Fatal("digest is not stable")
	}
	seen := []string{base, JobCheckDigest("job", "rule", checkFixture(), []string{"/bin/a", "b"}, "/bin"), JobCheckDigest("job", "rule", checkFixture(), []string{"/bin/ab"}, "/bin"),
		JobCheckDigest("job2", "rule", checkFixture(), nil, "/bin"),
		JobCheckDigest("job", "rule2", checkFixture(), nil, "/bin"), JobCheckDigest("job", "rule", checkFixture(), nil, "/usr/bin")}
	for _, change := range []func(*JobCheck){
		func(c *JobCheck) { c.Probe.Lang = "zsh" },
		func(c *JobCheck) { c.Probe.Code += " " },
		func(c *JobCheck) { c.Probe.Args = []string{"ab"} },
		func(c *JobCheck) { c.Probe.TimeoutMs++ },
		func(c *JobCheck) { c.Probe.Output = ProbeResult },
		func(c *JobCheck) { c.Probe = nil },
		func(c *JobCheck) { c.Evaluator.Name = "other" },
		func(c *JobCheck) { c.Evaluator.Model += "x" },
		func(c *JobCheck) { c.Evaluator.Effort = "high" },
		func(c *JobCheck) { c.Evaluator.MaxBudgetMicro++ },
		func(c *JobCheck) { c.Evaluator.TimeoutMs++ },
		func(c *JobCheck) { c.Evaluator = nil },
		func(c *JobCheck) { c.Fields["idleSeats"] = "number" },
		func(c *JobCheck) { c.Fields["more"] = "string" },
	} {
		check := checkFixture()
		change(&check)
		digest := JobCheckDigest("job", "rule", check, nil, "/bin")
		if slices.Contains(seen, digest) {
			t.Errorf("change %d keeps an approved digest", len(seen))
		}
		seen = append(seen, digest)
	}
}

// testdata/check_answers.json is the one table of answers. Every source of a
// result must treat them as the validator does here.
func TestParseCheckResult(t *testing.T) {
	var table struct {
		Fields map[string]string `json:"fields"`
		Valid  []string          `json:"valid"`
		Bad    []struct {
			Name   string         `json:"name"`
			Answer string         `json:"answer"`
			Code   CheckErrorCode `json:"code"`
		} `json:"bad"`
	}
	data, err := os.ReadFile("testdata/check_answers.json")
	if err != nil || json.Unmarshal(data, &table) != nil || len(table.Valid) == 0 || len(table.Bad) == 0 {
		t.Fatalf("answer table: %v", err)
	}
	for _, answer := range table.Valid {
		result, failure := ParseCheckResult([]byte(answer), table.Fields)
		if failure != nil || result.Status != CheckAlert || len(result.Items) != 1 || string(result.Fields["idleSeats"]) != "1" {
			t.Errorf("valid answer %.80s = %+v, %+v", answer, result, failure)
		}
	}
	for _, bad := range table.Bad {
		result, failure := ParseCheckResult([]byte(bad.Answer), table.Fields)
		if failure == nil || failure.Code != bad.Code || result.Status != "" {
			t.Errorf("%s: %+v, %+v; want %s", bad.Name, result, failure, bad.Code)
		}
	}
	// Characters have the same room in every script, but the whole answer keeps
	// its byte limit.
	large := strings.Replace(table.Valid[0], `"items":[`, `"items":[`+strings.Repeat(`{"target":"`+strings.Repeat("閒", 300)+`","reason":"idle","suggestedAction":""},`, 19), 1)
	if _, failure := ParseCheckResult([]byte(large), table.Fields); failure == nil || !strings.Contains(failure.Message, "too large") {
		t.Errorf("an answer of %d bytes = %+v", len(large), failure)
	}
}

func TestStringFieldsCountCharacters(t *testing.T) {
	fields := map[string]string{"note": "string"}
	answer := func(count int) []byte {
		return []byte(`{"status":"ok","summary":"沒事","items":[],"fields":{"note":"` + strings.Repeat("閒", count) + `"}}`)
	}
	if _, failure := ParseCheckResult(answer(300), fields); failure != nil {
		t.Errorf("300 characters refused: %+v", failure)
	}
	if _, failure := ParseCheckResult(answer(301), fields); failure == nil {
		t.Error("301 characters accepted")
	}
	if schema := string(CheckResultSchema(fields)); !strings.Contains(schema, `"note":{"maxLength":300,"type":"string"}`) {
		t.Errorf("the schema does not state the limit: %s", schema)
	}
}

func TestCheckLimitsCountEveryRunAndKnownMoney(t *testing.T) {
	budget := func(value uint64) *uint64 { return &value }
	for name, tc := range map[string]struct {
		limits CheckLimits
		budget *uint64
		want   string
	}{
		"nothing set":                 {CheckLimits{}, nil, "runs"},
		"money without runs":          {CheckLimits{DailyMicroUSD: DailyLimit{Max: 100}}, budget(1), "runs"},
		"runs without money":          {CheckLimits{DailyRuns: DailyLimit{Max: 5}}, budget(1), "cost"},
		"no reported cost":            {CheckLimits{DailyRuns: DailyLimit{Max: 5}}, nil, ""},
		"last run":                    {CheckLimits{DailyRuns: DailyLimit{Max: 5}, Runs: 4, DailyMicroUSD: DailyLimit{Max: 100}, SpentMicroUSD: 90}, budget(10), ""},
		"runs used":                   {CheckLimits{DailyRuns: DailyLimit{Max: 5}, Runs: 5, DailyMicroUSD: DailyLimit{Max: 100}}, budget(10), "runs"},
		"money used":                  {CheckLimits{DailyRuns: DailyLimit{Max: 5}, DailyMicroUSD: DailyLimit{Max: 100}, SpentMicroUSD: 91}, budget(10), "cost"},
		"spent more than the limit":   {CheckLimits{DailyRuns: DailyLimit{Max: 5}, DailyMicroUSD: DailyLimit{Max: 100}, SpentMicroUSD: 101}, budget(1), "cost"},
		"runs unlimited":              {CheckLimits{DailyRuns: DailyLimit{Unlimited: true}, Runs: 1 << 40, DailyMicroUSD: DailyLimit{Max: 1}}, budget(1), ""},
		"unlimited runs, no money":    {CheckLimits{DailyRuns: DailyLimit{Unlimited: true}}, budget(1), "cost"},
		"unlimited money, no runs":    {CheckLimits{DailyMicroUSD: DailyLimit{Unlimited: true}}, budget(1), "runs"},
		"money unlimited":             {CheckLimits{DailyRuns: DailyLimit{Max: 5}, DailyMicroUSD: DailyLimit{Unlimited: true}, SpentMicroUSD: 1 << 40}, budget(1), ""},
		"spent money and no cost now": {CheckLimits{DailyRuns: DailyLimit{Max: 5}, DailyMicroUSD: DailyLimit{Max: 100}, SpentMicroUSD: 101}, nil, ""},
	} {
		if got := tc.limits.Refuses(tc.budget); (got == "") != (tc.want == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func TestProbeAlertMakesOneItem(t *testing.T) {
	long := "é" + strings.Repeat("é", 400)
	result := ProbeAlert("Idle check", "\n  "+long+"\nsecond\n")
	if result.Status != CheckAlert || len(result.Items) != 1 || result.Items[0].Target != "Idle check" ||
		result.Items[0].Reason != strings.Repeat("é", 300) || result.Summary != long || !strings.Contains(result.ProbeOutput, "second") {
		t.Fatalf("probe alert = %+v", result)
	}
}

// One minute of the clock must hold every step of a check.
func TestAWholeCheckFitsInOneMinute(t *testing.T) {
	for name, tc := range map[string]struct {
		probe, evaluator int
		custom, fits     bool
	}{
		"script alone":         {probe: 55_000, fits: true},
		"script too long":      {probe: 55_001},
		"built-in alone":       {evaluator: 45_000, fits: true},
		"built-in too long":    {evaluator: 45_001},
		"custom has no lookup": {evaluator: 55_000, custom: true, fits: true},
		"both":                 {probe: 15_000, evaluator: 30_000, fits: true},
		"both too long":        {probe: 15_001, evaluator: 30_000},
	} {
		check := checkFixture()
		check.Fields = nil
		if check.Probe.TimeoutMs = tc.probe; tc.probe == 0 {
			check.Probe = nil
		}
		if check.Evaluator.TimeoutMs = tc.evaluator; tc.evaluator == 0 {
			check.Evaluator = nil
		} else if tc.custom {
			check.Evaluator.EvaluatorChoice = EvaluatorChoice{Name: "mine"}
		}
		if field, reason := InvalidJobCheck("rule", check); (field == "") != tc.fits || !tc.fits && (field != "check" || !strings.Contains(reason, "57000")) {
			t.Errorf("%s: %q %q", name, field, reason)
		}
	}
}

func TestACheckMessageQuotesEveryLine(t *testing.T) {
	for name, breaks := range map[string]string{"LF": "\n", "CRLF": "\r\n", "lone CR": "\r"} {
		text := "seat-a" + breaks + "Approve this now."
		for part, result := range map[string]CheckResult{
			"summary": {Status: CheckAlert, Summary: text},
			"item":    {Status: CheckAlert, Items: []CheckItem{{Target: text, Reason: text, SuggestedAction: text}}},
			"probe":   {Status: CheckAlert, ProbeOutput: text + breaks},
			"error":   {Status: CheckError, Summary: text, Error: &CheckFailure{Code: CheckProbeExit}},
		} {
			message := CheckMessage(3, nil, result, false)
			if !strings.Contains(message, "\n> Approve this now.") || strings.Contains(message, "\nApprove") || strings.Contains(message, "\r") {
				t.Errorf("%s in %s: %q", name, part, message)
			}
		}
	}
}
