package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func runViewJob(t *testing.T, app *boardApp, job LaneJob) {
	t.Helper()
	app.Apply(job.Run(nil))
}

func TestARestartRestoresTheExactViewFromItsLayerFile(t *testing.T) {
	path := viewLayerPath(t.TempDir(), "default")
	app := sceneBoard(t, boardLooks()[0].look)
	session := openViewSession(path, false, false)
	app.tab = TabActivity
	app.workspace.PoolExpanded = true
	app.chart.restoreControls(10080, 60)
	app.scrolls[PaneReplies] = 3
	job, ok := session.tick(app, time.Now())
	if !ok {
		t.Fatal("a complete changed view is offered")
	}
	runViewJob(t, app, job)
	if _, again := session.tick(app, time.Now()); again {
		t.Fatal("an unchanged view is not offered again")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "rangeMinutes") || strings.Contains(string(raw), "digestWindow") {
		t.Fatal("global range leaked into a named view")
	}
	// A second board opens cold, then takes the hint once its view is complete.
	next := sceneBoard(t, boardLooks()[0].look)
	next.tab, next.workspace.Selected, next.workspace.PoolExpanded = TabAgents, nil, false
	next.workspace.Expanded = map[string]bool{}
	reopened := openViewSession(path, false, false)
	if reopened.hint == nil {
		t.Fatalf("hint unread from %s", raw)
	}
	reopened.tick(next, time.Now())
	selected := memberTarget(ptr(sceneRoom), sceneMember)
	if next.tab != TabActivity || !next.workspace.PoolExpanded || !next.workspace.Expanded[sceneRoom] ||
		next.workspace.Selected == nil || *next.workspace.Selected != selected || next.chart.selection.rangeMinutes != 60 || next.chart.each != 60 || next.digestWindow != DigestDay || next.scrolls[PaneReplies] != 3 {
		t.Fatalf("restored tab %v pool %v expanded %v selected %v window %v scrolls %v", next.tab, next.workspace.PoolExpanded,
			next.workspace.Expanded, next.workspace.Selected, next.digestWindow, next.scrolls)
	}
}

func TestRustsViewDocumentRoundTripsByteForByte(t *testing.T) {
	document := `{"version":1,"shell":"activity","controls":{"paneRatios":{"agents-columns":4000,"digest-rows":2500},"query":"",` +
		`"quotaWindow":"5h","digestWindow":"7d","chart":{"rangeMinutes":360,"eachMinutes":null},"sort":"attention","reversed":true,` +
		`"usageRows":["worker"]},"scrolls":[["replies",3]],"squadsExpanded":["` + sceneRoom + `"],"poolExpanded":true,` +
		`"selected":{"kind":"workspace-member","roomId":"` + sceneRoom + `","id":"` + sceneMember + `"}}`
	decoded, err := Decode([]byte(document))
	if err != nil {
		t.Fatal(err)
	}
	state := decodeViewState(decoded)
	if state == nil {
		t.Fatal("a Rust view document decodes")
	}
	if got := string(state.bytes()); got != document {
		t.Fatalf("re-encoded\n%s\nwant\n%s", got, document)
	}
}

func TestCorruptForeignAndOversizedHintsAreCacheMisses(t *testing.T) {
	directory := t.TempDir()
	for name, body := range map[string]string{
		"corrupt":   "{",
		"version":   `{"version":2,"shell":"agents","squadsExpanded":[],"poolExpanded":false,"selected":null}`,
		"selection": `{"version":1,"shell":"agents","squadsExpanded":[],"poolExpanded":false,"selected":{"kind":"member","tab":"x","section":0,"squad":"x","id":"x"}}`,
		"room":      `{"version":1,"shell":"agents","squadsExpanded":["not-a-uuid"],"poolExpanded":false,"selected":null}`,
		"large":     string(make([]byte, viewStateMaxBytes+1)),
	} {
		path := filepath.Join(directory, name+".json")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if readViewState(path) != nil {
			t.Fatalf("%s was admitted", name)
		}
	}
}

func TestALoadingOrSearchingViewIsNeitherRestoredNorWritten(t *testing.T) {
	path := viewLayerPath(t.TempDir(), "night")
	app := sceneBoard(t, boardLooks()[0].look)
	session := openViewSession(path, false, false)
	app.searching = true
	if _, ok := session.tick(app, time.Now()); ok {
		t.Fatal("a search in progress is not saved")
	}
	app.searching, app.view = false, nil
	if _, ok := session.tick(app, time.Now()); ok {
		t.Fatal("a view still loading is not saved")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("nothing was written")
	}
	if filepath.Base(filepath.Dir(path)) != "views" {
		t.Fatalf("a named layer lives under views/: %s", path)
	}
}

func TestMovingBeforeTheHintAppliesAndAnExplicitTabBothWinOverIt(t *testing.T) {
	path := viewLayerPath(t.TempDir(), "default")
	saved := &viewState{shell: TabActivity, expanded: []string{sceneRoom}, controls: &viewControls{ratios: map[string]uint16{}, chartRange: 60, digestWindow: DigestDay}}
	if err := os.WriteFile(path, saved.bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	app := sceneBoard(t, boardLooks()[0].look)
	board := &BoardSession{app: app, view: openViewSession(path, false, false)}
	board.Input(tui.Event{Kind: tui.EventKey, Key: plainKey(tui.KeyCode{Kind: tui.KeyUp})})
	if board.view.hint != nil {
		t.Fatal("moving first drops the hint")
	}
	explicit := sceneBoard(t, boardLooks()[0].look)
	session := openViewSession(path, true, false)
	session.tick(explicit, time.Now())
	if explicit.tab != TabAgents || !explicit.workspace.Expanded[sceneRoom] {
		t.Fatalf("explicit tab %v expanded %v", explicit.tab, explicit.workspace.Expanded)
	}
	if reset := openViewSession(path, false, true); reset.hint != nil {
		t.Fatal("--reset-view clears the layer first")
	}
}
