package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

const restoreSample = `{"digest":"plan:first","total":3,"truncated":false,"plainWindows":2,
"hosts":[{"host":"herdr","title":"Herdr","available":true},{"host":"pty","title":"built-in","available":false,"reason":"Driver unavailable"},{"host":"rex","title":"rex","available":true},{"host":"tmux","title":"tmux","available":true}],
"members":[
{"identityId":"a","name":"ada","from":{"host":"tmux","session":"dev"},"to":{"host":"rex","session":"dev"},"outcome":"starts"},
{"identityId":"b","name":"ben","from":{"host":"tmux","session":"work"},"to":{"host":"tmux","session":"work"},"outcome":"stays"},
{"identityId":"c","name":"cam","from":{"host":"","session":""},"to":{"host":"","session":""},"outcome":"missing","reason":"Identity missing","nextStep":"Start a new member."}]}`

func restoreResult() string {
	return strings.NewReplacer("starts", "started", "stays", "stayed", `"missing"`, `"failed"`, "Identity missing", "Launch refused", "Start a new member.", "Check the driver.").Replace(restoreSample)
}

func restoreCase(t *testing.T, scene string, look Look) *boardApp {
	t.Helper()
	a := recoveryCase(t, "snapshots-generations", look)
	sample := restoreSample
	job := recoveryJob{kind: recoveryJobTeam}
	r := &teamRestore{}
	if scene != "restore-where" {
		r.stage, r.host = teamPreview, "rex"
		job.host = r.host
	}
	if scene == "restore-results" {
		r.stage = teamResults
		job.plan = restoreCase(t, "restore-preview", look).recovery.team.plan
		sample = restoreResult()
	}
	value, err := Decode([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	outcome, failure := decodeTeamPlan(value.(*Object), job, job.plan == nil)
	if failure != nil {
		t.Fatal(failure)
	}
	r.plan = outcome.team
	a.recovery.team = r
	return a
}

func TestTeamRestoreThroughCore(t *testing.T) {
	for _, host := range []string{"", "rex"} {
		t.Run("host-"+host, func(t *testing.T) {
			calls := filepath.Join(t.TempDir(), "calls")
			original := strings.Replace(restoreSample, `"to":{"host":"rex"`, `"to":{"host":"tmux"`, 1)
			flag := ""
			plan, result := original, strings.Replace(restoreResult(), `"to":{"host":"rex"`, `"to":{"host":"tmux"`, 1)
			if host != "" {
				flag = " --host " + host
				plan, result = restoreSample, restoreResult()
			}
			core := fakeTMT(t, `printf '%s\n' "$*" >> '`+calls+`'
case "$*" in
"workspace ls --json") echo '{"version":1,"host":"pty","snapshots":[]}' ;;
"workspace restore --plan --json"|"workspace restore --plan --host rex --json")
 if grep -q -- '--expect' '`+calls+`'; then echo '`+strings.Replace(plan, "plan:first", "plan:second", 1)+`'
 elif test "$4" = --host; then echo '`+plan+`'
 else echo '`+original+`'; fi ;;
"workspace restore --expect plan:first`+flag+` --json") echo '{"error":{"code":"WORKSPACE_PLAN_CHANGED","message":"changed"}}';exit 1 ;;
"workspace restore --expect plan:second`+flag+` --json") echo '`+strings.Replace(result, "plan:first", "plan:second", 1)+`';exit 1 ;;
*) exit 9 ;;
esac`)
			a := sceneBoard(t, boardLooks()[0].look)
			key := func(k tui.KeyCodeKind) { pressKey(a, k, 0) }
			paint := func(parts ...string) {
				t.Helper()
				s := screenOf(a, 80, 24)
				for _, part := range parts {
					if !strings.Contains(s, part) {
						t.Fatalf("missing %q\n%s", part, s)
					}
				}
			}
			a.workspaceAction("WorkspaceSnapshots")
			runJobs(t, a, core)
			paint("Restore team")
			key(tui.KeyEnter)
			runJobs(t, a, core)
			paint("Where should they open?", "Driver unavailable", "Where they were", "Herdr members go back to Herdr.")
			r := a.recovery.team
			if len(r.list.Rows()) != 4 {
				t.Fatal(r.list.Rows())
			}
			clickAt(a, r.frame.Geometry[1].Visible)
			if id, _ := r.list.Selected(); id != inPlace {
				t.Fatalf("disabled host selected %s", id)
			}
			if host != "" {
				key(tui.KeyDown)
				paint("Rex")
			}
			key(tui.KeyEnter)
			runJobs(t, a, core)
			key(tui.KeyEnter)
			if a.recovery.task != nil {
				t.Fatal("confirmed before preview paint")
			}
			paint("2 windows without a member open too", "ada", "ben", "cam", "Identity missing", "Start a new member.", "Restore 1 member")
			if host != "" {
				paint("tmux / dev → Rex / dev")
			}
			key(tui.KeyEnter)
			runJobs(t, a, core)
			runJobs(t, a, core)
			key(tui.KeyEnter)
			if a.recovery.task != nil {
				t.Fatal("replayed after plan change")
			}
			paint("Plan changed. Nothing started.", "Restore 1 member")
			screenOf(a, 25, 10)
			key(tui.KeyEnter)
			if a.recovery.task != nil {
				t.Fatal("confirmed clipped form")
			}
			paint("Restore 1 member")
			a.nowMS = uint64(time.Date(2026, 12, 27, 22, 41, 0, 0, a.recovery.zone).UnixMilli())
			clickAt(a, *r.hits.Buttons[0])
			paint("Restoring… started 22:41.")
			key(tui.KeyEnter)
			key(tui.KeyEsc)
			jobs := a.TakeJobs()
			if len(jobs) != 1 || !jobs[0].Aside() || a.recovery.active {
				t.Fatal("restore must run once beside the board")
			}
			a.Apply(jobs[0].Run(core))
			a.workspaceAction("WorkspaceSnapshots")
			paint("2 windows without a member were in the plan", "1 started", "1 stayed", "1 failed", "Launch refused", "Check the driver.")
			if len(a.TakeJobs()) != 0 {
				t.Fatal("reopening submitted work")
			}
			raw, err := os.ReadFile(calls)
			want := "workspace ls --json\nworkspace restore --plan --json\n"
			if host != "" {
				want += "workspace restore --plan" + flag + " --json\n"
			}
			want += "workspace restore --expect plan:first" + flag + " --json\nworkspace restore --plan" + flag + " --json\nworkspace restore --expect plan:second" + flag + " --json\n"
			if err != nil || string(raw) != want {
				t.Fatalf("calls %s, %v", raw, err)
			}
		})
	}
}

func TestTeamRestoreRejectsIncompletePlans(t *testing.T) {
	for _, change := range [][2]string{{"plan:first", "first"}, {"false", "true"}, {`"total":3`, `"total":2`}, {`"b"`, `"a"`}, {"starts", "started"}, {"rex", "--fresh"}, {"Driver unavailable", ""}} {
		v, err := Decode([]byte(strings.Replace(restoreSample, change[0], change[1], 1)))
		if err != nil {
			t.Fatal(err)
		}
		if _, failure := decodeTeamPlan(v.(*Object), recoveryJob{}, true); failure == nil {
			t.Fatalf("accepted %v", change)
		}
	}
}

func TestTeamRestoreGuardedResults(t *testing.T) {
	for _, tc := range []struct {
		code, want string
		unknown    bool
	}{
		{"WORKSPACE_RESTORE_RUNNING", "A restore is already running.", false},
		{"SQUAD_WORKSPACE_INVALID", "No report came back", true},
	} {
		t.Run(tc.code, func(t *testing.T) {
			a := restoreCase(t, "restore-preview", boardLooks()[0].look)
			c := a.recovery
			screenOf(a, 80, 24)
			pressKey(a, tui.KeyEnter, 0)
			if c.task == nil || !c.writing() {
				t.Fatal("expected a single guarded write")
			}
			if next := c.loaded(c.task, nil, newError(tc.code, "No report")); next != nil {
				t.Fatal("automatic retry")
			}
			if got := screenOf(a, 80, 24); !strings.Contains(got, tc.want) || strings.Contains(got, "failed") || strings.Contains(got, "Restore 1 member") {
				t.Fatal(got)
			}
			pressKey(a, tui.KeyEsc, 0)
			if c.active || (c.unknown != nil) != tc.unknown {
				t.Fatal("lost restore status")
			}
			if c.open() != nil {
				t.Fatal("reopening retried")
			}
			screenOf(a, 80, 24)
			pressKey(a, tui.KeyEnter, 0)
			if c.team != nil || c.unknown != nil || c.task == nil || c.task.job.kind != recoveryJobList {
				t.Fatal("Back did not return to inventory")
			}
		})
	}
}

func TestTeamRestoreScrollAndBack(t *testing.T) {
	a := restoreCase(t, "restore-preview", boardLooks()[0].look)
	r := a.recovery.team
	r.plan.members[1].to = "Rex / live"
	for range 40 {
		r.plan.members = append(r.plan.members, r.plan.members[0])
	}
	if got := screenOf(a, 80, 24); !strings.Contains(got, "more ↓") {
		t.Fatal(got)
	}
	pressKey(a, tui.KeyEnd, 0)
	if got := screenOf(a, 80, 24); !strings.Contains(got, "Start a new member.") || !strings.Contains(got, "stays · Rex / live") || strings.Contains(got, "stays · tmux") {
		t.Fatal(got)
	}
	pressKey(a, tui.KeyRight, 0)
	pressKey(a, tui.KeyEnter, 0)
	c := a.recovery
	if c.task == nil || c.task.job.writes() || c.task.job.host != "" || c.team.stage != teamWhere {
		t.Fatal("Back must read in-place options")
	}
}

func TestTeamRestoreNoStarts(t *testing.T) {
	a := restoreCase(t, "restore-preview", boardLooks()[0].look)
	r := a.recovery.team
	r.plan.members = r.plan.members[1:]
	r.plan.windows = 0
	if got := screenOf(a, 80, 24); !strings.Contains(got, "Nothing to open") || strings.Contains(got, "without a member") {
		t.Fatal(got)
	}
	pressKey(a, tui.KeyEnter, 0)
	if a.recovery.task != nil {
		t.Fatal("submitted empty plan")
	}
	r.plan.windows = 1
	if got := screenOf(a, 80, 24); !strings.Contains(got, "Restore windows") || !strings.Contains(got, "1 window without a member opens too") {
		t.Fatal(got)
	}
	pressKey(a, tui.KeyEnter, 0)
	if !a.recovery.writing() {
		t.Fatal("plain windows need a restore")
	}
}

func TestTeamRestoreLongUnavailableReason(t *testing.T) {
	a := restoreCase(t, "restore-where", boardLooks()[0].look)
	r := a.recovery.team
	r.plan.hosts = []teamHost{{id: "rex", title: "Rex", reason: strings.Repeat("Driver unavailable. ", 50) + "Install the driver."}}
	screenOf(a, 80, 24)
	for range 4 {
		pressKey(a, tui.KeyPageDown, 0)
		screenOf(a, 80, 24)
	}
	if got := screenOf(a, 80, 24); !strings.Contains(got, "Install the driver.") {
		t.Fatal(got)
	}
	pressKey(a, tui.KeyEnter, 0)
	if r.stage != teamWhere || a.recovery.task != nil {
		t.Fatal("accepted invisible destination")
	}
	if got := screenOf(a, 80, 24); !strings.Contains(got, "› Where they were") {
		t.Fatal(got)
	}
}

func TestTeamRestoreHungRead(t *testing.T) {
	a := restoreCase(t, "restore-preview", boardLooks()[0].look)
	c := a.recovery
	c.team.plan = nil
	task := c.read(recoveryJob{kind: recoveryJobTeam, host: "rex"})
	fifo := filepath.Join(t.TempDir(), "blocked")
	core := fakeTMT(t, `mkfifo '`+fifo+`' || exit 1
 read -r line < '`+fifo+`'`)
	out, err := runRecoveryWithin(core, task.job, time.Second)
	if _, statErr := os.Stat(fifo); statErr != nil || err == nil || !strings.Contains(err.Message, "did not finish in time") {
		t.Fatalf("stand-in %v, timeout %v", statErr, err)
	}
	if next := c.loaded(task, out, err); next != nil {
		t.Fatal("retried without input")
	}
	got := screenOf(a, 80, 24)
	for _, part := range []string{"Could not read the restore plan.", "Try again", "Back"} {
		if !strings.Contains(got, part) {
			t.Fatal(got)
		}
	}
	pressKey(a, tui.KeyEnter, 0)
	if c.task == nil || c.task.job.writes() || c.task.job.host != "rex" {
		t.Fatal("retry must read the same destination")
	}
	c.loaded(c.task, nil, err)
	screenOf(a, 80, 24)
	pressKey(a, tui.KeyRight, 0)
	pressKey(a, tui.KeyEnter, 0)
	if c.team.stage != teamWhere || c.task == nil || c.task.job.host != "" || c.task.job.writes() {
		t.Fatal("Back must read the destination list")
	}
}

func TestTeamRestoreEscDropsRead(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	a.workspaceAction("WorkspaceSnapshots")
	runJobs(t, a, fakeTMT(t, `echo '{"version":1,"host":"pty","snapshots":[]}'`))
	screenOf(a, 80, 24)
	pressKey(a, tui.KeyEnter, 0)
	runJobs(t, a, fakeTMT(t, "echo '"+restoreSample+"'"))
	c := a.recovery
	screenOf(a, 80, 24)
	pressKey(a, tui.KeyDown, 0)
	screenOf(a, 80, 24)
	pressKey(a, tui.KeyEnter, 0)
	old := c.task
	jobs := a.TakeJobs()
	if old == nil || len(jobs) != 1 || !jobs[0].Aside() {
		t.Fatal("expected a plan read beside the board")
	}
	// A response can be ready while the key is queued ahead of delivery.
	late := jobs[0].Run(fakeTMT(t, "echo '"+restoreSample+"'"))
	pressKey(a, tui.KeyEsc, 0)
	if c.active || c.task != nil || !old.dropped.Load() {
		t.Fatal("Esc did not abandon the read")
	}
	a.workspaceAction("WorkspaceSnapshots")
	fresh := c.task
	if fresh == nil || fresh == old || fresh.job.host != "rex" || fresh.job.writes() {
		t.Fatal("expected a fresh Rex preview")
	}
	a.Apply(late)
	if c.task != fresh || c.team.plan != nil {
		t.Fatal("late result replaced fresh request")
	}
	runJobs(t, a, fakeTMT(t, "echo '"+strings.Replace(restoreSample, "plan:first", "plan:fresh", 1)+"'"))
	if c.team.plan == nil || c.team.plan.digest != "plan:fresh" {
		t.Fatal("fresh response was not applied")
	}
}
