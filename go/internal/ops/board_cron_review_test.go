package ops

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestBoardCronReview(t *testing.T) {
	for _, key := range "nEo" {
		t.Run(string(key), func(t *testing.T) {
			a := sceneBoard(t, boardLooks()[0].look)
			jobs := cronViews(t, 1, "product", sceneRoom)
			jobs[0].Job.Revision = 17
			a.cron.replace(&boardCron{jobs: jobs, actor: ManagementActor{sceneMember, "worker"}}, "")
			a.cronScopedAction(key, &jobs[0], sceneRoom, sceneMember)
			d := a.cron.draft
			press := func(k tui.KeyCodeKind) { a.key(plainKey(tui.KeyCode{Kind: k})) }
			if key == 'n' {
				press(tui.KeyDown)
				press(tui.KeyDown)
			}
			if key == 'E' {
				press(tui.KeyDown)
			}
			a.paste("worker")
			press(tui.KeyEnter)
			if d.review == nil || a.cron.writing || len(a.jobs) != 1 {
				t.Fatalf("no preview: %s", d.problem)
			}
			late := a.jobs[0]
			a.jobs = nil
			press(tui.KeyEsc)
			a.Apply(late.Run(nil))
			if d.review != nil || !d.shown || a.cron.writing {
				t.Fatal("stale preview reopened")
			}
			preview := func() {
				press(tui.KeyEnter)
				job := a.jobs[0]
				a.jobs = nil
				a.Apply(job.Run(nil))
				if !d.review.ready {
					t.Fatal(d.review.text)
				}
			}
			preview()
			press(tui.KeyEnter)
			if d.review != nil || a.cron.writing {
				t.Fatal("default did not cancel")
			}
			preview()
			press(tui.KeyRight)
			press(tui.KeyEnter)
			if a.cron.writing {
				t.Fatal("unpainted apply")
			}
			draw := func(w, h uint16) *tui.Buffer {
				b := tui.EmptyBuffer(tui.NewRect(0, 0, w, h))
				a.renderFrame(b)
				return b
			}
			b := draw(110, 38)
			if !bufferContains(b, "next 24h: 48") || !bufferContains(b, "Next:") || key != 'n' && !bufferContains(b, "Viewed revision: 17") {
				t.Fatal(d.review.text)
			}
			draw(14, 6)
			press(tui.KeyEnter)
			if a.cron.writing {
				t.Fatal("clipped apply")
			}
			draw(110, 38)
			press(tui.KeyEnter)
			if !a.cron.writing || len(a.jobs) != 1 || d.shown {
				t.Fatal("review did not submit once")
			}
		})
	}
}

func TestBoardCronPreviewSchedule(t *testing.T) {
	old := cronViews(t, 1, "product", sceneRoom)[0]
	for _, tc := range []struct{ schedule, expected string }{
		{"every 1s", "4096+ (preview capped)"}, {"every 1m", "1440"}, {"every 5m", "288"}, {"invalid", ""},
	} {
		req := cronRequest{schedule: tc.schedule}
		text, problem := req.project(old, 1791124200000)
		if tc.expected == "" {
			if problem == "" || req.change.Mutation.Schedule != nil {
				t.Fatal("invalid edit accepted")
			}
			continue
		}
		if problem != "" || !strings.Contains(text, "next 24h: "+tc.expected) || strings.Count(text, "Next:") != 3 || req.change.Mutation.Schedule == nil {
			t.Fatalf("%s: %s %s", tc.schedule, text, problem)
		}
	}
}
