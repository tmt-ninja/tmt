package check

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

type answerTable struct {
	Fields map[string]string `json:"fields"`
	Valid  []string          `json:"valid"`
	Bad    []struct {
		Name   string              `json:"name"`
		Answer string              `json:"answer"`
		Code   core.CheckErrorCode `json:"code"`
	} `json:"bad"`
}

// readAnswers gives the table that the validator is tested with, so that every
// source of a result is held to the same answers.
func readAnswers(t *testing.T) (table answerTable) {
	t.Helper()
	data, err := os.ReadFile("../../core/testdata/check_answers.json")
	if err != nil || json.Unmarshal(data, &table) != nil || len(table.Valid) == 0 || len(table.Bad) == 0 {
		t.Fatalf("answer table: %v", err)
	}
	return table
}

func TestResultProbeAnswersForTheCheck(t *testing.T) {
	table := readAnswers(t)
	run := func(answer, end string) Outcome {
		file := filepath.Join(t.TempDir(), "answer")
		if err := os.WriteFile(file, []byte(answer), 0600); err != nil {
			t.Fatal(err)
		}
		f := newCheck(t, "cat '"+file+"'; "+end, "")
		f.check.Definition.Probe.Output, f.check.Definition.Fields = core.ProbeResult, table.Fields
		return f.run(t)
	}
	for _, answer := range table.Valid {
		if out := run(answer, "exit 0"); out.Result.Status != core.CheckAlert || len(out.Result.Items) != 1 || *out.CostMicroUSD != 0 {
			t.Errorf("valid answer %.60s = %+v", answer, out.Result)
		}
	}
	for _, bad := range table.Bad {
		t.Run(bad.Name, func(t *testing.T) { wantCode(t, run(bad.Answer, "exit 0"), bad.Code) })
	}
	valid := table.Valid[0]
	wantCode(t, run(valid, "exit 1"), core.CheckProbeExit)
	wantCode(t, run(valid, "exit 10"), core.CheckProbeOutput) // nobody to ask
	wantCode(t, run(valid, "head -c 17000 /dev/zero | tr '\\0' ' '"), core.CheckProbeOutput)
}

func TestResultProbeCanStillAskTheEvaluator(t *testing.T) {
	f := newCheck(t, "echo seat-a idle; exit 10", `echo '`+judged+`'`)
	f.check.Definition.Probe.Output = core.ProbeResult
	if out := f.run(t); out.Result.Status != core.CheckAlert || out.Result.ProbeOutput != "seat-a idle" {
		t.Fatalf("result = %+v", out.Result)
	}
	f = newCheck(t, "head -c 9000 /dev/zero | tr '\\0' a; exit 10", "echo called >&2; exit 9")
	f.check.Definition.Probe.Output = core.ProbeResult
	wantCode(t, f.run(t), core.CheckProbeOutput)
}
