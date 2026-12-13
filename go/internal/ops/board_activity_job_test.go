package ops

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func activityJobsCase(t *testing.T) *boardApp {
	t.Helper()
	a := orchFixtureCase(t, "orchestration-jobs", boardLooks()[0].look)
	row := a.orch.selectedJob()
	if row == nil || row.key == nil {
		t.Fatal("no scoped job")
	}
	jobs := cronViews(t, 1, "product", row.key.RoomID)
	jobs[0].Job.Revision = row.revision
	jobs[0].Job.OwnerID = row.ownerID
	a.cron.replace(&boardCron{jobs: jobs, actor: ManagementActor{sceneMember, "worker"}}, "")
	return a
}

func TestActivityJobWrites(t *testing.T) {
	for _, tc := range []struct{ name, action string }{{"JobPause", "Pause"}, {"PlanToggle", "Pause"}, {"JobRun", "Run now"}, {"ReleaseHeld", "Run now"}} {
		t.Run(tc.name, func(t *testing.T) {
			a := activityJobsCase(t)
			a.orchBound(tc.name, false)
			a.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 100, 36)))
			if a.confirm == nil || a.confirm.action != tc.action || a.confirm.state.Focus.Index != 1 || len(a.jobs) != 0 {
				t.Fatal("expected cancel-first confirmation")
			}
			a.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
			if a.confirm != nil || len(a.jobs) != 0 {
				t.Fatal("default confirmation must cancel")
			}
			a.orchBound(tc.name, false)
			a.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 100, 36)))
			a.key(plainKey(tui.KeyCode{Kind: tui.KeyLeft}))
			a.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
			if !a.cron.writing || len(a.jobs) != 1 {
				t.Fatal("confirmed request did not reach Timers exactly once")
			}
		})
	}
	a := activityJobsCase(t)
	a.orchBound("OrchestrationEdit", false)
	if d := a.cron.draft; d == nil || !d.shown || d.req.change.ExpectedRevision != a.orch.selectedJob().revision || d.editors[1].String() != "job number 1" {
		t.Fatal("edit did not use viewed definition")
	}
	a = activityJobsCase(t)
	a.snapshot().Roster.Squads = []OpsSquad{{Name: "product", RoomID: sceneRoom, Members: []string{*a.orch.selected}}}
	a.orchBound("JobNew", false)
	if d := a.cron.draft; d == nil || !d.shown || d.scopeOwner != *a.orch.selected || d.req.change.RoomID != sceneRoom {
		t.Fatal("new timer lost the agent or room")
	}
	a = orchFixtureCase(t, "orchestration-plans", boardLooks()[0].look)
	a.orchBound("JobNew", false)
	if !a.planFormShown() || a.cron.draft != nil {
		t.Fatal("new rule key intercepted by Jobs")
	}
}

func TestActivityJobStale(t *testing.T) {
	a := activityJobsCase(t)
	a.cron.cron.jobs[0].Job.Revision++
	a.orchBound("JobRun", false)
	if a.confirm != nil || a.notice == nil || len(a.jobs) > 0 {
		t.Fatal("stale revision admitted")
	}
	a = activityJobsCase(t)
	a.orch.selectedJob().key = nil
	a.orchBound("OrchestrationEdit", false)
	if a.cron.draft != nil || a.notice == nil {
		t.Fatal("offered to edit an unscoped job")
	}
	a = activityJobsCase(t)
	a.orchBound("JobPause", false)
	a.cron.cron.actor.ID = "another"
	a.confirm.choose(a)
	if a.cron.writing || len(a.jobs) > 0 || a.notice == nil {
		t.Fatal("changed caller admitted")
	}
}

func TestActivityJobMessage(t *testing.T) {
	a := activityJobsCase(t)
	row := a.orch.selectedJob()
	doc := Obj("jobId", row.jobID, "revision", Num(row.revision+1), "definition", Obj("message", strings.Repeat("first line\n\n", 60)+"last line"))
	a.showActivityJob(row, doc)
	if a.orch.jobText != nil {
		t.Fatal("stale message opened")
	}
	doc.Set("revision", Num(row.revision))
	a.showActivityJob(row, doc)
	draw := func() string {
		b := tui.EmptyBuffer(tui.NewRect(0, 0, 100, 36))
		a.renderFrame(b)
		lines, _ := encodeFrame(b)
		return strings.Join(lines, "\n")
	}
	if !a.modalOpen() || !strings.Contains(draw(), "first line") {
		t.Fatal("missing first line")
	}
	a.key(plainKey(tui.KeyCode{Kind: tui.KeyEnd}))
	if !strings.Contains(draw(), "last line") {
		t.Fatal("missing last line")
	}
	a.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	if a.modalOpen() {
		t.Fatal("Esc left overlay open")
	}
	a.showActivityJob(row, doc)
	draw()
	a.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft})
	if a.modalOpen() {
		t.Fatal("outside click left overlay open")
	}
}
