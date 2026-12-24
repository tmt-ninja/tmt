package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/jobcalendar"
)

// Ports of cron_service/tests.rs over the shared Python fake Core.

const (
	cronUser   = "11111111-1111-4111-8111-111111111111"
	cronLead   = "22222222-2222-4222-8222-222222222222"
	cronWorker = "33333333-3333-4333-8333-333333333333"
	cronRoomID = "44444444-4444-4444-8444-444444444444"
)

type cronFixture struct {
	t    *testing.T
	root string
	core *Core
}

func newCronFixture(t *testing.T) *cronFixture {
	t.Helper()
	root := t.TempDir()
	model := Obj("room", cronRoomID, "user", cronUser, "caller", nil, "retired", []any{}, "rosterWithout", []any{}, "hooks", []any{},
		"calls", []any{}, "notices", []any{}, "noticeFailure", false, "hookFailure", false,
		"members", []any{Obj("id", cronUser, "name", "Ben", "lifetime", "saved", "metadata", Obj()),
			Obj("id", cronLead, "name", "Sol", "lifetime", "saved", "metadata", Obj("squad.product.lead.marker", "true")),
			Obj("id", cronWorker, "name", "worker", "lifetime", "saved", "metadata", Obj())})
	script, err := os.ReadFile("testdata/cron_core.py")
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"model.json": Encode(model), "ops.toml": "", "core.py": string(script)} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	executable := filepath.Join(root, "tmt")
	writeExecutable(t, executable, pythonCoreCommand)
	return &cronFixture{t, root, &Core{executable: executable}}
}

func (f *cronFixture) model() *Object {
	data, err := os.ReadFile(filepath.Join(f.root, "model.json"))
	if err != nil {
		f.t.Fatal(err)
	}
	return decodeText(f.t, string(data)).(*Object)
}

func (f *cronFixture) change(edit func(*Object)) {
	model := f.model()
	edit(model)
	temp := filepath.Join(f.root, "model.go.tmp")
	os.WriteFile(temp, []byte(Encode(model)), 0o600)
	if err := os.Rename(temp, filepath.Join(f.root, "model.json")); err != nil {
		f.t.Fatal(err)
	}
}

func (f *cronFixture) actor(id string) ManagementActor {
	f.t.Helper()
	actor, err := CronActor(f.core, &id)
	if err != nil {
		f.t.Fatal(err)
	}
	return actor
}

func (f *cronFixture) add(actor ManagementActor, owner string) (CronApplied, *SquadError) {
	schedule, err := ParseCronSchedule(jobcalendar.Every("30m", nil), "UTC", 0)
	if err != nil {
		f.t.Fatal(err)
	}
	return ApplyCron(f.core, actor, CronChange{Add: true, Squad: "product", RoomID: cronRoomID, OwnerID: owner, Message: "literal {time}\n!\x00 message", Schedule: schedule}, 0)
}

func (f *cronFixture) mutate(actor ManagementActor, job CronJob, mutation CronMutation) (CronApplied, *SquadError) {
	return ApplyCron(f.core, actor, CronChange{Key: jobKeyOf(&job), ExpectedRevision: job.Revision, Mutation: mutation}, 100)
}

// currentJobs are the stored squad timers, read behind the service's back.
func (f *cronFixture) currentJobs() []CronJob {
	jobs, _ := f.model().Get("jobs").(*Object)
	var out []CronJob
	if jobs == nil {
		return out
	}
	for _, key := range jobs.Keys() {
		job := jobs.Get(key)
		if Path(job, "legacy") == nil {
			continue
		}
		definition := Path(job, "definition")
		owner, pause := Path(definition, "ownerIdentityId"), Path(job, "manualPause")
		state := "paused"
		switch {
		case owner == nil:
			state = "no owner"
		case pause == nil:
			state = "on"
		}
		number, _ := U64(Path(job, "legacy", "cronId"))
		decoded, err := CronJobFromDocument(Obj("id", "c"+formatUint(number), "roomId", Path(job, "legacy", "roomId"), "ownerId", owner,
			"message", Path(definition, "message"), "schedule", Path(definition, "schedule"), "revision", Path(job, "revision"), "pause", pause, "state", state))
		if err != nil {
			f.t.Fatal(err)
		}
		out = append(out, decoded)
	}
	return out
}

func (f *cronFixture) must(applied CronApplied, err *SquadError) CronJob {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
	return applied.Job.Job
}

func TestCronPriorityThroughCanonicalEdits(t *testing.T) {
	t.Parallel()
	f := newCronFixture(t)
	run := func(args ...string) *Object {
		t.Helper()
		m, parseErr := cronGrammar().Parse(args)
		if parseErr != nil {
			t.Fatal(parseErr)
		}
		result, err := runCronCommand(f.core, m)
		if err != nil {
			t.Fatalf("%v: %+v", args, err)
		}
		return result.Document.Get("job").(*Object)
	}
	check := func(job *Object, priority string, ms uint64) {
		t.Helper()
		wait, ok := U64(job.Get("lowMaxWaitMs"))
		if job.Get("priority") != priority || ok != (ms != 0) || wait != ms {
			t.Fatalf("want %s %d, got %s", priority, ms, Encode(job))
		}
	}
	check(run("add", "product", "worker", "--every", "30m", "--priority", "low", "--max-wait", "1m30s", "Review"), "low", 90000)
	check(run("edit", "product", "c1", "--message", "Revised"), "low", 90000)
	check(run("edit", "product", "c1", "--max-wait", "30s"), "low", 30000)
	check(run("show", "product", "c1"), "low", 30000)
	check(run("edit", "product", "c1", "--priority", "urgent"), "urgent", 0)
	check(run("edit", "product", "c1", "--priority", "low"), "low", 0)
	check(run("add", "product", "worker", "--every", "1h", "Other"), "normal", 0)
}

func TestCronPriorityRejectsInvalidCombinations(t *testing.T) {
	for _, args := range [][]string{
		{"--priority", "later"}, {"--max-wait", "1m"}, {"--priority", "urgent", "--max-wait", "1m"},
		{"--priority", "low", "--max-wait", "29s"}, {"--priority", "low", "--max-wait", "1h1s"},
		{"--priority", "low", "--max-wait", "invalid"},
	} {
		m, err := cronGrammar().Parse(append([]string{"edit", "product", "c1"}, args...))
		if err != nil {
			t.Fatal(err)
		}
		if _, failure := cronPriorityFlags(m.Sub, CronPriority{}); failure == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}

func TestCronMemberRecordedUserRequiresHumanVerdict(t *testing.T) {
	f := newCronFixture(t)
	t.Parallel()
	for _, missing := range []bool{false, true} {
		for _, kind := range []any{nil, "unknown", "agent", "human"} {
			f.change(func(m *Object) { m.Set("callerKind", kind).Set("missingPane", missing) })
			for _, rules := range []managementRules{cronRules, digestRules} {
				actor, err := managementActor(f.core, nil, rules)
				if kind == "human" {
					if err != nil || actor.ID != cronUser {
						t.Fatalf("human missing=%v: %+v %v", missing, actor, err)
					}
				} else if err == nil || err.Code != "SQUAD_SENDER_UNKNOWN" || actor.ID != "" {
					t.Fatalf("kind=%v missing=%v: %+v %v", kind, missing, actor, err)
				}
			}
		}
	}
}

func TestCronMemberManagesOnlyOwnJobsAndNotifiesLead(t *testing.T) {
	f := newCronFixture(t)
	t.Parallel()
	f.change(func(m *Object) { m.Set("caller", cronWorker) })
	worker, err := CronActor(f.core, nil)
	if err != nil || worker.ID != cronWorker {
		t.Fatal(worker, err)
	}
	job := f.must(f.add(worker, cronWorker))
	if job.OwnerID == nil || *job.OwnerID != worker.ID {
		t.Fatal(job)
	}
	job = f.must(f.mutate(worker, job, CronMutation{Kind: CronEdit, Message: ptr("mine")}))
	if job.Message != "mine" {
		t.Fatal(job)
	}
	job = f.must(f.mutate(worker, job, CronMutation{Kind: CronPauseJob}))
	if job.Pause == nil || job.Pause.By != cronWorker {
		t.Fatal(job)
	}
	job = f.must(f.mutate(worker, job, CronMutation{Kind: CronResume}))
	if job.Pause != nil {
		t.Fatal(job)
	}
	if removed, err := f.mutate(worker, job, CronMutation{Kind: CronRemove}); err != nil || !removed.Changed || len(f.currentJobs()) != 0 {
		t.Fatal(removed, err)
	}
	notices, _ := Arr(f.model().Get("notices"))
	if len(notices) != 5 {
		t.Fatal(Encode(notices))
	}
	for _, notice := range notices {
		if Encode(Path(notice, "input", "recipientIds")) != `["`+cronLead+`"]` || !strings.Contains(Encode(Path(notice, "input", "message")), "worker") {
			t.Fatal(Encode(notice))
		}
	}
	theirs := f.must(f.add(f.actor(cronLead), cronLead))
	own := f.must(f.add(worker, cronWorker))
	before := Encode(f.model().Get("jobs"))
	denied := func(_ CronApplied, err *SquadError) {
		t.Helper()
		if err == nil || err.Code != cronRules.denied || !strings.Contains(err.Message, "Sol") {
			t.Fatal(err)
		}
	}
	denied(f.add(worker, cronLead))
	denied(f.mutate(worker, theirs, CronMutation{Kind: CronEdit, Message: ptr("theirs")}))
	denied(f.mutate(worker, theirs, CronMutation{Kind: CronPauseJob}))
	denied(f.mutate(worker, theirs, CronMutation{Kind: CronResume}))
	denied(f.mutate(worker, theirs, CronMutation{Kind: CronRemove}))
	denied(f.mutate(worker, theirs, CronMutation{Kind: CronReassign, OwnerID: cronWorker}))
	denied(f.mutate(worker, own, CronMutation{Kind: CronReassign, OwnerID: cronLead}))
	if _, _, _, err := RunCronManual(f.core, jobKeyOf(&own), worker, own.Revision, "manual"); err == nil || err.Code != cronRules.denied {
		t.Fatal(err)
	}
	// Outside the squad, even a job it still owns stays with the user or lead.
	f.change(func(m *Object) { m.Set("rosterWithout", []any{cronWorker}) })
	outside := func(_ CronApplied, err *SquadError) {
		t.Helper()
		if err == nil || err.Code != cronRules.denied || err.Message != "worker is not in product. The recorded user or the lead Sol can change its jobs." {
			t.Fatal(err)
		}
	}
	outside(f.add(worker, cronLead))
	outside(f.mutate(worker, own, CronMutation{Kind: CronEdit, Message: ptr("outside")}))
	outside(f.mutate(worker, own, CronMutation{Kind: CronRemove}))
	if after := Encode(f.model().Get("jobs")); after != before {
		t.Fatal("refused job changes reached storage", after)
	}
}

func TestCronManagersStillManageMemberJobsWithoutALeadNotice(t *testing.T) {
	f := newCronFixture(t)
	t.Parallel()
	for _, id := range []string{cronUser, cronLead} {
		manager := f.actor(id)
		job := f.must(f.add(manager, cronWorker))
		job = f.must(f.mutate(manager, job, CronMutation{Kind: CronEdit, Message: ptr("edited")}))
		job = f.must(f.mutate(manager, job, CronMutation{Kind: CronPauseJob}))
		job = f.must(f.mutate(manager, job, CronMutation{Kind: CronResume}))
		job = f.must(f.mutate(manager, job, CronMutation{Kind: CronReassign, OwnerID: cronLead}))
		if job.OwnerID == nil || *job.OwnerID != cronLead {
			t.Fatal(job)
		}
		if removed, err := f.mutate(manager, job, CronMutation{Kind: CronRemove}); err != nil || !removed.Changed {
			t.Fatal(removed, err)
		}
	}
	if len(f.currentJobs()) != 0 {
		t.Fatal(f.currentJobs())
	}
	// Only the owners hear about a manager's change; the lead's own changes
	// are never announced back to it.
	notices, _ := Arr(f.model().Get("notices"))
	var toWorker, toLead int
	for _, notice := range notices {
		switch Encode(Path(notice, "input", "recipientIds")) {
		case `["` + cronWorker + `"]`:
			toWorker++
		case `["` + cronLead + `"]`:
			toLead++
		default:
			t.Fatal(Encode(notice))
		}
	}
	// Per manager the worker hears add, edit, pause, resume and reassign (5);
	// only the user's reassign and remove reach the lead as the new owner.
	if toWorker != 10 || toLead != 2 {
		t.Fatal(toWorker, toLead, Encode(notices))
	}
}

func TestMissingSquadOwnerIsListedPausedAndReaddingItDoesNotResume(t *testing.T) {
	f := newCronFixture(t)
	f.core = fixtureSession(t, f.core)
	t.Parallel()
	user := f.actor(cronUser)
	job := f.must(f.add(user, cronWorker))
	f.change(func(m *Object) { m.Set("rosterWithout", []any{cronWorker}) })
	product := "product"
	listed, _, err := ListCronJobs(f.core, &product, 100)
	if err != nil || len(listed) != 1 {
		t.Fatal(listed, err)
	}
	missing := listed[0]
	if !missing.OwnerMissing || missing.StateLabel() != "paused · owner missing" || *missing.Job.OwnerID != cronWorker ||
		missing.Job.Pause.AtMS != 100 || len(missing.NextMS) != 0 || missing.Job.Revision != job.Revision+1 || missing.Document().Get("ownerMissing") != true {
		t.Fatal(Encode(missing.Document()))
	}
	f.change(func(m *Object) { m.Set("rosterWithout", []any{}) })
	restored, err := ShowCronJob(f.core, jobKeyOf(&job), 200)
	if err != nil || restored.OwnerMissing || *restored.Job.Pause != *missing.Job.Pause || restored.Job.Revision != missing.Job.Revision {
		t.Fatal(restored, err)
	}
	if f.currentJobs()[0].State() != "paused" {
		t.Fatal("not paused")
	}
	if resumed := f.must(f.mutate(user, restored.Job, CronMutation{Kind: CronResume})); resumed.Pause != nil {
		t.Fatal(resumed)
	}
}

func TestManualAdmissionAndExplicitResumePersistMissingOwnerPauseBeforeRefusing(t *testing.T) {
	for _, resume := range []bool{false, true} {
		f := newCronFixture(t)
		f.core = fixtureSession(t, f.core)
		user := f.actor(cronUser)
		job := f.must(f.add(user, cronWorker))
		f.change(func(m *Object) { m.Set("rosterWithout", []any{cronWorker}) })
		var err *SquadError
		if resume {
			_, err = f.mutate(user, job, CronMutation{Kind: CronResume})
		} else {
			_, _, err = admittedJob(f.core, jobKeyOf(&job), job.Revision, &user)
		}
		if err == nil || err.Code != "SQUAD_NOT_A_MEMBER" {
			t.Fatal(resume, err)
		}
		paused := f.currentJobs()[0]
		if paused.Pause == nil || paused.Revision != job.Revision+1 {
			t.Fatal(paused)
		}
		reassigned := f.must(f.mutate(user, paused, CronMutation{Kind: CronReassign, OwnerID: cronLead}))
		if *reassigned.Pause != *paused.Pause || *reassigned.OwnerID != cronLead {
			t.Fatal(reassigned)
		}
	}
}

func TestDirectReassignmentOfAMissingOwnerKeepsAPauseUntilExplicitResume(t *testing.T) {
	f := newCronFixture(t)
	f.core = fixtureSession(t, f.core)
	t.Parallel()
	user := f.actor(cronUser)
	job := f.must(f.add(user, cronWorker))
	f.change(func(m *Object) { m.Set("rosterWithout", []any{cronWorker}) })
	reassigned := f.must(f.mutate(user, job, CronMutation{Kind: CronReassign, OwnerID: cronLead}))
	if reassigned.Pause == nil || reassigned.Revision <= job.Revision {
		t.Fatal(reassigned)
	}
	if resumed := f.must(f.mutate(user, reassigned, CronMutation{Kind: CronResume})); resumed.Pause != nil {
		t.Fatal(resumed)
	}
}

func TestCronNoticesTargetOwnersSuppressActorAndNeverUndoACommittedChange(t *testing.T) {
	f := newCronFixture(t)
	f.core = fixtureSession(t, f.core)
	t.Parallel()
	user, lead := f.actor(cronUser), f.actor(cronLead)
	job := f.must(f.add(user, cronWorker))
	paused := f.must(f.mutate(user, job, CronMutation{Kind: CronPauseJob}))
	resumed := f.must(f.mutate(user, paused, CronMutation{Kind: CronResume}))
	reassigned := f.must(f.mutate(user, resumed, CronMutation{Kind: CronReassign, OwnerID: cronLead}))
	notices, _ := Arr(f.model().Get("notices"))
	if len(notices) != 5 || Encode(Path(notices[3], "input", "recipientIds")) != `["`+cronWorker+`"]` || Encode(Path(notices[4], "input", "recipientIds")) != `["`+cronLead+`"]` {
		t.Fatal(Encode(notices))
	}
	if message, _ := Str(Path(notices[4], "input", "message")); !strings.Contains(message, `literal {time}\n!\u{0} message`) {
		t.Fatal(message)
	}
	for _, notice := range notices {
		message, _ := Str(Path(notice, "input", "message"))
		if Path(notice, "input", "kind") != "announcement" || !strings.HasPrefix(message, "▚ ⏱") || strings.Contains(message, "\n") {
			t.Fatal(Encode(notice))
		}
	}
	pausedByLead := f.must(f.mutate(lead, reassigned, CronMutation{Kind: CronPauseJob}))
	if notices, _ := Arr(f.model().Get("notices")); len(notices) != 5 {
		t.Fatal("the actor was notified")
	}
	if again, err := f.mutate(lead, pausedByLead, CronMutation{Kind: CronPauseJob}); err != nil || again.Changed {
		t.Fatal(again, err)
	}
	f.change(func(m *Object) { m.Set("noticeFailure", true) })
	applied, err := f.mutate(user, pausedByLead, CronMutation{Kind: CronResume})
	if err != nil || applied.Job.Job.State() != "on" || len(applied.Warnings) == 0 || applied.Warnings[0].Code != "DISPATCH_FAILURE" {
		t.Fatal(applied, err)
	}
	if current := f.currentJobs()[0]; Encode(current.Document()) != Encode(applied.Job.Job.Document()) {
		t.Fatal(Encode(current.Document()))
	}
}

func TestScheduleTextRoundTripsThroughTheEditorGrammar(t *testing.T) {
	const now = 1_700_000_000_000
	for _, text := range []string{"every 30m", "every 3h from 09:00", "daily 23:00", "weekdays 09:00", "mon,thu 10:00", "cron 0 */3 * * *"} {
		parsed, err := ParseScheduleText(text, "Asia/Tokyo", now)
		if err != nil || ScheduleText(parsed) != text {
			t.Fatal(text, err)
		}
	}
	bare, _ := ParseScheduleText(" 0  */3 * * * ", "Asia/Tokyo", now)
	shown, _ := ParseScheduleText("cron 0 */3 * * *", "Asia/Tokyo", now)
	if !bare.Equal(shown) {
		t.Fatal("bare cron differs")
	}
	for _, text := range []string{"", "soon", "every", "every 0m", "daily", "daily 25:00", "0 0 *"} {
		if _, err := ParseScheduleText(text, "Asia/Tokyo", now); err == nil || err.Code != "SQUAD_CRON_SCHEDULE_INVALID" {
			t.Fatalf("%q: %v", text, err)
		}
	}
}

func TestLegacyAndCurrentRetirementHooksFollowRoomAfterRenameOnlyOnce(t *testing.T) {
	f := newCronFixture(t)
	f.core = fixtureSession(t, f.core)
	t.Parallel()
	original := f.must(f.add(f.actor(cronUser), cronWorker))
	f.change(func(m *Object) {
		m.Set("roomName", "squad-renamed")
		hooks, _ := Arr(m.Get("hooks"))
		m.Set("hooks", append(hooks, Obj("consumer", "squad-cron", "identityId", cronWorker, "reference", cronRoomID+":product:"+original.ID())))
		m.Set("retired", []any{cronWorker})
	})
	if _, err := DrainRetired(f.core); err != nil {
		t.Fatal(err)
	}
	job := f.currentJobs()[0]
	if job.OwnerID != nil || job.Revision != original.Revision+1 {
		t.Fatal(Encode(job.Document()))
	}
	if hooks, _ := Arr(f.model().Get("hooks")); len(hooks) != 0 {
		t.Fatal(Encode(hooks))
	}
}

func TestFailedHookRegistrationRollsBackAndNonMembersCannotOwnJobs(t *testing.T) {
	f := newCronFixture(t)
	f.core = fixtureSession(t, f.core)
	t.Parallel()
	user := f.actor(cronUser)
	f.change(func(m *Object) { m.Set("hookFailure", true) })
	if _, err := f.add(user, cronWorker); err == nil || err.Code != "HOOK_FAILURE" || len(f.currentJobs()) != 0 {
		t.Fatal(err)
	}
	f.change(func(m *Object) { m.Set("hookFailure", false) })
	job := f.must(f.add(user, cronWorker))
	if job.ID() != "c1" {
		t.Fatal(job.ID())
	}
	f.change(func(m *Object) { m.Set("rosterWithout", []any{cronWorker}) })
	if _, _, err := admittedJob(f.core, jobKeyOf(&job), job.Revision, &user); err == nil || err.Code != "SQUAD_NOT_A_MEMBER" {
		t.Fatal(err)
	}
	paused := f.currentJobs()[0]
	if paused.Revision != job.Revision+1 || paused.Pause == nil {
		t.Fatal(paused)
	}
	blank := " \n"
	if _, err := f.mutate(user, paused, CronMutation{Kind: CronEdit, Message: &blank}); err == nil || err.Code != "SQUAD_CRON_MESSAGE_INVALID" {
		t.Fatal(err)
	}
	if owner := f.currentJobs()[0].OwnerID; owner == nil || *owner != cronWorker {
		t.Fatal(owner)
	}
}

func TestChangeAnnouncementsDeclareAutomationAndOnlyThatRefusalIsRetried(t *testing.T) {
	f := newCronFixture(t)
	f.core = fixtureSession(t, f.core)
	t.Parallel()
	dispatches := func() int {
		calls, _ := Arr(f.model().Get("calls"))
		count := 0
		for _, call := range calls {
			if Path(call, "request", "operation") == "dispatch.create" {
				count++
			}
		}
		return count
	}
	user := f.actor(cronUser)
	job := f.must(f.add(user, cronWorker))
	notices, _ := Arr(f.model().Get("notices"))
	if len(notices) != 1 || Path(notices[0], "input", "origin") != "automation" {
		t.Fatal(Encode(notices))
	}
	f.change(func(m *Object) { m.Set("rejectOrigin", true) })
	paused, err := f.mutate(user, job, CronMutation{Kind: CronPauseJob})
	if err != nil || len(paused.Warnings) != 0 {
		t.Fatal(paused, err)
	}
	notices, _ = Arr(f.model().Get("notices"))
	if len(notices) != 2 || Path(notices[1], "input").(*Object).Has("origin") {
		t.Fatal(Encode(notices))
	}
	f.change(func(m *Object) { m.Set("rejectOrigin", false).Set("noticeFailure", true) })
	before := dispatches()
	resumed, err := f.mutate(user, paused.Job.Job, CronMutation{Kind: CronResume})
	if err != nil || len(resumed.Warnings) == 0 || resumed.Warnings[0].Code != "DISPATCH_FAILURE" || dispatches() != before+1 {
		t.Fatal(resumed, err, dispatches(), before)
	}
}

// A Core from before the job rule knows neither the envelope identity nor the
// hold: changes are refused, nothing is written another way, and lists stay up.
func TestCronRefusesAnOlderCoreThatCannotCheck(t *testing.T) {
	f := newCronFixture(t)
	t.Parallel()
	user := f.actor(cronUser)
	job := f.must(f.add(user, cronWorker))
	f.change(func(m *Object) { m.Set("oldCore", true) })
	before := Encode(f.model().Get("jobs"))
	tooOld := func(err *SquadError) {
		t.Helper()
		if err == nil || err.Code != "SQUAD_CORE_TOO_OLD" || !strings.Contains(err.Message, "tmt upgrade") {
			t.Fatal(err)
		}
	}
	_, err := f.add(user, cronWorker)
	tooOld(err)
	_, err = f.mutate(user, job, CronMutation{Kind: CronEdit, Message: ptr("unchecked")})
	tooOld(err)
	f.change(func(m *Object) { m.Set("rosterWithout", []any{cronWorker}) })
	views, _, err := ListCronJobs(f.core, nil, 100)
	if err != nil || len(views) != 1 {
		t.Fatal(views, err)
	}
	tooOld(views[0].Warnings[len(views[0].Warnings)-1])
	_, _, _, err = RunCronManual(f.core, jobKeyOf(&job), user, job.Revision, "manual")
	tooOld(err)
	if after := Encode(f.model().Get("jobs")); after != before {
		t.Fatal("an unchecked job write reached storage", after)
	}
}

func TestCronRefusedSendPausesAndSendsNothing(t *testing.T) {
	f := newCronFixture(t)
	t.Parallel()
	job := f.must(f.add(f.actor(cronUser), cronWorker))
	// The owner is gone, so an admitted send would pause the job.
	f.change(func(m *Object) { m.Set("rosterWithout", []any{cronWorker}) })
	before := Encode(f.model().Get("jobs"))
	_, _, _, err := RunCronManual(f.core, jobKeyOf(&job), f.actor(cronWorker), job.Revision, "manual")
	if err == nil || err.Code != cronRules.denied {
		t.Fatal(err)
	}
	if after := Encode(f.model().Get("jobs")); after != before || f.model().Get("dispatches") != nil {
		t.Fatal("a refused send changed or sent something", after)
	}
}

func TestDepartureHoldsTheJobWhenTheCallerIsNotAdmitted(t *testing.T) {
	f := newCronFixture(t)
	t.Parallel()
	f.must(f.add(f.actor(cronUser), cronWorker))
	f.change(func(m *Object) { m.Set("caller", nil); m.Set("callerKind", "agent") })
	paused, _, leaveErr, err := withDeparturePause(f.core, cronRoomID, cronWorker, func() (any, *SquadError) {
		if f.currentJobs()[0].Pause != nil {
			t.Fatal("an unadmitted caller paused a present member's job")
		}
		f.change(func(m *Object) { m.Set("rosterWithout", []any{cronWorker}) })
		return nil, nil
	})
	if err != nil || leaveErr != nil || len(paused) != 1 || f.currentJobs()[0].Pause == nil {
		t.Fatal(paused, leaveErr, err, f.currentJobs())
	}
}

// Both lists show the job under another number, so every change names both.
func TestCronChangesNameTheJobInBothLists(t *testing.T) {
	job := Obj("squad", "one", "id", "c1", "displayId", "j1")
	for action, want := range map[string]string{"add": "Added", "rm": "Removed", "send": "Accepted"} {
		if got := cronText(Obj("action", action, "job", job), clistyle.Terminal{}); got != "✓ "+want+" one c1 (j1 in tmt orch job)\n" {
			t.Errorf("%s: %q", action, got)
		}
	}
}
