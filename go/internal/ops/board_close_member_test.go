package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// deletingTMT answers every call from one file and keeps the requests. An answer
// that begins with an error fails the call.
func deletingTMT(t *testing.T) (core *Core, answer func(string), requests func() string) {
	t.Helper()
	dir := t.TempDir()
	core = fakeTMT(t, `request=$(cat); case "$request" in *'"check":true'*)
	printf '%s\n' "$request" >> '`+dir+`/looks'; cat '`+dir+`/look'
	case "$(cat '`+dir+`/look')" in '{"error"'*) exit 1 ;; esac; exit 0 ;; esac
printf '%s\n' "$request" >> '`+dir+`/requests'; cat '`+dir+`/answer'
case "$(cat '`+dir+`/answer')" in '{"error"'*) exit 1 ;; esac`)
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const look = `{"outcome":"running","identityId":"` + sceneMember + `","name":"worker","agent":{"bindingId":"33333333-3333-4333-8333-333333333333","host":"tmux","pane":"%7","process":4242,"processStart":"s1"}}`
	return core, func(text string) {
			write("answer", text)
			write("requests", "")
			switch {
			case strings.Contains(text, "API_INPUT_INVALID"): // An older Core does not know the look.
				write("look", text)
			case strings.Contains(text, "could not be read"):
				write("look", `{"outcome":"already-ended","identityId":"`+sceneMember+`","name":"worker"}`)
			default:
				write("look", look)
			}
		},
		func() string { raw, _ := os.ReadFile(filepath.Join(dir, "requests")); return string(raw) }
}

func TestDeletingAMember(t *testing.T) {
	const id = `"identityId":"` + sceneMember + `","name":"worker"`
	const removed = `{"outcome":"removed","pane":"closed",` + id + `}`
	const agent = `"agent":{"bindingId":"33333333-3333-4333-8333-333333333333","host":"tmux","pane":"%7","process":4242,"processStart":"s1"}`
	const late = `{"error":{"code":"PROCESS_ERROR","message":"The agent did not end in time.","signalled":true,` + agent + `}}`
	const unproven = `{"error":{"code":"RUNTIME_CONFLICT","message":"TMT cannot be sure that this is still worker's agent.","signalled":false,` + agent + `}}`

	begin := func(t *testing.T, first string) (app *boardApp, core *Core, answer func(string), requests func() string, text func() string) {
		core, answer, requests = deletingTMT(t)
		answer(first)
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
		app, core, _, requests, _ := begin(t, removed)
		runJobs(t, app, core)
		if app.form != nil || app.notice == nil || app.notice.text != "Deleted worker" ||
			strings.Count(requests(), `"operation"`) != 1 || !strings.Contains(requests(), `"close":true,"remove":true,"agent":{"bindingId":"33333333-3333-4333-8333-333333333333"`) {
			t.Fatalf("form %+v, notice %+v, requests %s", app.form, app.notice, requests())
		}
	})
	t.Run("an agent that does not end, then at once, then anyway", func(t *testing.T) {
		app, core, answer, requests, text := begin(t, late)
		runJobs(t, app, core)
		if screen := text(); !strings.Contains(screen, "The agent did not end in time.") || !strings.Contains(screen, "may still run in tmux pane %7 (process 4242)") ||
			!strings.Contains(screen, "x choose what to do") {
			t.Fatalf("refusal:\n%s", screen)
		}
		choose(t, app, text, "Stop it now and delete")
		runJobs(t, app, core)
		if !strings.Contains(requests(), `"now":true`) {
			t.Fatalf("requests %s", requests())
		}
		if strings.Contains(text(), "Stop it now") {
			t.Fatalf("the same try is offered again:\n%s", text())
		}
		answer(`{"outcome":"removed",` + id + `,` + agent + `}`)
		choose(t, app, text, "Delete anyway")
		runJobs(t, app, core)
		if sent := requests(); strings.Contains(sent, "identity.stop") || !strings.Contains(sent, `"anyway":{"bindingId":"33333333-3333-4333-8333-333333333333","process":4242,"processStart":"s1"}`) {
			t.Fatalf("requests %s", sent)
		}
		if app.notice == nil || app.notice.text != "Removed worker. Its agent may still run in tmux pane %7 (process 4242)." {
			t.Fatalf("notice %+v", app.notice)
		}
	})
	t.Run("a built-in terminal can close", func(t *testing.T) {
		app, core, answer, requests, text := begin(t, strings.Replace(unproven, `"tmux"`, `"pty"`, 1))
		runJobs(t, app, core)
		answer(removed)
		choose(t, app, text, "Delete and close the terminal")
		runJobs(t, app, core)
		if !strings.Contains(requests(), `"process":4242,"processStart":"s1","close":true}`) || app.notice == nil || app.notice.text != "Deleted worker" {
			t.Fatalf("requests %s, notice %+v", requests(), app.notice)
		}
	})
	t.Run("a program in its shell is asked about once, by name", func(t *testing.T) {
		app, core, answer, requests, text := begin(t, strings.Replace(unproven, `"signalled":false`, `"signalled":false,"programs":["sleep"],"seen":["41 s1","42 s2"]`, 1))
		runJobs(t, app, core)
		if screen := text(); !strings.Contains(screen, "sleep runs in worker's shell and will end.") || strings.Contains(screen, "Delete anyway") {
			t.Fatalf("question:\n%s", screen)
		}
		answer(removed)
		choose(t, app, text, "End it and delete")
		runJobs(t, app, core)
		if !strings.Contains(requests(), `"seen":["41 s1","42 s2"]`) || app.notice == nil || app.notice.text != "Deleted worker" {
			t.Fatalf("requests %s, notice %+v", requests(), app.notice)
		}
	})
	t.Run("a program behind a terminal that does not answer goes on", func(t *testing.T) {
		silent := strings.NewReplacer(`"tmux"`, `"pty"`, "RUNTIME_CONFLICT", "AGENT_RUNNING", "TMT cannot be sure that this is still worker's agent.",
			"sleep runs in worker's shell, and its terminal does not answer. Nothing was removed.", `"signalled":false`, `"signalled":false,"programs":["sleep"]`).Replace(unproven)
		app, core, answer, requests, text := begin(t, silent)
		runJobs(t, app, core)
		answer(strings.Replace(silent, `"programs":["sleep"],`, "", 1)) // the close itself does not name them
		choose(t, app, text, "Delete and close the terminal")
		runJobs(t, app, core)
		if screen := text(); !strings.Contains(screen, "its terminal does not answer") || !strings.Contains(screen, "Delete anyway stops nothing: sleep may still run in its terminal.") ||
			strings.Contains(screen, "End it and delete") || strings.Contains(screen, "its agent may") {
			t.Fatalf("question:\n%s", screen)
		}
		answer(`{"outcome":"removed",` + id + `,` + strings.Replace(agent, `"tmux"`, `"pty"`, 1) + `}`)
		choose(t, app, text, "Delete anyway")
		runJobs(t, app, core)
		if !strings.Contains(requests(), `"anyway":{"bindingId"`) || app.notice == nil || app.notice.text != "Removed worker. sleep may still run in its terminal." {
			t.Fatalf("requests %s, notice %+v", requests(), app.notice)
		}
	})
	t.Run("no answer: look again, for the same agent only", func(t *testing.T) {
		app, core, answer, _, text := begin(t, `{"error":{"code":"API_UNAVAILABLE","message":"No."}}`)
		runJobs(t, app, core)
		if screen := text(); !strings.Contains(screen, "TMT does not know whether worker stopped.") || !strings.Contains(screen, "Delete anyway") {
			t.Fatalf("unknown:\n%s", screen)
		}
		answer(removed)
		choose(t, app, text, "Try again")
		runJobs(t, app, core)
		if app.notice == nil || app.notice.text != "Deleted worker" {
			t.Fatalf("notice %+v", app.notice)
		}
	})
	t.Run("an older Core: the update by its command, then it works", func(t *testing.T) {
		app, core, answer, requests, text := begin(t, `{"error":{"code":"API_INPUT_INVALID","message":"Invalid operation, fields or bounded input."}}`)
		runJobs(t, app, core)
		if screen := text(); !strings.Contains(screen, "tmt is too old for this delete. Run: tmt upgrade --channel alpha") ||
			strings.Contains(screen, "does not know whether") || requests() != "" {
			t.Fatalf("older Core:\n%s", screen)
		}
		answer(removed)
		choose(t, app, text, "Try again")
		runJobs(t, app, core)
		if app.notice == nil || app.notice.text != "Deleted worker" {
			t.Fatalf("notice %+v", app.notice)
		}
	})
	t.Run("a shell that cannot be read has no agent to stop", func(t *testing.T) {
		app, core, answer, _, text := begin(t, `{"error":{"code":"PROCESS_ERROR","message":"What runs in worker's shell could not be read.","signalled":false,`+strings.Replace(agent, `"tmux"`, `"pty"`, 1)+`}}`)
		runJobs(t, app, core)
		if screen := text(); !strings.Contains(screen, "could not be read") || strings.Contains(screen, "Stop it now") || !strings.Contains(screen, "Delete and close the terminal") {
			t.Fatalf("unread:\n%s", screen)
		}
		answer(removed)
		choose(t, app, text, "Delete anyway")
		runJobs(t, app, core)
		if app.notice == nil || app.notice.text != "Deleted worker" {
			t.Fatalf("notice %+v", app.notice)
		}
	})
	t.Run("a member that starts can be tried again", func(t *testing.T) {
		app, core, answer, _, text := begin(t, `{"error":{"code":"MEMBER_STARTING","message":"worker is being started."}}`)
		runJobs(t, app, core)
		answer(removed)
		choose(t, app, text, "Try again")
		runJobs(t, app, core)
		if app.notice == nil || app.notice.text != "Deleted worker" {
			t.Fatalf("notice %+v", app.notice)
		}
	})
	t.Run("at once, while the first try waits, is for the same agent", func(t *testing.T) {
		app, core, answer, requests, text := begin(t, late)
		first := app.TakeJobs()
		app.removeMember()
		choose(t, app, text, "Stop it now and delete")
		second := app.TakeJobs()
		waited := first[0].Run(core)
		answer(removed)
		app.Apply(second[0].Run(core))
		if sent := requests(); len(first) != 1 || len(second) != 1 || strings.Contains(sent, `"check"`) ||
			!strings.Contains(sent, `"processStart":"s1"},"now":true`) {
			t.Fatalf("requests %s", sent)
		}
		app.Apply(waited)
		if app.form != nil || app.notice == nil || app.notice.text != "Deleted worker" {
			t.Fatalf("form %+v, notice %+v", app.form, app.notice)
		}
	})
	t.Run("another agent is another question", func(t *testing.T) {
		app, core, _, _, text := begin(t, `{"error":{"code":"IDENTITY_CONFLICT","message":"worker got another agent."}}`)
		runJobs(t, app, core)
		if screen := text(); strings.Contains(screen, "Delete anyway") {
			t.Fatalf("the old agent is still asked about:\n%s", screen)
		}
	})
	t.Run("the dialog comes back from the row", func(t *testing.T) {
		app, core, _, _, text := begin(t, unproven)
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
		pressKey(app, tui.KeyEsc, tui.KeyModNone)
		if app.form != nil || !strings.Contains(text(), "x choose what to do") {
			t.Fatalf("Esc takes the word off the row:\n%s", text())
		}
		// The member is used again.
		member := app.references.agents[sceneMember]
		member.parameters = Obj("session", Obj("activity", Obj("state", "working")))
		app.references.agents = map[string]inventoryAgent{sceneMember: member}
		if strings.Contains(text(), "choose what to do") || app.deletions[sceneMember] != nil {
			t.Fatalf("the word stays after a use:\n%s", text())
		}
	})
}
