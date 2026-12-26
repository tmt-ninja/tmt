package storage

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// jobs are the jobs that the timeline names, by the message.
func (f *checkFixture) jobs() map[core.RequestID]string {
	f.Helper()
	page, err := f.store.ReadResponseTimeline(f.Context(), ResponseTimelineQuery{IdentityID: bindingOwnerID, Limit: 50, NowMs: uint64(f.clock.ms), IncludeWaiting: true})
	if err != nil {
		f.Fatal(err)
	}
	named := map[core.RequestID]string{}
	for _, entry := range page.Entries {
		if entry.Kind != "input" {
			continue
		}
		named[*entry.RequestID] = ""
		if job := entry.Job; job != nil {
			named[*entry.RequestID] = job.DisplayID
			if job.Title != nil {
				named[*entry.RequestID] += " " + *job.Title
			}
		}
	}
	return named
}

// Only a message that a job sent names it. A person's shell has no identity
// either, so its message may stand at the same time and have the same text.
func TestTimelineNamesTheJobThatSentAMessage(t *testing.T) {
	f := newCheckFixture(t, false)
	d := jobDefinitionFixture("Look at the seats.")
	d.Schedule.Seconds = 1
	plain := jobRunFixture(t, f.store, d)
	run := func(manual bool, originator core.Originator) core.RequestID {
		t.Helper()
		f.clock.ms += 1000
		in := core.OrchJobRunInput{JobID: plain.ID, Revision: plain.Revision, SlotMs: f.clock.ms, Originator: originator, RetentionDays: 1}
		if manual {
			operation := manualJobOperation
			in.ManualOperationID, in.Actor = &operation, jobTestUser
		}
		result, err := f.service.RunJob(t.Context(), in)
		if err != nil || result.Acceptance == nil {
			t.Fatalf("run: %+v, %v", result, err)
		}
		return result.Acceptance.Receipt.Items[0].RequestID
	}
	nobody, sender := core.Originator{Kind: core.OriginatorUnknown}, bindingOtherID
	want := map[core.RequestID]string{}
	want[run(false, nobody)] = "j2"
	shell := holdRequest()
	shell.RequestID, shell.AttemptID, shell.Message, shell.Originator = "shell", "attempt-shell", d.Message, nobody
	shell.ExpiresAtMs = uint64(f.clock.ms) + 60_000
	if _, err := f.service.Enqueue(t.Context(), shell); err != nil {
		t.Fatal(err)
	}
	want["shell"] = ""
	want[run(true, core.Originator{Kind: core.OriginatorExplicit, IdentityID: &sender})] = "j2"
	want[f.slot(checkAlert).Acceptance.Receipt.Items[0].RequestID] = "j1 Idle check"
	expect := func(when string) {
		t.Helper()
		if got := f.jobs(); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s:\n %v, want\n %v", when, got, want)
		}
	}
	expect("sent")

	// The name is the one that the job has now; a removed job has none.
	editResumeFixture(t, f.store, "UPDATE orchestration_jobs SET title='Seats' WHERE id=?", plain.ID)
	for id, name := range want {
		if name == "j2" {
			want[id] = "j2 Seats"
		}
	}
	expect("renamed")
	editResumeFixture(t, f.store, "UPDATE orchestration_jobs SET removed=1 WHERE id=?", plain.ID)
	for id, name := range want {
		if name == "j2 Seats" {
			want[id] = ""
		}
	}
	expect("removed")
}

// Set TIMELINE_JOBS_COST=1 to print what naming the jobs costs in a store with
// a week of runs.
func TestTimelineJobsCost(t *testing.T) {
	if os.Getenv("TIMELINE_JOBS_COST") == "" {
		t.Skip("measures only")
	}
	f := newCheckFixture(t, false)
	for range 45 {
		f.slot(checkAlert)
	}
	read := func(name string) {
		f.jobs()
		took := time.Now()
		for range 200 {
			f.jobs()
		}
		t.Logf("%s: %v for a page", name, time.Since(took)/200)
	}
	read("45 job messages, 45 runs")
	editResumeFixture(t, f.store, strings.ReplaceAll(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<20000)
		INSERT INTO orchestration_job_runs(job_id,revision,slot_ms,observed_slot_ms,manual,recorded_ms,outcome,finished_ms,result)
		SELECT ?1,1,NOW+i,NOW+i,0,NOW+i,'ok',NOW+i,'{}' FROM n`, "NOW", fmt.Sprint(f.clock.ms)), f.job.ID)
	read("the same page after 20,000 newer runs")
	editResumeFixture(t, f.store, "UPDATE request_attempts SET origin='person'")
	read("the same page without job messages")
}
