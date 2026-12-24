package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// deletingTMT answers a stop and a remove from the files stop and remove, and
// keeps the requests. A file that begins with an error fails the call.
func deletingTMT(t *testing.T) (core *Core, answer func(stop, remove string), requests func() string) {
	t.Helper()
	dir := t.TempDir()
	core = fakeTMT(t, `request=$(cat); printf '%s\n' "$request" >> '`+dir+`/requests'
case "$request" in *identity.stop*) f='`+dir+`/stop' ;; *) f='`+dir+`/remove' ;; esac
cat "$f"; case "$(cat "$f")" in '{"error"'*) exit 1 ;; esac`)
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return core, func(stop, remove string) { write("stop", stop); write("remove", remove); write("requests", "") },
		func() string { raw, _ := os.ReadFile(filepath.Join(dir, "requests")); return string(raw) }
}

func TestDeletingAMember(t *testing.T) {
	const id = `"identityId":"` + sceneMember + `","name":"worker"`
	const stopped, removed = `{"outcome":"stopped","pane":"closed",` + id + `}`, `{"outcome":"removed",` + id + `}`
	const agent = `"bindingId":"33333333-3333-4333-8333-333333333333","host":"tmux","pane":"%7","process":4242`
	const running = `{"error":{"code":"AGENT_RUNNING","message":"worker's agent is still running.","agent":{` + agent + `}}}`
	late := `{"error":{"code":"PROCESS_ERROR","message":"The agent did not end.","signalled":true}}`
	unproven := `{"error":{"code":"RUNTIME_CONFLICT","message":"The agent could not be proven.","signalled":false}}`

	begin := func(t *testing.T, first, second string) (app *boardApp, core *Core, answer func(string, string), requests func() string, text func() string) {
		core, answer, requests = deletingTMT(t)
		answer(first, second)
		app = crudCase(t, "close-member-confirm", boardLooks()[0].look)
		text = func() string {
			var canvas sceneCanvas
			buffer := canvas.blank([2]uint16{160, 36})
			app.renderFrame(buffer)
			return strings.Join(frameText(buffer), "\n")
		}
		text()
		pressKey(app, tui.KeyLeft, tui.KeyModNone)
		text()
		pressKey(app, tui.KeyEnter, tui.KeyModNone)
		if app.form != nil || !strings.Contains(text(), "stopping…") {
			t.Fatalf("after Delete the row does not say it:\n%s", text())
		}
		return app, core, answer, requests, text
	}
	choose := func(t *testing.T, app *boardApp, text func() string, label string) {
		t.Helper()
		text()
		if app.form == nil || app.form.close == nil {
			t.Fatal("no dialog")
		}
		painted := app.form.close.painted
		if focus := app.form.review.Focus.Index; painted[focus] != actCancel && painted[focus] != actClose {
			t.Fatalf("Enter would %s", painted[focus].label())
		}
		for range painted {
			if painted[app.form.review.Focus.Index].label() == label {
				pressKey(app, tui.KeyEnter, tui.KeyModNone)
				return
			}
			pressKey(app, tui.KeyLeft, tui.KeyModNone)
			text()
		}
		t.Fatalf("no button %q in\n%s", label, text())
	}

	t.Run("one press and one yes", func(t *testing.T) {
		app, core, _, requests, _ := begin(t, stopped, removed)
		runJobs(t, app, core)
		if app.form != nil || app.notice == nil || app.notice.text != "Deleted worker" || strings.Count(requests(), "\n") != 2 {
			t.Fatalf("form %+v, notice %+v, requests %s", app.form, app.notice, requests())
		}
	})
	t.Run("a stop that cannot say so, of an agent that ended", func(t *testing.T) {
		app, core, _, _, _ := begin(t, unproven, removed)
		if runJobs(t, app, core); app.notice == nil || app.notice.text != "Deleted worker" {
			t.Fatalf("notice %+v", app.notice)
		}
	})
	t.Run("an agent that does not end, then at once, then anyway", func(t *testing.T) {
		app, core, answer, requests, text := begin(t, late, running)
		runJobs(t, app, core)
		if screen := text(); !strings.Contains(screen, "The agent did not end.") || !strings.Contains(screen, "may still run in tmux pane %7 (process 4242)") ||
			!strings.Contains(screen, "x choose what to do") {
			t.Fatalf("refusal:\n%s", screen)
		}
		answer(late, running)
		choose(t, app, text, "Stop it now and delete")
		runJobs(t, app, core)
		if !strings.Contains(requests(), `"now":true`) {
			t.Fatalf("requests %s", requests())
		}
		if text(); strings.Contains(text(), "Stop it now") {
			t.Fatalf("the same try is offered again:\n%s", text())
		}
		answer(stopped, `{"outcome":"removed",`+id+`,"agent":{`+agent+`}}`)
		choose(t, app, text, "Delete anyway")
		runJobs(t, app, core)
		if sent := requests(); strings.Contains(sent, "identity.stop") || !strings.Contains(sent, `"anyway":{"bindingId":"33333333-3333-4333-8333-333333333333","process":4242}`) {
			t.Fatalf("requests %s", sent)
		}
		if app.notice == nil || app.notice.text != "worker was removed. Its agent may still run in tmux pane %7 (process 4242); TMT no longer controls it." {
			t.Fatalf("notice %+v", app.notice)
		}
	})
	t.Run("a built-in terminal can close", func(t *testing.T) {
		app, core, answer, requests, text := begin(t, unproven, strings.Replace(running, `"tmux"`, `"pty"`, 1))
		runJobs(t, app, core)
		answer(stopped, removed)
		choose(t, app, text, "Delete and close the terminal")
		runJobs(t, app, core)
		if !strings.Contains(requests(), `"close":true}`) || app.notice == nil || app.notice.text != "Deleted worker" {
			t.Fatalf("requests %s, notice %+v", requests(), app.notice)
		}
	})
	t.Run("the dialog comes back from the row", func(t *testing.T) {
		app, core, _, _, text := begin(t, unproven, running)
		waiting := app.TakeJobs()
		app.removeMember()
		if screen := text(); app.form == nil || app.form.stage != stagePending || !strings.Contains(screen, "Stop it now and delete") {
			t.Fatalf("while it stops:\n%s", screen)
		}
		pressKey(app, tui.KeyEsc, tui.KeyModNone)
		// Another dialog is open: the refusal takes no key from it.
		app.workspaceBegin(kindRenameMember)
		for _, job := range waiting {
			app.Apply(job.Run(core))
		}
		if app.form == nil || app.form.kind != kindRenameMember || app.notice == nil || app.notice.text != "worker is not deleted" {
			t.Fatalf("form %+v, notice %+v", app.form, app.notice)
		}
		app.form, app.input = nil, nil
		if app.removeMember(); app.form == nil || app.form.kind != kindRemoveMember || app.form.close.result == nil {
			t.Fatalf("x opened %+v", app.form)
		}
		text()
		pressKey(app, tui.KeyEnter, tui.KeyModNone)
		if app.form != nil || strings.Contains(text(), "delete failed") {
			t.Fatalf("Cancel leaves it on the row:\n%s", text())
		}
	})
}
