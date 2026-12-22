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

func TestActivityJobDetailFollowsTheSelectedRow(t *testing.T) {
	for _, width := range []uint16{60, 80, 112, 160, 210} {
		a := activityJobsCase(t)
		screenOf(a, width, 36)
		pressKey(a, tui.KeyHome, 0)
		got := screenOf(a, width, 36)
		if !strings.Contains(got, "j4  /  Queue check") || !strings.Contains(got, "Owner     night-2") {
			t.Fatalf("%d job card: %s", width, got)
		}
		for range 3 {
			pressKey(a, tui.KeyDown, 0)
		}
		got = screenOf(a, width, 36)
		if !strings.Contains(got, "j1  /  Queue review") || !strings.Contains(got, "held · Quiet hours") || !strings.Contains(got, "Held to") || !strings.Contains(got, "route restricted") {
			t.Fatalf("%d held: %s", width, got)
		}
		a.orch.snapshot().jobs.listed.rows = nil
		for _, k := range []tui.KeyCodeKind{tui.KeyDown, tui.KeyEnd, tui.KeyHome, tui.KeyUp} {
			pressKey(a, k, 0)
		}
		if screen := screenOf(a, width, 36); !strings.Contains(screen, "No scheduled messages.") || strings.Contains(screen, "Queue review") {
			t.Fatalf("%d stale job: %s", width, screen)
		}
	}
}

func TestActivityJobChangedBeforeConfirm(t *testing.T) {
	for name, mutate := range map[string]func(*boardApp){
		"revision":  func(a *boardApp) { a.cron.cron.jobs[0].Job.Revision++ },
		"preview":   func(a *boardApp) { a.orch.followNow = false },
		"selection": func(a *boardApp) { a.orch.job = nil },
		"stale":     func(a *boardApp) { a.orch.failure = ptr("failed") },
	} {
		t.Run(name, func(t *testing.T) {
			a := activityJobsCase(t)
			a.orchBound("JobRun", false)
			if a.confirm == nil {
				t.Fatal("missing confirmation")
			}
			mutate(a)
			a.confirm.choose(a)
			if a.cron.writing || len(a.jobs) > 0 || a.notice == nil {
				t.Fatal("changed request admitted")
			}
		})
	}
}

func TestActivityJobHistory(t *testing.T) {
	for _, look := range boardLooks() {
		a := dispatchScene(t, look.look)
		a.dispatchCommand("Jobs")
		frame := screenOf(a, 160, 48)
		if !strings.Contains(frame, "Recent attempts") || !strings.Contains(frame, "Next runs & holds") || !strings.Contains(frame, "route restricted") || strings.Contains(frame, "Shift preview") {
			t.Fatal(frame)
		}
		area := a.activityLayout(a.workspaceBody(a.screen)).timeline
		var hit *orchHit
		for _, h := range a.orch.hits {
			if h.control.kind == controlJob && area.Contains(tui.Position{X: h.area.X, Y: h.area.Y}) {
				hit = &h
				break
			}
		}
		if hit == nil {
			t.Fatal("missing history target")
		}
		clickAt(a, hit.area)
		if j := a.orch.selectedJob(); j == nil || j.jobID != hit.control.command || len(j.recentRuns) == 0 || len(a.jobs) > 0 || a.confirm != nil {
			t.Fatal("wrong history job")
		}
	}
}

// A start that failed has no record in Core, so Jobs says what its history
// leaves out and where a failure shows (#8712).
func TestActivityJobsNameWhatTheHistoryLeavesOut(t *testing.T) {
	for _, size := range [][2]uint16{{80, 24}, {80, 36}, {120, 40}, {160, 48}} {
		a := activityJobsCase(t)
		for i := range a.orch.snapshot().jobs.listed.rows {
			a.orch.snapshot().jobs.listed.rows[i].recentRuns = nil
		}
		got := screenOf(a, size[0], size[1])
		if !strings.Contains(got, "No run recorded") {
			t.Errorf("%v: the selected job does not say it has no recorded run:\n%s", size, got)
		}
		if size[0] >= 120 && (!strings.Contains(got, "Failed starts are not recorded here.") || !strings.Contains(got, "Look in the output of the clock that ran.")) {
			t.Errorf("%v: the history does not say what it leaves out:\n%s", size, got)
		}
	}
}

// checkJobsCase turns three listed jobs into checks; the others stay messages.
func checkJobsCase(t *testing.T, look Look) *boardApp {
	t.Helper()
	a := orchFixtureCase(t, "orchestration-jobs", look)
	rows := a.orch.snapshot().jobs.listed.rows
	at := orchWed23 - 90*60_000 // a time that the fixture formats
	set := func(index int, state cronJobState, title string, approved bool, runs ...cronCheckRun) {
		row := &rows[index]
		row.state, row.title, row.approved, row.key, row.hold, row.recentRuns = state, &title, &approved, nil, nil, nil
		for i := range runs {
			row.recentRuns = append(row.recentRuns, cronLastRun{atMS: at, check: &runs[i]})
		}
	}
	set(0, cronJobReady, "Idle check", true, cronCheckRun{"alert", "tui-5 idle 47m, no hold", ""}, cronCheckRun{"ok", "ok", ""}, cronCheckRun{"error", "slow", "probe_timeout"})
	set(1, cronJobReady, "Usage sweep", false, cronCheckRun{"error", "The user has not approved this check.", "unapproved"})
	set(2, cronJobPaused, "Stuck seats", true, cronCheckRun{"error", "Could not confirm that the probe stopped.", "cleanup_unconfirmed"})
	rows[2].pausedBy = ptr("TMT: a process of this check may still run")
	a.orch.job = &rows[0].jobID
	return a
}

func TestCheckJobsShowTheirLastResult(t *testing.T) {
	for _, look := range boardLooks() {
		// The list has the full width at 100 columns and half of it at 240.
		full := screenOf(checkJobsCase(t, look.look), 100, 36)
		for _, want := range []string{"LAST CHECK", "! alert", "○ needs approval", "✕ unapproved", "⏸ paused by TMT", "✕ cleanup unconfirmed", "tui-5 idle 47m, no hold", "Approved"} {
			if !strings.Contains(full, want) {
				t.Errorf("%s: missing %q in\n%s", look.name, want, full)
			}
		}
		split := screenOf(checkJobsCase(t, look.look), 240, 36)
		if strings.Contains(split, "LAST CHECK") || !strings.Contains(split, "23:30     ! alert") {
			t.Errorf("%s: one column must show what a check found last\n%s", look.name, split)
		}
	}
	a := checkJobsCase(t, boardLooks()[0].look)
	row := a.orch.selectedJob()
	a.showActivityJob(row, Obj("jobId", row.jobID, "revision", Num(row.revision), "definition", Obj("message", "Report idle seats."),
		"recentRuns", []any{Obj("check", Obj("outcome", "alert", "result", Obj("summary", "one idle", "probeOutput", "**not bold**",
			"items", []any{Obj("target", "tui-5", "reason", "idle 47m", "suggestedAction", "give it work")})))}))
	frame := screenOf(a, 160, 48)
	for _, want := range []string{"Report idle seats.", "alert: one idle", "- tui-5: idle 47m | suggested: give it work", "**not bold**"} {
		if !strings.Contains(frame, want) {
			t.Errorf("missing %q in\n%s", want, frame)
		}
	}
}

func TestCheckRowsReadWithoutAMessage(t *testing.T) {
	row := orchJob(t, 30, &orchRoster[2][0], "Idle check", "every 30m")
	row.Set("legacy", nil)
	row.Set("kind", "check")
	row.Set("approved", true)
	row.Set("recentRuns", []any{Obj("id", "r1", "recordedAtMs", Num(uint64(1000)), "check", Obj("outcome", "ok", "summary", "ok"))})
	job, ok := readCronJobRow(row)
	if !ok || job.approved == nil || !*job.approved || job.lastCheck() == nil || job.lastCheck().outcome != "ok" {
		t.Fatalf("job = %+v, %v", job, ok)
	}
}
