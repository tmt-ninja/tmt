package orchestration

import (
	"context"
	json "encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const checkDefinition = `{"kind":"check","title":"Idle check","message":"Report idle seats.","schedule":{"kind":"every","zone":"UTC","seconds":60,"anchorMs":0},
	"check":{"probe":{"lang":"sh",PROBE,"args":["30"],"timeoutMs":15000},
	"evaluator":{"name":"claude","model":"claude-haiku-5-5","effort":"low","maxBudgetUsd":0.01,"timeoutMs":30000},"fields":{"idleSeats":"integer"}}}`

func checkJSON(replacements ...string) []byte {
	return []byte(strings.NewReplacer(append(replacements, "PROBE", `"code":"echo ok"`)...).Replace(checkDefinition))
}

func TestCheckDefinitionRoundTrips(t *testing.T) {
	candidate, ok := DecodeJobCandidate(checkJSON())
	if !ok || validateJobCandidate(candidate) != nil || candidate.Kind != core.OrchJobChecks ||
		candidate.Check.Evaluator.MaxBudgetMicro != 10_000 || candidate.Check.Probe.Code != "echo ok" {
		t.Fatalf("candidate = %+v %+v, %v", candidate, candidate.Check, ok)
	}
	wire, err := json.Marshal(candidate)
	if err != nil || !strings.Contains(string(wire), `"maxBudgetUsd":0.01`) {
		t.Fatalf("wire = %s, %v", wire, err)
	}
	again, ok := DecodeJobCandidate(wire)
	if second, err := json.Marshal(again); !ok || err != nil || string(second) != string(wire) {
		t.Fatalf("second = %s, %v", second, err)
	}
}

func TestProbeOutputKeepsOnlyTheChoiceThatIsNotTheDefault(t *testing.T) {
	for output, stored := range map[string]string{"text": "", "result": core.ProbeResult, "json": "json"} {
		candidate, ok := DecodeJobCandidate(checkJSON("PROBE", `"code":"echo ok","output":"`+output+`"`))
		if !ok || candidate.Check.Probe.Output != stored {
			t.Fatalf("%s: %+v, %v", output, candidate.Check, ok)
		}
		if failure := validateJobCandidate(candidate); (failure == nil) != (output != "json") {
			t.Errorf("%s: %v", output, failure)
		}
	}
}

func TestMessageDefinitionKeepsItsDocument(t *testing.T) {
	const plain = `{"message":"x","schedule":{"kind":"every","zone":"UTC","seconds":60,"anchorMs":0}}`
	for _, input := range []string{plain, strings.Replace(plain, "{", `{"kind":"message",`, 1)} {
		candidate, ok := DecodeJobCandidate([]byte(input))
		wire, err := json.Marshal(candidate)
		if !ok || err != nil || strings.Contains(string(wire), `"kind":"message"`) || strings.Contains(string(wire), "check") {
			t.Fatalf("message document = %s, %v %v", wire, ok, err)
		}
	}
}

func TestCheckDefinitionRefusals(t *testing.T) {
	for name, change := range map[string][]string{
		"no check object":  {`"check":{`, `"other":{`},
		"unknown kind":     {`"kind":"check"`, `"kind":"probe"`},
		"check on message": {`"kind":"check"`, `"kind":"message"`},
		"unknown field":    {`"lang":"sh"`, `"lang":"sh","sudo":true`},
		"no code":          {"PROBE,", ""},
		"code and file":    {"PROBE", `"code":"a","file":"b"`},
		"file by API":      {"PROBE", `"file":"/bin/ls"`},
	} {
		if _, ok := DecodeJobCandidate(checkJSON(change...)); ok {
			t.Errorf("%s was accepted", name)
		}
	}
	for field, change := range map[string][]string{
		"check.evaluator.name":         {`"name":"claude",`, ""},
		"check.evaluator.maxBudgetUsd": {"0.01", "0.0000001"},
		"check.evaluator.timeoutMs":    {"30000", "57001"},
		"check":                        {"15000", "15001"},
		"check.probe.lang":             {`"lang":"sh"`, `"lang":"python"`},
		"check.probe.timeoutMs":        {"15000", "0"},
	} {
		candidate, ok := DecodeJobCandidate(checkJSON(change...))
		if !ok {
			t.Errorf("%s was refused without naming the field", field)
			continue
		}
		if failure := validateJobCandidate(candidate); failure == nil || failure.Input == nil || failure.Input.Field != field ||
			!strings.HasPrefix(failure.Message, "Invalid job definition: "+field+" ") {
			t.Errorf("%s refusal = %+v", field, failure)
		}
	}
	candidate, _ := DecodeJobCandidate(checkJSON())
	room := core.RoomID("11111111-1111-4111-8111-111111111111")
	candidate.RoomID = &room
	if (JobMutation{Kind: JobAddSquad, Candidate: &candidate}).validate() == nil {
		t.Error("a squad cron job became a check")
	}
}

func TestDefinitionFileStoresTheProbeCode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "job.json")
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("job.json", checkJSON("PROBE", `"file":"./idle.sh"`))
	if _, failure := ReadJobCandidateFile(path, 1<<20); failure == nil {
		t.Fatal("a missing probe file was accepted")
	}
	write("idle.sh", []byte("echo ok from a file\n"))
	candidate, failure := ReadJobCandidateFile(path, 1<<20)
	if failure != nil || candidate.Check.Probe.Code != "echo ok from a file\n" {
		t.Fatalf("candidate = %+v, %v", candidate, failure)
	}
	write("idle.sh", make([]byte, core.MaxCheckCodeBytes+1))
	if _, failure := ReadJobCandidateFile(path, 1<<20); failure == nil {
		t.Fatal("an oversized probe file was accepted")
	}
}

func TestCheckRunsAreListedWithoutTheirResult(t *testing.T) {
	const id = "22222222-2222-4222-8222-222222222222"
	message, finished, spent := "Report idle seats.", uint64(5), uint64(400)
	result := core.CheckFailed(core.CheckEvaluatorTimeout, "slow")
	run := core.OrchJobRun{ID: 1, Revision: 1, SlotMs: 1, RecordedMs: 1, Check: &core.OrchCheckRun{
		Outcome: core.CheckRunError, FinishedMs: &finished, Result: &result, ReservedMicroUSD: new(uint64(10_000)),
		Evaluator:     &core.EvaluatorChoice{Name: "claude", Model: "claude-haiku-5-5"},
		CheckEvidence: core.CheckEvidence{Started: true, AuthMethod: "claude.ai"}}}
	paid := run
	check := *run.Check
	check.CostMicroUSD = &spent
	paid.Check = &check
	job := core.OrchJob{ID: id, Number: 7, Revision: 1, Check: &core.JobCheck{Probe: &core.JobCheckProbe{Lang: "sh", Code: "echo ok", TimeoutMs: 1000}},
		Schedule: core.OrchJobSchedule{Kind: core.OrchJobEvery, Zone: "UTC", Seconds: 10}}
	f := &jobFixture{page: core.OrchJobReadPage{Items: []core.OrchJob{job}, FullMessage: &message,
		RecentRuns: map[string][]core.OrchJobRun{id: {run, paid}}}}
	query := core.OrchJobQuery{NowMs: 10, Limit: 1, JobID: new(id)}
	list, failure := ReadJobs(t.Context(), f, query)
	if failure != nil || list.Jobs[0].Kind != core.OrchJobChecks || *list.Jobs[0].Approved || list.Jobs[0].LastRun != nil {
		t.Fatalf("list = %+v, %v", list, failure)
	}
	wire, err := json.Marshal(list.Jobs[0].RecentRuns[0])
	if err != nil || string(wire) != `{"id":1,"slotMs":1,"recordedAtMs":1,"check":{"outcome":"error","summary":"`+result.Summary+`","errorCode":"evaluator_timeout","finishedAtMs":5,"evaluator":{"name":"claude","model":"claude-haiku-5-5","started":true,"inputTokens":null,"outputTokens":null,"reservedUsd":0.01,"costUsd":null}}}` {
		t.Fatalf("listed run = %s, %v", wire, err)
	}
	detail, failure := ReadJob(t.Context(), f, query)
	if failure != nil {
		t.Fatal(failure)
	}
	runs := detail.Job.RecentRuns
	if runs[0].Check.Result == nil || runs[0].Check.Evaluator.CostUSD != nil || *runs[0].Check.Evaluator.ReservedUSD != 0.01 || *runs[1].Check.Evaluator.CostUSD != 0.0004 {
		t.Fatalf("runs = %+v %+v", runs[0].Check, runs[1].Check)
	}
}

func TestASavedCheckNamesExactlyWhoJudges(t *testing.T) {
	const at = 1_795_914_413_690
	candidate, ok := DecodeJobCandidate(checkJSON(`"name":"claude","model":"claude-haiku-5-5","effort":"low",`, ""))
	if !ok {
		t.Fatal("a check without an evaluator's name was refused")
	}
	mutation := JobMutation{Kind: JobAdd, Candidate: &candidate}
	store := &jobWriteStore{}
	if _, failure := PreviewJobWrite(t.Context(), store, nil, mutation, nil, at); failure == nil || failure.Code != "EVALUATOR_UNAVAILABLE" {
		t.Fatalf("without a resolver = %+v", failure)
	}
	chosen := core.EvaluatorChoice{Name: "claude", Model: "m-1", Effort: "low"}
	resolve := func(_ context.Context, e core.JobCheckEvaluator) (core.JobCheckEvaluator, *core.RequestFailure) {
		e.EvaluatorChoice = chosen
		return e, nil
	}
	preview, failure := PreviewJobWrite(t.Context(), store, resolve, mutation, nil, at)
	if failure != nil || preview.After.Check.Evaluator.EvaluatorChoice != chosen || candidate.Check.Evaluator.Name != "" {
		t.Fatalf("preview = %+v, %+v; the caller's definition is %+v", preview.After, failure, candidate.Check.Evaluator)
	}
	chosen.Model = "m-2" // the user changes the default before the save
	if _, failure := ApplyJobWrite(t.Context(), store, resolve, mutation, preview.Approval(), nil, at+1); failure == nil || failure.Code != "ORCH_CONFLICT" || len(store.writes) != 0 {
		t.Fatalf("saved something the preview did not show: %+v, %+v", store.writes, failure)
	}
	chosen.Model = "m-1"
	if _, failure := ApplyJobWrite(t.Context(), store, resolve, mutation, preview.Approval(), nil, at+1); failure != nil || len(store.writes) != 1 || store.writes[0].Definition.Check.Evaluator.Model != "m-1" {
		t.Fatalf("writes = %+v, %+v", store.writes, failure)
	}
}

func TestAPassedSlotOfACheckIsLateUntilItRuns(t *testing.T) {
	job := core.OrchJob{ID: "a", Revision: 2, Schedule: core.OrchJobSchedule{Kind: core.OrchJobEvery, Zone: "UTC", Seconds: 60}}
	through := int64(240_000)
	for name, tc := range map[string]struct {
		runs []core.OrchJobRun
		want int64 // 0 is not late
	}{
		"never ran":        {nil, 0},
		"older definition": {[]core.OrchJobRun{{Revision: 1, SlotMs: 60_000}}, 0},
		"ran this slot":    {[]core.OrchJobRun{{Revision: 2, SlotMs: 300_000}}, 0},
		"one slot behind":  {[]core.OrchJobRun{{Revision: 2, SlotMs: 240_000}}, 300_000},
		"two slots behind": {[]core.OrchJobRun{{Revision: 2, SlotMs: 180_000}}, 240_000},
		"missed range":     {[]core.OrchJobRun{{Revision: 2, SlotMs: 60_000, Check: &core.OrchCheckRun{MissedThroughMs: &through}}}, 300_000},
	} {
		late, failure := lateCheckSlot(job, tc.runs, 310_000)
		if failure != nil || (late == nil) != (tc.want == 0) || late != nil && *late != tc.want {
			t.Errorf("%s: %v, %v; want %d", name, late, failure, tc.want)
		}
	}
}
