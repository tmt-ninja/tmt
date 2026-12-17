package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestRunCopyFlash(t *testing.T) {
	app := commandReaderCase(t, boardLooks()[0].look, "Try this:\n\n```sh\necho test\n```\n\n```sh\necho test\n```")
	app.clipboard = []string{"/bin/sh", "-c", "cat >/dev/null"}
	draw := func() *tui.Buffer {
		buffer := tui.EmptyBuffer(tui.NewRect(0, 0, 160, 40))
		app.renderFrame(buffer)
		return buffer
	}
	button := func(kind linkKind, n int) linkHit {
		for _, hit := range app.links.hits {
			if hit.target.kind == kind {
				if n == 0 {
					return hit
				}
				n--
			}
		}
		t.Fatalf("missing %d", kind)
		return linkHit{}
	}
	draw()
	run, copyHit, other := button(linkFenceRun, 0), button(linkFenceCopy, 0), button(linkFenceCopy, 1)
	if run.area.Width != 9 || copyHit.area.Width != 10 || copyHit.area.X-run.area.Right() != 1 {
		t.Fatalf("padding: %v %v", run.area, copyHit.area)
	}
	point := func(k tui.MouseEventKind) {
		app.mouse(tui.MouseEvent{Kind: k, Button: tui.MouseLeft, Column: copyHit.area.X, Row: copyHit.area.Y})
	}
	point(tui.MouseDown)
	if !draw().At(copyHit.area.X, copyHit.area.Y).Modifier.Contains(tui.ModifierReversed) {
		t.Fatal("missing press")
	}
	point(tui.MouseUp)
	if app.links.copiedUntil != 0 {
		t.Fatal("premature success")
	}
	app.jobs[len(app.jobs)-1].work(nil)(app)
	buf := draw()
	check := func(b *tui.Buffer, hit linkHit, want string) {
		t.Helper()
		if text := snapshotSurface(b, "button", hit.area).text; strings.TrimSpace(text) != want {
			t.Fatalf("button %q, want %q", text, want)
		}
	}
	check(buf, copyHit, "✓ Copied")
	check(buf, other, "⎘ Copy")
	if buf.At(copyHit.area.X+1, copyHit.area.Y).Fg != app.look.role(clistyle.RoleWorking).Fg || app.clock.deadline > app.links.copiedUntil {
		t.Fatal("missing green check or expiry")
	}
	app.nowMS = app.links.copiedUntil
	check(draw(), copyHit, "⎘ Copy")
	app.clipboard = []string{"/bin/sh", "-c", "exit 1"}
	point(tui.MouseDown)
	point(tui.MouseUp)
	app.jobs[len(app.jobs)-1].work(nil)(app)
	check(draw(), copyHit, "⎘ Copy")
	if app.notice == nil || !app.notice.failed {
		t.Fatal("clipboard failure missing")
	}
}

func TestRunCompactOutput(t *testing.T) {
	for _, width := range []int{44, 78} {
		for _, fail := range []bool{false, true} {
			p := convPaint{look: boardLooks()[0].look, width: width}
			mark := clistyle.MarkDone
			card := talkRunCard{id: 1, mark: &mark, status: "exited 0 · 0s", command: "echo test", output: []string{"test"}, delivery: "Only you", actions: []talkRunAction{runOutput, runCopyOutput, runSend, runAgain, runEdit, runKeep}}
			if fail {
				mark = clistyle.MarkFailed
				card.status = "exited 1 · 0s"
				card.command = "echo wrong >&2"
				card.output = []string{"stderr · Something went wrong"}
			}
			(&convSession{}).timelineRun(&p, card)
			if len(p.lines) > 4 {
				t.Fatal("short output wasted rows")
			}
			for _, line := range p.lines {
				t.Log(lineText(line))
				if line.Width() > width {
					t.Fatal("overflow")
				}
			}
			if !strings.Contains(lineText(p.lines[1]), card.output[0]) {
				t.Fatal("missing output")
			}
		}
	}
}

func TestRunDialogPreview(t *testing.T) {
	for _, size := range [][2]uint16{{160, 40}, {80, 24}, {50, 20}} {
		for _, scene := range []string{"run-command", "run-command-running", "run-command-result"} {
			app := runCommandCase(t, scene, boardLooks()[0].look)
			buf := tui.EmptyBuffer(tui.NewRect(0, 0, size[0], size[1]))
			app.renderFrame(buf)
			s := &app.standalone
			visible := snapshotSurface(buf, "dialog", s.hits.Outer).text
			t.Logf("%v %s\n%s", size, scene, visible)
			if !strings.Contains(visible, "make test") {
				t.Fatal("command missing")
			}
			if !s.outputPage() {
				continue
			}
			if !strings.Contains(visible, "Copy output") {
				t.Fatal("copy action missing")
			}
			before := len(app.jobs)
			app.key(plainKey(tui.CharKey('c')))
			last := s.hits.Buttons[len(s.hits.Buttons)-1]
			if last == nil {
				t.Fatal("no copy target")
			}
			app.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: last.X, Row: last.Y})
			if len(app.jobs) != before+2 || !s.shown {
				t.Fatal("copy should enqueue one job per activation and stay open")
			}
			if s.finished() {
				s.page.result.Set("stdout", "  one\n"+strings.Repeat("二", 120))
				s.page.result.Set("stderr", "oops\n")
				if s.copyOutput() != "  one\n"+strings.Repeat("二", 120)+"\noops\n" {
					t.Fatal("copy must ignore viewport wraps and labels")
				}
			}
		}
	}
}

func TestRunClipboardAndHistory(t *testing.T) {
	app := runCommandCase(t, "run-command-result", boardLooks()[0].look)
	drawSized(app, 80, 24)
	out := filepath.Join(t.TempDir(), "clip")
	app.clipboard = []string{"/bin/sh", "-c", `cat > "$1"`, "copy", out}
	app.key(plainKey(tui.CharKey('c')))
	job := app.jobs[len(app.jobs)-1]
	job.work(nil)(app)
	data, err := os.ReadFile(out)
	if err != nil || string(data) != app.standalone.page.result.Get("stdout") || app.standalone.page.copiedUntil <= app.nowMS {
		t.Fatalf("clipboard: %q, %v", data, err)
	}
	pressKey(app, tui.KeyEsc, 0)
	app.key(plainKey(tui.CharKey('!')))
	resolveRunTarget(t, app)
	app.paste("echo draft")
	pressKey(app, tui.KeyUp, 0)
	if app.standalone.page.form.command.String() != "make test" {
		t.Fatal("history missing")
	}
	pressKey(app, tui.KeyDown, 0)
	if app.standalone.page.form.command.String() != "echo draft" {
		t.Fatal("draft not restored")
	}
}

func TestRunFromChatControls(t *testing.T) {
	for _, kind := range []linkKind{linkFenceRun, linkCommand, linkFenceCopy} {
		app := commandReaderCase(t, boardLooks()[0].look, "Try this:\n\n```sh\npwd\n```")
		drawSized(app, 120, 36)
		var hit linkHit
		for _, h := range app.links.hits {
			if h.target.kind == kind {
				hit = h
				break
			}
		}
		if hit.area.Width < 3 {
			t.Fatalf("missing hit %v", kind)
		}
		mouse := func(k tui.MouseEventKind, x uint16) {
			app.mouse(tui.MouseEvent{Kind: k, Button: tui.MouseLeft, Column: x, Row: hit.area.Y})
		}
		mouse(tui.MouseMoved, hit.area.X)
		buf := tui.EmptyBuffer(tui.NewRect(0, 0, 120, 36))
		app.renderFrame(buf)
		if !buf.At(hit.area.X, hit.area.Y).Modifier.Contains(tui.ModifierUnderlined) {
			t.Fatalf("hover missing for %v", kind)
		}
		before := len(app.jobs)
		mouse(tui.MouseDown, hit.area.X)
		drawSized(app, 120, 36)
		x := hit.area.X
		if kind != linkCommand {
			x = hit.area.Right() - 1
			mouse(tui.MouseDrag, x)
		}
		mouse(tui.MouseUp, x)
		if kind == linkFenceCopy {
			if len(app.jobs) != before+1 || app.standalone.page != nil {
				t.Fatal("copy should only queue the clipboard job")
			}
			continue
		}
		if kind == linkCommand {
			if app.menu == nil {
				t.Fatal("command menu did not open")
			}
			drawSized(app, 120, 36)
			menu := app.menu
			var row tui.Rect
			for _, item := range menu.surface.state.frame.List.Geometry {
				if item.ID == menuRowID(menu.selected) {
					row = item.Visible
				}
			}
			if row.IsEmpty() {
				t.Fatal("Run in chat missing from menu")
			}
			app.mouse(tui.MouseEvent{Kind: tui.MouseMoved, Column: row.X, Row: row.Y})
			if menu.hovered != row || app.standalone.page != nil {
				t.Fatal("hover should only highlight")
			}
			app.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: row.X, Row: row.Y})
		}
		if !app.standalone.editing() || app.standalone.shown {
			t.Fatalf("control %v did not start inline resolution: %+v", kind, app.notice)
		}
		resolveRunTarget(t, app)
		id := lastSessionRun(t, app)
		if app.standalone.shown || app.standalone.recipient.visibility != runPrivate || app.standalone.request.Get("command") != "pwd" {
			t.Fatal("unexpected command or sharing")
		}
		app.standaloneFinished(id, runSceneResult(), nil)
		if len(app.jobs) != 0 || app.conversation.activeTalkRun == nil {
			t.Fatal("expected local card without sending")
		}
		drawSized(app, 120, 36)
		if card := app.talkRunForAction(id, runCopyOutput); card == nil || card.captured != runSceneResult().Get("stdout") {
			t.Fatal("card copy lost output")
		}
	}
}

func TestRunClippedScriptAndChangedMember(t *testing.T) {
	app := commandReaderCase(t, boardLooks()[0].look, "Try this:\n\n```sh\npwd\necho ok\n```")
	drawSized(app, 120, 36)
	for _, hit := range app.links.hits {
		if hit.target.kind != linkFenceRun {
			continue
		}
		if hit.target.fence.rows != 2 {
			t.Fatalf("script extent: %d", hit.target.fence.rows)
		}
		hit.clipped = true
		app.openMemberLink(hit)
		if app.standalone.fence == nil || app.standalone.shown || len(app.standalone.session) != 0 {
			t.Fatal("review missing")
		}
		app.talkRunAction(app.standalone.fence.id, runConfirm)
		pool := poolTarget()
		app.workspace.Selected = &pool
		resolveRunTarget(t, app)
		if len(app.standalone.session) != 0 {
			t.Fatal("changed target executed a command")
		}
		return
	}
	t.Fatal("missing script")
}

func TestARunResultMessageKeepsTheNewestLinesThatFitInAFence(t *testing.T) {
	result := Obj("exitCode", Num(0), "startedMs", Num(0), "endedMs", Num(2_000), "stdout", "one\n```two\nthree\n", "stderr", "")
	text, ok := runResultMessage("make test", result, 1_000)
	if !ok || text != "! make test\n✓ exited 0 · 2s\n\n~~~\none\n```two\nthree\n~~~" {
		t.Fatalf("%v %q", ok, text)
	}
	result.Set("stdout", strings.Repeat("output line\n", 20))
	full, _ := runResultMessage("make test", result, 1_000)
	short, ok := runResultMessage("make test", result, len(full)-1)
	if !ok || !strings.Contains(short, "(3 earlier lines omitted)") || strings.Count(short, "output line") != 17 {
		t.Fatalf("%v %q", ok, short)
	}
	if _, ok := runResultMessage("make test", result, 10); ok {
		t.Fatal("nothing fits")
	}
}

func TestRunResultHintsShortenToTheRoomLeft(t *testing.T) {
	if got := runResultHints(false, 20); got != "Esc close" {
		t.Fatal(got)
	}
	if got := runResultHints(false, 8); got != "" {
		t.Fatal(got)
	}
	if got := runResultHints(true, 20); got != "s send · Esc close" {
		t.Fatal(got)
	}
	if got := runResultHints(true, 3); got != "" {
		t.Fatal(got)
	}
}

func TestLiveOutputJoinsPartialLinesOfOneStream(t *testing.T) {
	s := standaloneState{runID: 1, page: &runPage{kind: runPageRunning}}
	s.progress(1, "a", false, false)
	s.progress(1, "b\nc", false, false)
	s.progress(1, "d\n", true, false)
	s.progress(2, "ignored\n", false, false)
	if len(s.live) != 3 || s.live[0].text != "ab" || s.live[1].text != "c" || s.live[2].text != "d" || !s.live[2].stderr {
		t.Fatalf("%+v", s.live)
	}
}

// A public Talk run that finishes while another job is in flight sends its
// result once that job applies, instead of staying "Sending result…".
func TestPublicTalkRunResultSendsAfterBusyJob(t *testing.T) {
	app := talkRunCase(t, "talk-run-running", boardLooks()[0].look, 120)
	run := app.conversation.activeTalkRun.id
	busy := app.track([]LaneJob{{work: func(*Core) func(*boardApp) { return nil }}})
	app.jobs = nil
	finished := runSceneResult()
	finished.Set("command", "pwd")
	app.standaloneFinished(run, finished, nil)
	if len(app.jobs) != 0 || app.standalone.resultSend != resultQueued {
		t.Fatalf("a busy board queues the send: %d jobs, state %v", len(app.jobs), app.standalone.resultSend)
	}
	busy[0].work(nil)(app)
	if len(app.jobs) != 1 || app.standalone.resultSend != resultSending {
		t.Fatalf("the queued result did not send once idle: %d jobs, state %v", len(app.jobs), app.standalone.resultSend)
	}
	app.jobs = nil
	var ticket *sendTicket
	for _, session := range app.conversation.sessions {
		for _, entry := range session.outgoing {
			if entry.ticket.run != nil && *entry.ticket.run == run {
				held := entry.ticket
				ticket = &held
			}
		}
	}
	app.finishedSend(sendCompleted{ticket: ticket, what: "Message", to: "worker",
		outcome: sendOutcome{accepted: &accepted{request: "run-busy-request", disposition: dispositionSent, passthrough: true}}})
	if _, card := app.standalone.talkCard(); card == nil || card.delivery != "✓ sent to worker" {
		t.Fatalf("delivery %+v", card)
	}
}

// Core's answer to a run result settles the run even when its outgoing row
// already left the session, so the card and the next run are released.
func TestTalkRunResultSettlesWithoutItsRow(t *testing.T) {
	app := talkRunCase(t, "talk-run-running", boardLooks()[0].look, 120)
	run := app.conversation.activeTalkRun.id
	app.jobs = nil
	finished := runSceneResult()
	finished.Set("command", "pwd")
	app.standaloneFinished(run, finished, nil)
	if app.standalone.resultSend != resultSending {
		t.Fatalf("state %v", app.standalone.resultSend)
	}
	var ticket *sendTicket
	for _, session := range app.conversation.sessions {
		for _, entry := range session.outgoing {
			if entry.ticket.run != nil && *entry.ticket.run == run {
				held := entry.ticket
				ticket = &held
			}
		}
		session.outgoing = nil
	}
	app.finishedSend(sendCompleted{ticket: ticket, what: "Message", to: "worker",
		outcome: sendOutcome{accepted: &accepted{request: "run-gone-request", disposition: dispositionSent, passthrough: true}}})
	if app.standalone.sendBusy() {
		t.Fatal("the run still waits on an answered send")
	}
	if app.revealBusyRun() {
		t.Fatalf("the next run is refused: %+v", app.notice)
	}
}
