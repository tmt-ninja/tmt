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

func TestRecoveryBuiltinReviewAndPartialResult(t *testing.T) {
	digest := strings.Repeat("bc", 32)
	calls := filepath.Join(t.TempDir(), "calls")
	core := fakeTMT(t, `printf '%s\n' "$*" >> '`+calls+`'
case "$2" in
ls) echo '{"version":1,"host":"pty","snapshots":[{"name":"night","digest":"`+digest+`","capturedAtMs":10}]}' ;;
show) echo '{"version":1,"host":"pty","name":"night","digest":"`+digest+`","capturedAtMs":10,"members":[{"identityId":"a","name":"renamed","cwd":"/work","action":"resumable"},{"identityId":"b","name":"busy","action":"live"},{"identityId":"c","name":"new","action":"no_remembered_session"}]}' ;;
restore) echo '{"version":1,"host":"pty","name":"night","digest":"`+digest+`","fresh":true,"status":"partial","members":[{"identityId":"a","name":"old","status":"started","message":"started fresh"},{"identityId":"b","name":"busy","status":"skipped","message":"already running"},{"identityId":"c","name":"new","status":"failed","message":"start failed","retry":"tmt resume --new c","tail":"driver unavailable"}],"failures":[]}'
exit 1 ;;
*) exit 9 ;;
esac`)
	a := sceneBoard(t, boardLooks()[0].look)
	a.key(plainKey(tui.CharKey('w')))
	runJobs(t, a, core)
	runJobs(t, a, core)
	c := a.recovery
	if c == nil || c.preview == nil {
		t.Fatalf("no preview: %+v", c)
	}
	paint := func(w, h uint16, want ...string) {
		t.Helper()
		b := tui.EmptyBuffer(tui.NewRect(0, 0, w, h))
		a.renderFrame(b)
		for _, text := range want {
			if !bufferContains(b, text) {
				t.Fatalf("missing %q on screen %d, notes %v, failure %+v", text, c.screen, c.notes(), c.failure)
			}
		}
	}
	key := func(k tui.KeyCodeKind) { pressKey(a, k, 0) }
	paint(160, 50, "3 members · 1 to resume")
	key(tui.KeyEnter)
	paint(160, 50, "Member renamed", "/work", "Running: left alone", "no remembered conversation")
	key(tui.KeyDown) // Move from reading to Back.
	key(tui.KeyDown) // Restore mode.
	key(tui.KeyEnter)
	paint(160, 50, "2 to start fresh", "Will start a new conversation")
	key(tui.KeyDown)
	key(tui.KeyEnter)
	paint(160, 50, "Mode: New conversation", "Digest: "+digest)
	if c.screen != recoveryConfirm || !c.readable {
		t.Fatal("expected readable review")
	}
	key(tui.KeyDown)
	paint(48, 10)
	key(tui.KeyEnter)
	if c.task != nil || c.screen != recoveryConfirm {
		t.Fatal("clipped review launched restore")
	}
	paint(160, 50)
	key(tui.KeyEnter)
	if c.task == nil || !c.writing() {
		t.Fatal("confirmation did not submit")
	}
	key(tui.KeyEsc)
	runJobs(t, a, core)
	a.key(plainKey(tui.CharKey('w')))
	paint(160, 50, "Restore partial", "member old: started fresh", "already running", "member new: start failed", "retry: tmt resume --new c", "output: driver unavailable")
	raw, _ := os.ReadFile(calls)
	want := "workspace ls --json\nworkspace show --host pty night --json\nworkspace restore --host pty --expect " + digest + " --fresh night --json\n"
	if string(raw) != want || len(a.TakeJobs()) != 0 {
		t.Fatalf("unexpected calls %s", raw)
	}
}

func TestRecoveryBuiltinValidation(t *testing.T) {
	digest := strings.Repeat("f", 64)
	store := &recoveryStore{builtin: true}
	show := recoveryJob{kind: recoveryJobShow, store: store}
	base := `{"version":1,"host":"pty","name":null,"digest":"` + digest + `",`
	row := `{"identityId":"a","name":"alpha","action":"resumable"}`
	preview := base + `"capturedAtMs":0,"members":[` + row + `]}`
	decode := func(raw string, job recoveryJob, success bool) *recoveryOutcome {
		t.Helper()
		doc, err := Decode([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		out, _ := builtinRecovery(doc.(*Object), job, success)
		return out
	}
	for _, bad := range []string{
		strings.Replace(preview, row, row+","+row, 1),
		strings.Replace(preview, "resumable", "unexpected", 1),
		strings.Replace(preview, "null", "\"other\"", 1),
		strings.Replace(preview, "pty", "tmux", 1),
	} {
		if decode(bad, show, true) != nil {
			t.Fatalf("accepted preview %s", bad)
		}
	}
	p := decode(preview, show, true).preview
	c := newRecoveryController(nil)
	c.store, c.entries, c.selected = store, []recoverySummary{{digest: digest}}, ptr("snapshot:latest")
	c.shown(p)
	job := c.selection()
	if job == nil || strings.Join(job.argv(), " ") != "workspace restore --host pty --expect "+digest {
		t.Fatalf("resume %+v", job)
	}
	c.entries[0].digest = strings.Repeat("a", 64)
	if c.selection() != nil {
		t.Fatal("stale selection accepted")
	}
	partial := base + `"fresh":false,"status":"partial","failures":[],"members":[{"identityId":"a","name":"alpha","status":"needs_you","message":"folder missing"}]}`
	completed := strings.NewReplacer("partial", "completed", "needs_you", "started", "folder missing", "resume requested").Replace(partial)
	if decode(completed, *job, true) == nil || decode(completed, *job, false) != nil {
		t.Fatal("completed restore must exit zero")
	}
	if decode(partial, *job, true) == nil || decode(partial, *job, false) != nil {
		t.Fatal("needs_you is partial but exits zero")
	}
	for _, bad := range []string{
		strings.Replace(partial, "partial", "completed", 1),
		strings.Replace(partial, "false", "true", 1),
		strings.Replace(partial, digest, strings.Repeat("0", 64), 1),
		strings.Replace(partial, `"a"`, `"b"`, 1),
		strings.Replace(partial, "needs_you", "failed", 1),
	} {
		if decode(bad, *job, true) != nil {
			t.Fatalf("accepted result %s", bad)
		}
	}
}
