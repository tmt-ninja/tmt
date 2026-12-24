package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// launchTMT is a tmt with one host template; its marker appears if anything
// runs that template.
func launchTMT(t *testing.T) (*Core, string) {
	t.Helper()
	root := t.TempDir()
	marker := filepath.Join(root, "launched")
	script := `case "$1" in
host) printf '%s\n' '{"version":1,"hosts":[{"host":"tmux","state":"builtin","launch":{"argv":["/bin/sh","-c","touch ` + marker + `","{session}","{command}"],"placeholders":["session","command"]}}]}' ;;
config) printf '%s\n' '{"paths":{"global":"` + filepath.Join(root, "config.toml") + `"}}' ;;
api) cat >/dev/null; printf '%s\n' '{"drivers":[]}' ;;
ls) printf '%s\n' '{"identities":[]}' ;;
*) exit 9 ;;
esac`
	return fakeTMT(t, script), marker
}

func TestSettingsLaunchTemplateSaveAndResetNeverLaunch(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	core, marker := launchTMT(t)
	app.openHelp(true)
	app.chooseSetting("launch")
	if progress := runJobs(t, app, core); len(progress) != 1 || progress[0] != "Loading host templates…" {
		t.Fatal(progress)
	}
	c := app.newMember
	c.beginTemplate()
	c.template = tui.NewEditor(`["example","{session}","{command}"]`)
	screenOf(app, 80, 37)
	pressKey(app, tui.KeyTab, 0)
	pressKey(app, tui.KeyEnter, 0)
	pressKey(app, tui.KeyEsc, 0)
	if progress := runJobs(t, app, core); len(progress) != 1 || progress[0] != "Saving launch template…" {
		t.Fatal(progress)
	}
	if c.shown || app.notice == nil || !strings.Contains(app.notice.text, "Launch template saved.") || strings.Contains(app.notice.text, "Member draft") {
		t.Fatalf("hidden save: %+v", app.notice)
	}
	app.chooseSetting("launch")
	if !strings.Contains(screenOf(app, 80, 37), "Ops override") {
		t.Fatal("missing override after save")
	}
	c.beginTemplate()
	if c.template.String() != `["example","{session}","{command}"]` {
		t.Fatal("override did not survive reload")
	}
	app.key(tui.KeyEvent{Code: tui.CharKey('r'), Modifiers: tui.KeyModControl})
	if progress := runJobs(t, app, core); len(progress) != 1 || progress[0] != "Resetting launch template…" {
		t.Fatal(progress)
	}
	if c.stage != memberStageHosts || c.notice == nil || *c.notice != "Launch template reset to Core default." {
		t.Fatalf("reset stage %v, notice %v", c.stage, c.notice)
	}
	if argv, err := c.loaded.config.LaunchOverride("tmux"); argv != nil || err != nil {
		t.Fatal(argv, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("launch marker: %v", err)
	}
}

func TestNewMemberReadsTheHostTemplatesOnTheLane(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	core, _ := launchTMT(t)
	app.workspaceAction("NewMember")
	if app.newMember == nil || app.newMember.loaded != nil {
		t.Fatal("the form opens loading")
	}
	if progress := runJobs(t, app, core); len(progress) != 1 || progress[0] != "Loading host templates…" {
		t.Fatalf("jobs = %q", progress)
	}
	if c := app.newMember; c.loaded == nil || c.stage != memberStageForm || len(c.loaded.hosts) != 1 {
		t.Fatalf("loaded = %+v notice %v", c.loaded, c.notice)
	}
}

// createTMT is a tmt whose `ls` shows a new bound night-2 once the host command ran.
func createTMT(t *testing.T) (*Core, string) {
	t.Helper()
	root := t.TempDir()
	marker := filepath.Join(root, "launched")
	before := `{"identities":[]}`
	after := `{"identities":[{"id":"99999999-9999-4999-8999-999999999999","name":"night-2","location":{"host":"tmux","session":"work"}}]}`
	script := `case "$1" in
host) printf '%s\n' '{"version":1,"hosts":[{"host":"tmux","state":"ok","launch":{"argv":["/bin/sh","-c","touch ` + marker + `","{session}","{command}"],"placeholders":["session","command"]}}]}' ;;
config) printf '%s\n' '{"paths":{"global":"` + filepath.Join(root, "config.toml") + `"}}' ;;
api) cat >/dev/null; printf '%s\n' '{"drivers":[]}' ;;
identity) printf '%s\n' '{"error":{"code":"NAME_NOT_FOUND","message":"no such identity"}}'; exit 1 ;;
ls) if [ -e '` + marker + `' ]; then printf '%s\n' '` + after + `'; else printf '%s\n' '` + before + `'; fi ;;
*) exit 9 ;;
esac`
	return fakeTMT(t, script), marker
}

func TestSavedMemberResultRevealsTheFrozenRoomOnReload(t *testing.T) {
	core := homeTMT(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	board, err := OpenBoard(core, BoardOptions{Squads: []string{"product"}})
	if err != nil {
		t.Fatal(err)
	}
	app := board.app
	form := &newMemberForm{shown: true, stage: memberStageLaunching}
	app.newMember = form
	app.finishLaunch(form, &memberReview{host: "tmux", save: true}, launchResult{id: sceneMember, room: ptr(sceneRoom), message: "Created worker in product."}, nil)
	if !board.WantsReload() {
		t.Fatal("creation did not request a fresh roster")
	}
	pressKey(app, tui.KeyEsc, 0)
	job, _ := board.Reload()
	board.Apply(job.Run(core))
	if app.newMember != nil || !app.selectionVisible() || *app.workspace.Selected != memberTarget(ptr(sceneRoom), sceneMember) || !bufferContains(board.Draw(160, 50), "worker") {
		t.Fatalf("selection after create %+v", app.workspace.Selected)
	}
}

func TestCreatingAMemberRunsTheHostCommandAndSelectsTheNewMember(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	app.references = boardInventory{agents: map[string]inventoryAgent{}}
	core, marker := createTMT(t)
	app.workspaceAction("NewMember")
	runJobs(t, app, core)
	paint := func() { app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 160, 48))) }
	paint()
	c := app.newMember
	c.draft.fields[slotName] = tui.NewEditor("")
	c.draft.set(slotTool, "claude")
	for _, r := range "night-2" {
		app.key(plainKey(tui.CharKey(r)))
	}
	up := tui.KeyCode{Kind: tui.KeyUp}
	app.key(plainKey(up))
	app.key(plainKey(up))
	paint()
	if c.at != focusCreate {
		t.Fatalf("focus = %+v", c.at)
	}
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
	if c.stage != memberStageLaunching {
		t.Fatalf("stage %v notice %q", c.stage, *c.notice)
	}
	runJobs(t, app, core)
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("the host command ran")
	}
	// The fake refuses identity create: the member started temporary, and the
	// result says how to keep it and then add it to its squad.
	if c.stage != memberStageResult || !strings.HasPrefix(c.result, "Created night-2 in Common pool.\nIt started as temporary; keeping it failed: no such identity\nKeep it with: ") ||
		!strings.HasSuffix(c.result, "tmt ops sq add --squad product -- night-2") {
		t.Fatalf("result %v %q notice %v", c.stage, c.result, c.notice)
	}
	if selected := app.workspace.Selected; selected == nil || selected.Identity != "99999999-9999-4999-8999-999999999999" {
		t.Fatalf("selected = %+v", selected)
	}
}

func TestNewMemberRefreshesChangedLaunchWithoutRunningIt(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	core, marker := createTMT(t)
	app.workspaceAction("NewMember")
	runJobs(t, app, core)
	c := app.newMember
	c.draft.set(slotName, "night-2")
	c.draft.set(slotTool, "claude")
	c.draft.set(slotHost, "tmux")
	c.draft.set(slotSession, "work")
	review, problem := c.draft.review(c.loaded)
	if problem != "" {
		t.Fatal(problem)
	}
	other := *c.loaded.config
	if err := other.setLaunch("tmux", []string{"changed", "{session}", "{command}"}); err != nil {
		t.Fatal(err)
	}
	c.stage = memberStageLaunching
	app.createMember(review)
	runJobs(t, app, core)
	next, problem := c.draft.review(c.loaded)
	if problem != "" || c.stage != memberStageForm || next.name != "night-2" || len(next.outer) == 0 || next.outer[0] != "changed" || c.notice == nil {
		t.Fatalf("review %v, problem %q, notice %v", next, problem, c.notice)
	}
	if c.at != focusCancel || !strings.Contains(screenOf(app, 160, 48), "changed ") || *c.notice != "The start command changed. Check it, then start." {
		t.Fatal("changed command, notice or Cancel focus missing")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("old command ran", err)
	}
}

func TestNewMemberMissingProgramAfterFailedObservation(t *testing.T) {
	for _, which := range []string{"missing", "bound", "late", "ambiguous", "override", "other"} {
		t.Run(which, func(t *testing.T) {
			root := t.TempDir()
			host := filepath.Join(root, "launch")
			report := "error: The requested command ended during startup (exit status 1)"
			if which != "other" {
				report += "\nerror: Could not find the requested executable. No agent was launched"
			}
			writeRawExecutable(t, host, "echo '"+report+"\nprivate output' >&2\necho started >> '"+root+"/starts'\nexit 1\n")
			observed := "exit 1"
			switch which {
			case "bound", "late":
				observed = `echo '{"identities":[{"id":"new-id","name":"night-2","location":{"host":"pty"}}]}'`
				if which == "late" {
					observed = "if mkdir '" + root + "/first-read' 2>/dev/null; then exit 1; fi; " + observed
				}
			case "ambiguous":
				observed = `echo '{"identities":[{"id":"one","name":"night-2","location":{"host":"pty"}},{"id":"two","name":"night-2","location":{"host":"pty"}}]}'`
			}
			core := fakeTMT(t, `case "$1" in
host) echo '{"version":1,"hosts":[{"host":"pty","state":"builtin","launch":{"argv":["`+host+`","{session}","{command}"],"placeholders":["session","command"]}}]}' ;;
config) echo '{"paths":{"global":"`+root+`/config.toml"}}' ;;
api) cat >/dev/null; echo '{"drivers":[]}' ;;
identity) echo '{"error":{"code":"NAME_NOT_FOUND","message":"no such identity"}}'; exit 1 ;;
ls) if [ -e '`+root+`/starts' ]; then `+observed+`; else echo '{"identities":[]}'; fi ;;
*) exit 9 ;;
esac`)
			app := sceneBoard(t, boardLooks()[0].look)
			app.workspaceAction("NewMember")
			runJobs(t, app, core)
			c := app.newMember
			if c == nil || c.loaded == nil {
				t.Fatal("missing launch templates")
			}
			if which == "override" {
				if err := c.loaded.config.setLaunch("pty", []string{host, "{session}", "{command}"}); err != nil {
					t.Fatal(err)
				}
			}
			c.draft.set(slotName, "night-2")
			c.draft.set(slotTool, "missing-tool")
			c.draft.set(slotHost, "pty")
			c.draft.saved = false
			review, problem := c.draft.review(c.loaded)
			if problem != "" {
				t.Fatal(problem)
			}
			result, err := launchMember(core, review)
			if starts, readErr := os.ReadFile(filepath.Join(root, "starts")); readErr != nil || string(starts) != "started\n" {
				t.Fatalf("launch attempts %q, %v", starts, readErr)
			}
			if which == "bound" || which == "late" {
				if err != nil || result.id != "new-id" {
					t.Fatal(result, err)
				}
				return
			}
			if err == nil || strings.Contains(err.Message, "private output") {
				t.Fatal(err)
			}
			if which == "ambiguous" {
				if result.id != "" || !strings.Contains(err.Message, "Several agents match") {
					t.Fatal(result, err)
				}
				return
			}
			if which != "missing" {
				if !strings.Contains(err.Message, "Could not read Agents") {
					t.Fatal(err)
				}
				return
			}
			c.at = focusCreate
			app.finishLaunch(c, review, launchResult{}, err)
			if c.at != focusCancel || c.draft.text(slotTool) != "missing-tool" || !strings.Contains(screenOf(app, 80, 43), "Missing program reported. Check Agents before retrying.") {
				t.Fatal(err)
			}
		})
	}
}

func TestPartialMemberOffersOnlyMembership(t *testing.T) {
	a := newMemberCase(t, "new-member-partial", boardLooks()[0].look)
	screen := screenOf(a, 120, 40)
	if !strings.Contains(screen, "Add to squad") || !strings.Contains(screen, "›Close") || strings.Contains(screen, "tmt ops sq") {
		t.Fatal(screen)
	}
}

func TestNewMemberDoesNotAdoptAnExistingSquadByName(t *testing.T) {
	f := newMemberFixture(t)
	f.put(t, "room", `{"room":{"id":"other","name":"squad-p","revision":9,"retired":false}}`)
	result := keepAndJoin(f.core, &memberReview{name: departWorker, newSquad: ptr("p")}, departWorker)
	if result.join != nil || !strings.Contains(result.message, "already exists") || strings.Contains(f.calls(), "room join") || strings.Contains(f.calls(), "room create") {
		t.Fatal(result.message, f.calls())
	}
}

func TestNewMemberRetriesOnlyTheSquadStep(t *testing.T) {
	for _, which := range []string{"close", "present", "absent", "replacement", "small"} {
		t.Run(which, func(t *testing.T) {
			f := newMemberFixture(t)
			f.put(t, "room", `{"room":{"id":"room","name":"squad-p","revision":9,"retired":false}}`)
			f.put(t, departWorker+"-metadata", `{"metadata":{}}`)
			f.put(t, "lost-reply", "")
			review := &memberReview{name: departWorker, host: "tmux", room: &roomTarget{"room", "p", 3}}
			result := keepAndJoin(f.core, review, departWorker)
			a := sceneBoard(t, boardLooks()[0].look)
			c := &newMemberForm{shown: true, stage: memberStageLaunching}
			a.newMember = c
			a.finishLaunch(c, review, result, nil)
			screen := screenOf(a, 120, 40)
			if !strings.Contains(screen, "Add to squad") || !strings.Contains(c.result, "\nTMT could not confirm that it joined p. ") || strings.Count(c.result, "\n") != 1 || c.focus != 0 || strings.Count(f.calls(), "room join") != 1 {
				t.Fatal(screen, f.calls())
			}
			if which == "close" {
				pressKey(a, tui.KeyEnter, 0)
				if a.newMember != nil || len(a.jobs) != 0 {
					t.Fatal("Enter did not close")
				}
				return
			}
			if which == "small" {
				drawSized(a, 40, 8)
				pressKey(a, tui.KeyLeft, 0)
				pressKey(a, tui.KeyEnter, 0)
				if len(a.jobs) != 0 || c.hits.apply != nil {
					t.Fatal("clipped review applied")
				}
				return
			}
			next := newMemberFixture(t)
			if which == "present" {
				next = newMemberFixture(t, rosterMember(departWorker, Obj()))
			}
			next.put(t, "room", `{"room":{"id":"room","name":"squad-p","revision":10,"retired":false}}`)
			next.put(t, departWorker+"-metadata", `{"metadata":{}}`)
			if which == "replacement" {
				next.put(t, "room", `{"room":{"id":"other","name":"squad-p","revision":10,"retired":false}}`)
				clickAt(a, *c.hits.apply)
			} else {
				pressKey(a, tui.KeyLeft, 0)
				drawSized(a, 120, 40)
				pressKey(a, tui.KeyEnter, 0)
			}
			pressKey(a, tui.KeyEnter, 0)
			if jobs := runJobs(t, a, next.core); len(jobs) != 1 || c.stage != memberStageResult {
				t.Fatal(jobs, c.result)
			}
			calls := next.calls()
			joins := 0
			if which == "absent" {
				joins = 1
			}
			if strings.Count(calls, "room join") != joins || strings.Contains(calls, "identity create") || strings.Contains(calls, "room create") || strings.Contains(calls, "host templates") {
				t.Fatal(calls)
			}
			if which == "replacement" {
				if c.join != nil || !strings.Contains(c.result, "deleted") {
					t.Fatal(c.result)
				}
			} else if c.join != nil || !strings.Contains(c.result, " in p.") || a.workspace.Selected == nil || *a.workspace.Selected != memberTarget(ptr("room"), departWorker) {
				t.Fatal(c.result, calls)
			}
		})
	}
}

func TestNewMemberRetriesTemplatesInPlace(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	app.workspaceAction("NewMember")
	c := app.newMember
	app.key(plainKey(tui.CharKey('x')))
	runJobs(t, app, fakeTMT(t, "exit 1"))
	if c.notice == nil || !strings.Contains(screenOf(app, 120, 40), "TMT could not read how to start here. ⏎ tries again.") {
		t.Fatal("missing retry")
	}
	pressKey(app, tui.KeyEnter, 0)
	pressKey(app, tui.KeyEnter, 0)
	core, _ := launchTMT(t)
	if jobs := runJobs(t, app, core); len(jobs) != 1 || app.newMember != c || c.loaded == nil || c.notice != nil || c.draft.text(slotName) != "x" {
		t.Fatal(jobs, c.notice)
	}
}
