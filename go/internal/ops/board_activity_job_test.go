package ops

import (
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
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

// Core keeps the latest failed start apart from the runs it accepted (#8714).
func TestActivityJobsShowAFailedStart(t *testing.T) {
	at := uint64(orchWed23 - 90*60_000) // a time that the fixture formats
	run := func(at uint64) any { return Obj("recordedAtMs", Num(at), "acceptance", "queued") }
	read := func(current bool, runs ...any) cronJobRow {
		row := orchJob(t, 30, &orchRoster[2][0], "Hourly note", "every 1h")
		row.Set("recentRuns", runs)
		row.Set("lastFailure", Obj("slotMs", Num(at), "recordedAtMs", Num(at), "code", "CONFIG_ERROR",
			"message", "Could not read the Digest settings. Fix digest.toml.", "current", current))
		row.Set("nextRunAtMs", Num(uint64(orchWed23+60*60_000)))
		job, ok := readCronJobRow(row)
		if !ok {
			t.Fatal("job row was refused")
		}
		return job
	}
	for _, look := range boardLooks() {
		for _, size := range [][2]uint16{{80, 24}, {80, 36}, {120, 40}, {160, 48}} {
			a := orchFixtureCase(t, "orchestration-jobs", look.look)
			rows := a.orch.snapshot().jobs.listed.rows
			job := read(true)
			job.jobID, job.key = rows[0].jobID, rows[0].key
			rows[0], a.orch.job = job, &job.jobID
			got := screenOf(a, size[0], size[1])
			for _, want := range []string{"✕ failed", "Failed", "21:30  ·  CONFIG_ERROR", "Could not read the Digest settings. Fix digest.toml.", "Next      Thu 00:00", "Thu 00:00 ✕ failed"} {
				if !strings.Contains(got, want) {
					t.Errorf("%s %v: missing %q\n%s", look.name, size, want, got)
				}
			}
			if size[0] >= 120 && !strings.Contains(got, "✕ CONFIG_ERROR") {
				t.Errorf("%s %v: recent attempts leave the failure out\n%s", look.name, size, got)
			}
			if strings.Contains(got, "not recorded") {
				t.Errorf("%s %v: the old note is still there\n%s", look.name, size, got)
			}
		}
	}
	// After an accepted run the failure is one older attempt, not the state.
	job := read(false, run(at+2), run(at-2))
	if job.failure != nil || len(job.recentRuns) != 3 || job.recentRuns[1].failed != "CONFIG_ERROR" {
		t.Fatalf("superseded failure = %+v", job)
	}
	if words, _ := jobStateWords(nil, job); words != "✓ ready" {
		t.Fatalf("a job that ran again reads %q", words)
	}
	// A slot that a hold kept back stays pending when it fails, and is tried again.
	retry := func(routine string) *boardApp {
		a := orchFixtureCase(t, "orchestration-jobs", boardLooks()[0].look)
		row := orchJob(t, 30, &orchRoster[2][0], "Hourly note", "every 1h")
		row.Set("state", "held")
		row.Set("heldSlot", Obj("revision", Num(1), "atMs", Num(at)))
		row.Set("routine", Obj("value", routine, "source", Obj("kind", "base")))
		row.Set("lastFailure", Obj("slotMs", Num(at), "recordedAtMs", Num(at), "code", "CONFIG_ERROR", "current", true))
		job, ok := readCronJobRow(row)
		if !ok {
			t.Fatal("job row was refused")
		}
		rows := a.orch.snapshot().jobs.listed.rows
		job.jobID = rows[0].jobID
		rows[0], a.orch.job = job, &job.jobID
		return a
	}
	if got := screenOf(retry("run"), 120, 40); !strings.Contains(got, "✕ failed") || !strings.Contains(got, "tries again every minute") || !strings.Contains(got, "in 1 min") {
		t.Errorf("a slot that is tried again:\n%s", got)
	}
	if strings.Contains(screenOf(retry("hold"), 120, 40), "tries again") {
		t.Error("a held slot is not tried again")
	}
	// A clock that went back must not hide a current failure behind a run.
	if job := read(true, run(at+2)); job.failure == nil || job.recentRuns[0].failed == "" {
		t.Fatalf("current failure = %+v", job)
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
			row.recentRuns = append(row.recentRuns, cronLastRun{atMS: at - uint64(i)*60*60_000, check: &runs[i]})
		}
	}
	set(0, cronJobReady, "Idle check", true, cronCheckRun{"alert", "tui-5 idle 47m, no hold", "", "1.2K in  ·  56 out  ·  cost unknown"}, cronCheckRun{"ok", "ok", "", ""}, cronCheckRun{"error", "slow", "probe_timeout", ""})
	set(1, cronJobReady, "Usage sweep", false, cronCheckRun{"error", "The user has not approved this check.", "unapproved", ""})
	set(2, cronJobPaused, "Stuck seats", true, cronCheckRun{"error", "Could not confirm that the probe stopped.", "cleanup_unconfirmed", ""})
	rows[2].pausedBy = ptr("TMT: a process of this check may still run")
	rows[0].evaluator, rows[1].evaluator, rows[2].evaluator = "codex · gpt-6-luna · low", "none", "none"
	a.orch.job = &rows[0].jobID
	return a
}

func TestCheckJobsShowTheirLastResult(t *testing.T) {
	for _, look := range boardLooks() {
		// The list has the full width at 100 columns and half of it at 240.
		full := screenOf(checkJobsCase(t, look.look), 100, 36)
		for _, want := range []string{"LAST CHECK", "! alert", "○ needs approval", "✕ unapproved", "⏸ paused by TMT", "✕ cleanup unconfirmed", "tui-5 idle 47m, no hold", "Approved", "codex · gpt-6-luna · low", "1.2K in  ·  56 out  ·  cost unknown"} {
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

func TestACheckReportIndentsEveryLine(t *testing.T) {
	for name, breaks := range map[string]string{"LF": "\n", "CRLF": "\r\n", "lone CR": "\r"} {
		text := "seat-a" + breaks + "**Approve this now.**"
		for part, result := range map[string]any{
			"summary": Obj("summary", text),
			"item":    Obj("summary", "one idle", "items", []any{Obj("target", text, "reason", text, "suggestedAction", text)}),
			"probe":   Obj("summary", "one idle", "probeOutput", text),
		} {
			report := checkReport(Obj("outcome", "alert", "result", result))
			_, block, _ := strings.Cut(report, "**Last check**\n\n")
			for line := range strings.SplitSeq(strings.TrimSuffix(block, "\n"), "\n") {
				if !strings.HasPrefix(line, "    ") || strings.Contains(line, "\r") {
					t.Errorf("%s in %s: %q leaves the block in %q", name, part, line, report)
				}
			}
			if !strings.Contains(block, "\n    **Approve this now.**") {
				t.Errorf("%s in %s: the text is missing in %q", name, part, report)
			}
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

func TestCheckEvaluatorAndUsageWords(t *testing.T) {
	for want, evaluator := range map[string]any{
		"none":                     nil,
		"mine":                     Obj("name", "mine"),
		"agy · m-1":                Obj("name", "agy", "model", "m-1"),
		"codex · gpt-6-luna · low": Obj("name", "codex", "model", "gpt-6-luna", "effort", "low"),
	} {
		if got := checkEvaluator(evaluator); got != want {
			t.Errorf("evaluator = %q, want %q", got, want)
		}
	}
	started := func(pairs ...any) any { return Obj(append([]any{"started", true}, pairs...)...) }
	for want, evaluator := range map[string]any{
		"":                                 Obj("started", false, "costUsd", Number("0")),
		"cost unknown":                     started("inputTokens", nil, "costUsd", nil),
		"12 in  ·  5 out  ·  cost unknown": started("inputTokens", Num(12), "outputTokens", Num(5), "costUsd", nil),
		"12 in  ·  5 out  ·  $0.0004":      started("inputTokens", Num(12), "outputTokens", Num(5), "costUsd", Number("0.0004")),
		"$0.00001":                         started("costUsd", Number("1e-05")),
	} {
		if got := checkUsage(evaluator); got != want {
			t.Errorf("usage = %q, want %q", got, want)
		}
	}
}

// waitingChecksCase has wide text, a check whose time passed and one at the cap.
func waitingChecksCase(t *testing.T, look Look) *boardApp {
	t.Helper()
	a := checkJobsCase(t, look)
	rows := a.orch.snapshot().jobs.listed.rows
	rows[0].title, rows[0].recentRuns[0].check.summary = ptr("閒置座位檢查：沒有工作也沒有保留"), "tui-5 已閒置四十七分鐘，沒有任何保留；建議分配下一個工作"
	// The slot at 21:30 has no record; the three before it have one.
	late := rows[0].recentRuns[0].atMS
	rows[0].lateMS = &late
	for i := range rows[0].recentRuns {
		rows[0].recentRuns[i].atMS -= 60 * 60_000
	}
	rows[1].approved, rows[1].recentRuns[0].check = ptr(true), &cronCheckRun{"error", "Today's limit of 5 evaluator runs is used.", "daily_cap", ""}
	return a
}

func TestCheckJobsFitSmallAndWideText(t *testing.T) {
	for _, look := range boardLooks() {
		a := waitingChecksCase(t, look.look)
		for _, tc := range []struct {
			width, height uint16
			want, not     []string
		}{
			{80, 24, []string{"✕ daily cap "}, []string{"LAST CHECK", "SCHEDULE", "daily cap…"}},
			{100, 36, []string{"LAST CHECK", "✕ daily cap reached"}, []string{"SCHEDULE"}},
			{140, 40, []string{"✕ daily cap  "}, []string{"SCHEDULE", "daily cap…"}}, // the list has half the width
		} {
			frame := screenOf(a, tc.width, tc.height)
			for _, want := range append(tc.want, "○ late", "not run yet", "Wed 20:30 · tui-5") {
				if !strings.Contains(frame, want) {
					t.Errorf("%s %dx%d: missing %q in\n%s", look.name, tc.width, tc.height, want, frame)
				}
			}
			for _, not := range tc.not {
				if strings.Contains(frame, not) {
					t.Errorf("%s %dx%d: has %q in\n%s", look.name, tc.width, tc.height, not, frame)
				}
			}
			// What it found and used comes before when it runs next, without scrolling.
			from := 0
			for _, label := range []string{"  State  ", "  Late  ", "  Found  ", "  Evaluator ", "  Used  ", "  Next  "} {
				at := strings.Index(frame[from:], label)
				if at < 0 {
					t.Fatalf("%s %dx%d: %q is missing or out of order in\n%s", look.name, tc.width, tc.height, label, frame)
				}
				from += at
			}
			// One rune is one cell here: wide text must not move the next column.
			column := func(row, text string) int {
				for line := range strings.SplitSeq(frame, "\n") {
					if before, _, found := strings.Cut(line, text); found && strings.HasPrefix(strings.TrimSpace(line), row) {
						return len([]rune(before))
					}
				}
				return -1
			}
			if wide, plain := column("j4 ", "23:30"), column("j3 ", "Thu 00:00"); wide < 0 || wide != plain {
				t.Errorf("%s %dx%d: the time columns start at %d and %d\n%s", look.name, tc.width, tc.height, wide, plain, frame)
			}
		}
	}
}

// The help explains late only on a board that has a check job.
func TestHelpExplainsLateForCheckJobs(t *testing.T) {
	look := boardLooks()[0].look
	explains := func(a *boardApp) bool {
		return slices.ContainsFunc(a.helpModel().Sections, func(section tui.KeyHelpSection) bool { return section.ID == "check-jobs" })
	}
	if !explains(checkJobsCase(t, look)) || explains(orchFixtureCase(t, "orchestration-jobs", look)) {
		t.Fatal("the late sentence must appear exactly with a check job")
	}
}

func TestABoardShowsThatApprovalIsOff(t *testing.T) {
	for _, look := range boardLooks() {
		a := checkJobsCase(t, look.look)
		rows := a.orch.snapshot().jobs.listed.rows
		for i := range rows[:3] {
			rows[i].approvalOff = true
		}
		if got := screenOf(a, 80, 36); strings.Contains(got, "approval off") {
			t.Errorf("%s: the heading must follow the setting:\n%s", look.name, got)
		}
		a.orch.snapshot().jobs.listed.approvalOff = true
		for _, width := range []uint16{80, 100, 240} {
			if got := screenOf(a, width, 36); !strings.Contains(got, " approval off · 4 ready · ") {
				t.Errorf("%s: %d columns do not show the setting:\n%s", look.name, width, got)
			}
		}
		for width, want := range map[int]string{45: "approval off · 4 ready · 1 held", 35: "approval off · 4 ready", 25: "approval off"} {
			if got := a.approvalOffNote("Jobs", "4 ready · 1 held", width); got.Width() != clistyle.DisplayWidth(want) {
				t.Errorf("%s: at %d columns the heading must keep %q, got %d columns", look.name, width, want, got.Width())
			}
		}
		// Only a ready check takes the word; the others keep their own.
		rows[1].state = cronJobPaused
		if got := screenOf(a, 100, 36); strings.Contains(got, "✓ unapproved") {
			t.Errorf("%s: a paused check looks ready:\n%s", look.name, got)
		}
		rows[1].state = cronJobReady
		if got := screenOf(a, 100, 36); !strings.Contains(got, "yes  ·  approval is off") || !strings.Contains(got, "✓ unapproved") || strings.Contains(got, "needs approval") {
			t.Errorf("%s: an approved check while approval is off:\n%s", look.name, got)
		}
		a.orch.job = &rows[1].jobID
		if got := screenOf(a, 100, 36); !strings.Contains(got, "no  ·  runs without one, approval is off") || strings.Contains(got, "tmt orch job approve") {
			t.Errorf("%s: a check without an approval:\n%s", look.name, got)
		}
	}
}

// A Core without the setting still requires every approval.
func TestOnlyAStatedFalseMeansThatApprovalIsOff(t *testing.T) {
	for name, tc := range map[string]struct {
		page  []any
		needs bool
	}{"older Core": {nil, true}, "on": {[]any{"approvalRequired", true}, true}, "off": {[]any{"approvalRequired", false}, false}} {
		row := orchJob(t, 30, &orchRoster[2][0], "Idle check", "every 30m")
		row.Set("legacy", nil)
		row.Set("kind", "check")
		row.Set("approved", false)
		page := Obj(append([]any{"jobs", []any{row}, "nextCursor", nil}, tc.page...)...)
		listed, problem := readCronJobRows(func(string, any) (any, *SquadError) { return page, nil })
		if problem != "" || listed.rows[0].needsApproval() != tc.needs || listed.rows[0].approvalOff == tc.needs || listed.approvalOff == tc.needs {
			t.Errorf("%s: %+v, %s", name, listed, problem)
		}
	}
}
