package ops

import "testing"

// The dialog shows how creating the member ended, on every host, so the
// progress line below it must not stay.
func TestCreatingAMemberTakesItsProgressLineAway(t *testing.T) {
	const progress = "Preparing or creating member…"
	for _, host := range []string{"tmux", "herdr", "rex", builtInHost} {
		for _, test := range []struct {
			name, message string
			err           *SquadError
			stage         memberStage
		}{
			{"created", "Created fresh in product.\nIt started as temporary.", nil, memberStageResult},
			{"failed", "", launchUnavailable("nothing launched"), memberStageForm},
		} {
			app := sceneBoard(t, boardLooks()[0].look)
			form := &newMemberForm{shown: true, stage: memberStageLaunching}
			app.newMember = form
			app.submit(progress, func(*Core) func(*boardApp) {
				return func(a *boardApp) {
					a.finishLaunch(form, &memberReview{host: host}, launchResult{id: sceneMember, room: ptr(sceneRoom), message: test.message}, test.err)
				}
			})
			jobs := app.TakeJobs()
			if app.notice == nil || app.notice.text != progress {
				t.Fatalf("%s %s: no progress while the job runs: %+v", host, test.name, app.notice)
			}
			for _, job := range jobs {
				app.Apply(job.Run(nil))
			}
			if form.stage != test.stage || app.notice != nil {
				t.Fatalf("%s %s: stage %v, bottom line %+v", host, test.name, form.stage, app.notice)
			}
		}
	}
}

func TestAJobTakesOnlyItsOwnProgressAway(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	quiet := func(*Core) func(*boardApp) { return nil }
	app.submit("First…", quiet)
	app.submit("Second…", quiet)
	jobs := app.TakeJobs()
	app.Apply(jobs[0].Run(nil))
	if app.notice == nil || app.notice.text != "Second…" {
		t.Fatalf("the first job took the second's line: %+v", app.notice)
	}
	app.say("Copied.")
	app.Apply(jobs[1].Run(nil))
	if app.notice == nil || app.notice.text != "Copied." {
		t.Fatalf("a finished job took another message: %+v", app.notice)
	}
}
