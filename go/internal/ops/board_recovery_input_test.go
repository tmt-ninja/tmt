package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// recoveryTMT answers workspace ls/show/save/restore for one private
// socket and records every argv it was given.
func recoveryTMT(t *testing.T) (*Core, string) {
	t.Helper()
	const digest = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	calls := filepath.Join(t.TempDir(), "calls")
	preview := `{"version":1,"name":null,"digest":"` + digest + `","snapshot":{"version":1,"capturedAtMs":1000,"server":{"socket":"` + recoverySocket + `"},` +
		`"sessions":[{"id":"$1","name":"work","windows":[{"index":0,"window":"@1","active":true}]}],` +
		`"windows":[{"id":"@1","name":"editor","layout":"l","visibleLayout":"v","width":80,"height":24,"activePane":"%1"}],` +
		`"panes":[{"id":"%1","window":"@1","index":0,"left":0,"top":0,"width":80,"height":24,"cwd":"/tmp/p","identity":null,"command":null}]},` +
		`"sessions":[{"session":"$1","action":"create"}],"panes":[{"pane":"%1","action":"shell","identity":null}]}`
	restore := `{"version":1,"socket":"` + recoverySocket + `","name":null,"digest":"` + digest + `","layoutOnly":true,"status":"completed",` +
		`"sessions":[{"recorded":"$1","name":"work","action":"created","native":"$7"}],"windows":[{"recorded":"@1","native":"@7"}],"panes":[{"recorded":"%1","native":"%7"}],"failures":[]}`
	saved := `{"version":1,"socket":"` + recoverySocket + `","name":"night","digest":"` + digest + `","capturedAtMs":1000}`
	core := fakeTMT(t, `printf '%s\n' "$*" >> '`+calls+`'
case "$2" in
ls) printf '%s\n' '{"version":1,"host":"tmux","socket":"`+recoverySocket+`","snapshots":[{"name":null,"generation":null,"digest":"`+digest+`","capturedAtMs":1000}],"socketStores":[]}' ;;
show) printf '%s\n' '`+preview+`' ;;
save) printf '%s\n' '`+saved+`' ;;
restore) printf '%s\n' '`+restore+`' ;;
*) exit 9 ;;
esac`)
	return core, calls
}

func TestRecoveryListsPreviewsReviewsAndRestoresThroughCore(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	core, calls := recoveryTMT(t)
	paint := func() { app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 160, 50))) }
	app.workspaceAction("WorkspaceSnapshots")
	runJobs(t, app, core) // ls
	runJobs(t, app, core) // show of the first snapshot
	c := app.recovery
	if c == nil || c.preview == nil || c.store == nil || c.store.socket != recoverySocket {
		t.Fatalf("recovery %+v failure %+v", c, c.failure)
	}
	paint()
	for _, id := range []string{"details", "review"} {
		if task := c.choose(id); task != nil {
			t.Fatalf("%s issued %+v", id, task)
		}
		paint()
	}
	if c.screen != recoveryConfirm || !c.readable {
		t.Fatalf("screen %d readable %v", c.screen, c.readable)
	}
	app.recoveryRun(c.choose("confirm"))
	runJobs(t, app, core)
	if c.restored == nil || c.restored.status != "completed" || c.screen != recoveryResults {
		t.Fatalf("restored %+v failure %+v", c.restored, c.failure)
	}
	raw, _ := os.ReadFile(calls)
	want := "workspace restore --socket " + recoverySocket + " --expect aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --layout-only --json"
	if !strings.Contains(string(raw), want) {
		t.Fatalf("calls:\n%s", raw)
	}
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	if c.active {
		t.Fatal("Esc hides the results")
	}
	app.workspaceAction("WorkspaceSnapshots")
	if !c.active || c.screen != recoveryResults || len(app.TakeJobs()) != 0 {
		t.Fatal("reopening shows the kept result without replaying the write")
	}
}

func TestRecoverySavesTheLatestCaptureUnderATypedName(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	core, calls := recoveryTMT(t)
	app.workspaceAction("WorkspaceSnapshots")
	runJobs(t, app, core)
	runJobs(t, app, core)
	c := app.recovery
	c.choose("save")
	app.paste("Night")
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
	if !strings.HasPrefix(c.notice, "Use 1–64 lowercase") {
		t.Fatalf("notice %q", c.notice)
	}
	c.name = tui.NewEditor("")
	app.paste("night")
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
	runJobs(t, app, core) // save, then the refresh it asks for
	runJobs(t, app, core)
	if c.notice != "Saved night from the published capture; capture time is unchanged." {
		t.Fatalf("notice %q failure %+v", c.notice, c.failure)
	}
	if raw, _ := os.ReadFile(calls); !strings.Contains(string(raw), "workspace save --socket "+recoverySocket+" night --json") {
		t.Fatalf("calls:\n%s", raw)
	}
}
