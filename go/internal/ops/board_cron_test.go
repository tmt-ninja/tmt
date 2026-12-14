package ops

import (
	"fmt"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestBoardCronScopedFormWithoutList(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	jobs := cronViews(t, 1, "product", sceneRoom)
	a.cron.replace(&boardCron{jobs: jobs, actor: ManagementActor{sceneMember, "worker"}}, "")
	a.cronScopedAction('n', nil, sceneRoom, sceneMember)
	if d := a.cron.draft; d == nil || !a.modalOpen() || !d.req.change.Add || d.req.change.RoomID != sceneRoom || d.scopeOwner != sceneMember {
		t.Fatal("lost timer scope")
	}
	a.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	a.cronScopedAction('E', &jobs[0], sceneRoom, sceneMember)
	if d := a.cron.draft; d == nil || !a.modalOpen() || d.req.change.Key != jobKeyOf(&jobs[0].Job) || d.req.change.ExpectedRevision != jobs[0].Job.Revision {
		t.Fatal("lost job or revision")
	}
	a.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	if a.modalOpen() || len(a.jobs) != 0 {
		t.Fatal("cancelling a form submitted work")
	}
}

func TestBoardCronScopeAndKeys(t *testing.T) {
	for _, width := range []uint16{160, 100, 80, 60} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			a := sceneBoard(t, boardLooks()[0].look)
			jobs := cronViews(t, 3, "product", sceneRoom)
			for i := range jobs {
				jobs[i].Job.OwnerID = ptr(sceneMember)
				jobs[i].OwnerName = ptr("worker")
			}
			jobs[1].Job.OwnerID = ptr("other")
			jobs = append(jobs, cronViews(t, 1, "other", "second-room")...)
			read := &boardCron{jobs: jobs, actor: ManagementActor{sceneMember, "worker"}}
			a.cron.replace(read, "")
			draw := func() *tui.Buffer {
				b := tui.EmptyBuffer(tui.NewRect(0, 0, width, 36))
				a.renderFrame(b)
				return b
			}
			key := func(r rune) { a.key(plainKey(tui.CharKey(r))) }
			press := func(k tui.KeyCodeKind) { a.key(plainKey(tui.KeyCode{Kind: k})) }
			check := func(id string) {
				t.Helper()
				b := draw()
				if a.cron.list == nil || len(a.cron.visibleJobs()) != 2 || !bufferContains(b, "›"+id) || bufferContains(b, "›c2") {
					lines, _ := encodeFrame(b)
					t.Fatalf("want visible scoped %s at %d\n%s", id, width, strings.Join(lines, "\n"))
				}
			}
			draw()
			key('c')
			check("c1")
			press(tui.KeyUp)
			check("c1")
			press(tui.KeyDown)
			check("c3")
			key('j')
			check("c3")
			key('k')
			check("c1")
			read.jobs[0], read.jobs[2] = read.jobs[2], read.jobs[0]
			a.cron.reconcileList()
			check("c1")
			key('e')
			if !bufferContains(draw(), "prompt") {
				t.Fatal("missing expanded job")
			}
			key('E')
			if !bufferContains(draw(), "Edit timer") {
				t.Fatal("missing edit form")
			}
			press(tui.KeyDown)
			a.paste("\nupdated")
			press(tui.KeyEsc)
			if a.modalOpen() {
				t.Fatal("Esc left form open")
			}
			key('c')
			press(tui.KeyDown)
			key('E')
			d := a.cron.draft
			if d == nil || !d.shown || !strings.Contains(d.editors[1].String(), "updated") {
				t.Fatal("lost draft")
			}
			draw()
			a.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: 0, Row: 0})
			if a.modalOpen() {
				t.Fatal("outside press left edit open")
			}
			key('c')
			key('d')
			if !bufferContains(draw(), "Delete timer") {
				t.Fatal("missing confirmation")
			}
			press(tui.KeyEnter)
			if a.modalOpen() || a.cron.writing {
				t.Fatal("default action deleted the job")
			}
			key('c')
			draw()
			press(tui.KeyEnter)
			if a.modalOpen() || *a.workspace.Selected != squadTarget(sceneRoom) {
				t.Fatal("wrong squad")
			}
		})
	}
}

func TestBoardCronReadAndRevalidate(t *testing.T) {
	f := newCronFixture(t)
	t.Parallel()
	f.change(func(m *Object) { m.Set("caller", cronWorker) })
	worker := f.actor(cronWorker)
	job := f.must(f.add(worker, cronWorker))
	a := sceneBoard(t, boardLooks()[0].look)
	read := a.cronReadJobs()
	if len(read) != 1 || len(a.cronReadJobs()) > 0 {
		t.Fatal("cron read not coalesced")
	}
	a.Apply(read[0].Run(f.core))
	c := a.cron.cron
	if c == nil || len(c.jobs) != 1 || c.actor != worker || c.clock.kind != clockNone {
		t.Fatal(c, a.cron.failure)
	}
	a.openCronList(true)
	a.cronScopedAction('p', &c.jobs[0], "", "")
	if !a.cron.writing || len(a.jobs) != 1 || f.currentJobs()[0].Pause != nil {
		t.Fatal("input performed a write")
	}
	f.change(func(m *Object) { m.Set("caller", cronLead) })
	a.Apply(a.jobs[0].Run(f.core))
	if a.notice == nil || !a.notice.failed || f.currentJobs()[0].Pause != nil {
		t.Fatal("changed caller admitted")
	}
	f.change(func(m *Object) { m.Set("caller", cronWorker) })
	f.must(f.mutate(worker, job, CronMutation{Kind: CronEdit, Message: ptr("newer")}))
	a.Apply(a.jobs[0].Run(f.core))
	if a.notice == nil || !a.notice.failed || f.currentJobs()[0].Pause != nil {
		t.Fatal("stale revision admitted")
	}
}
