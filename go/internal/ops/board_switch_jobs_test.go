package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// switchTMT is a tmt whose `ls` shows worker on codex until the host
// command ran, then on claude in the same place.
func switchTMT(t *testing.T) (*Core, string) {
	t.Helper()
	root := t.TempDir()
	marker := filepath.Join(root, "launched")
	before := `{"identities":[{"id":"` + sceneMember + `","name":"worker","driverSupport":"full","runningDriver":"codex","location":{"host":"tmux","session":"work","window":"old"},"resume":{"driver":"codex","session":"old-session","staleAtMs":null}}]}`
	after := strings.Replace(strings.Replace(before, `"runningDriver":"codex"`, `"runningDriver":"claude"`, 1),
		`"staleAtMs":null}`, `"staleAtMs":null,"observedModel":{"model":"opus"}}`, 1)
	script := `case "$1" in
host) printf '%s\n' '{"version":1,"hosts":[{"host":"tmux","state":"builtin","launch":{"argv":["/bin/sh","-c","touch ` + marker + `","{session}","{command}"],"placeholders":["session","command"]}}]}' ;;
config) printf '%s\n' '{"paths":{"global":"` + filepath.Join(root, "config.toml") + `"}}' ;;
api) cat >/dev/null; printf '%s\n' '{"drivers":[]}' ;;
ls) if [ -e '` + marker + `' ]; then printf '%s\n' '` + after + `'; else printf '%s\n' '` + before + `'; fi ;;
*) exit 9 ;;
esac`
	return fakeTMT(t, script), marker
}

func TestSwitchingAToolLaunchesTheReviewedCommandAndWatchesForIt(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	listed, _ := Decode([]byte(`{"identities":[{"id":"` + sceneMember + `","name":"worker","driverSupport":"full","runningDriver":"codex",
		"location":{"host":"tmux","session":"work","window":"old"},"resume":{"driver":"codex","session":"old-session","staleAtMs":null}}]}`))
	app.references = inventoryFromListed(listed.(*Object))
	core, marker := switchTMT(t)
	paint := func() { app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 160, 36))) }
	press := func(keys ...tui.KeyCode) {
		for _, key := range keys {
			app.key(plainKey(key))
			paint()
		}
	}
	// Switch tool has no factory key; the agent menu reaches it.
	app.workspaceAction("SwitchTool")
	if app.switchTool == nil {
		t.Fatalf("the switch opens: %+v", app.notice)
	}
	if progress := runJobs(t, app, core); len(progress) != 1 || app.switchTool.loaded == nil {
		t.Fatalf("load = %q %+v", progress, app.notice)
	}
	paint()
	for _, c := range "claude" {
		press(tui.CharKey(c))
	}
	enter, right := tui.KeyCode{Kind: tui.KeyEnter}, tui.KeyCode{Kind: tui.KeyRight}
	press(enter, enter, right, enter)
	if app.switchTool.stage != switchReviewing {
		t.Fatalf("review: stage %v notice %v", app.switchTool.stage, app.switchTool.notice)
	}
	press(right, enter)
	if app.switchTool.stage != switchPending {
		t.Fatalf("pending: stage %v", app.switchTool.stage)
	}
	runJobs(t, app, core)
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("the host command ran")
	}
	if c := app.switchTool; c.stage != switchResult || !strings.HasPrefix(c.result, "✓ Switched · worker is running claude in tmux / work.\nObserved model: opus") {
		t.Fatalf("result = %v %q", c.stage, c.result)
	}
}

func TestSettingsLaunchTemplateSaveAndResetNeverLaunch(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	core, marker := switchTMT(t)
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
	core, _ := switchTMT(t)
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
	app.finishedCreateMember(form, &memberReview{host: "tmux", save: true}, sceneMember, ptr(sceneRoom), "Created worker in product.", nil)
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
