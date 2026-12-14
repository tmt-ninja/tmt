package ops

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// homeTMT answers the reads a home load makes: one squad with one member.
func homeTMT(t *testing.T) *Core {
	t.Helper()
	root := t.TempDir()
	room := `{"id":"` + sceneRoom + `","name":"squad-product","revision":2,"retired":false,"memberIds":["` + sceneMember + `"]}`
	identity := `{"id":"` + sceneMember + `","name":"worker","lifetime":"saved","presence":"active","state":"working"}`
	return fakeTMT(t, `case "$1" in
room) printf '%s\n' '{"rooms":[`+room+`]}' ;;
config) printf '%s\n' '{"paths":{"global":"`+filepath.Join(root, "config.toml")+`"}}' ;;
ls) printf '%s\n' '{"identities":[`+identity+`]}' ;;
api) input=$(cat)
  case "$input" in
  *rooms.roster*) printf '%s\n' '{"room":`+room+`,"members":[{"id":"`+sceneMember+`","name":"worker","lifetime":"saved","status":null,"metadata":{}}]}' ;;
  *user.identity*) printf '%s\n' '{"identityId":"33333333-3333-4333-8333-333333333333","name":"Owner"}' ;;
  *) printf '%s\n' '{}' ;;
  esac ;;
*) exit 9 ;;
esac`)
}

func TestReloadReadsTheHomeIntoTheWorkspaceAndTheFirstFrameShowsIt(t *testing.T) {
	core := homeTMT(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	board, err := OpenBoard(core, BoardOptions{})
	if err != nil {
		t.Fatal(err)
	}
	board.Draw(120, 30) // the opening frame before any read
	job, ok := board.Reload()
	if !ok {
		t.Fatal("the first reload is due")
	}
	if _, again := board.Reload(); again {
		t.Fatal("a second reload waits for the first")
	}
	board.Apply(job.Run(core))
	if board.app.err != nil {
		t.Fatalf("load failed: %s", *board.app.err)
	}
	snapshot := board.app.snapshot()
	if snapshot == nil || len(snapshot.Roster.Squads) != 1 {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	squad := snapshot.Roster.Squads[0]
	if squad.Name != "product" || squad.Observation != ObservationComplete || len(squad.Members) != 1 || squad.Members[0] != sceneMember {
		t.Fatalf("squad = %+v", squad)
	}
	if member := snapshot.Roster.Members[sceneMember]; member == nil || member.Presence == nil || !*member.Presence {
		t.Fatalf("member = %+v", member)
	}
	if board.app.view.me == nil || *board.app.view.me != "Owner" {
		t.Fatalf("me = %v", board.app.view.me)
	}
	frame := board.Draw(120, 30)
	if !bufferContains(frame, "Common pool") || !bufferContains(frame, "product") || bufferContains(frame, "worker") {
		t.Fatal("the frame lists the pool and the squad, collapsed")
	}
	for _, code := range []tui.KeyCode{{Kind: tui.KeyDown}, {Kind: tui.KeyRight}} {
		board.Input(tui.KeyInputEvent(code, tui.KeyModNone))
		board.Draw(120, 30)
	}
	if frame = board.Draw(120, 30); !bufferContains(frame, "worker") {
		t.Fatal("expanding the squad shows its member")
	}
	if _, ok := board.Reload(); !ok {
		t.Fatal("the next reload is due once the first landed")
	}
}

func bufferContains(buffer *tui.Buffer, text string) bool {
	width := int(buffer.Area.Width)
	for y := 0; y < int(buffer.Area.Height); y++ {
		line := ""
		for x := 0; x < width; x++ {
			line += buffer.Content[y*width+x].Symbol
		}
		if strings.Contains(line, text) {
			return true
		}
	}
	return false
}

func OpenBoard(core *Core, options BoardOptions) (*BoardSession, *SquadError) {
	launch, err := AdmitBoard(core, options)
	if err != nil {
		return nil, err
	}
	return launch.Configure(core)
}

func TestScopedSearchOwnsKeysAndCommitsTheMatchingMember(t *testing.T) {
	core := homeTMT(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	board, err := OpenBoard(core, BoardOptions{Squads: []string{"product"}})
	if err != nil {
		t.Fatal(err)
	}
	job, _ := board.Reload()
	board.Apply(job.Run(core))
	press := func(code tui.KeyCode) { board.Input(tui.KeyInputEvent(code, 0)); board.Draw(200, 50) }
	if selected := board.app.workspace.Selected; selected == nil || selected.Room != sceneRoom {
		t.Fatalf("initial scoped selection %+v", selected)
	}
	press(tui.KeyCode{Kind: tui.KeyHome})
	press(tui.KeyCode{Kind: tui.KeyRight})
	for _, c := range "/Worker" {
		press(tui.CharKey(c))
	}
	if frame := board.Draw(200, 50); !bufferContains(frame, "Worker▏") || !bufferContains(frame, "⏎ done · Esc clear") {
		t.Fatal("search editor did not own the displayed query")
	}
	press(tui.KeyCode{Kind: tui.KeyEnter})
	a := board.app
	if a.searching || a.workspace.Query != "Worker" || !bufferContains(board.Draw(200, 50), "1 of 1") {
		t.Fatalf("searching=%v query=%q selected=%+v", a.searching, a.workspace.Query, a.workspace.Selected)
	}
	press(tui.KeyCode{Kind: tui.KeyEnd})
	if selected := a.workspace.Selected; selected == nil || selected.Identity != sceneMember || a.traceOwner() != "List" {
		t.Fatalf("End selected %+v owner %s", selected, a.traceOwner())
	}
	press(tui.KeyCode{Kind: tui.KeyEsc})
	if a.workspace.Query != "" || !a.selectionVisible() {
		t.Fatal("clearing hid the selected member")
	}
	press(tui.CharKey('/'))
	board.Input(tui.Event{Kind: tui.EventPaste, Paste: "q\nM"})
	board.Input(tui.Event{Kind: tui.EventPaste, Paste: strings.Repeat("x", 4096)})
	if a.workspace.Query != "q M" || a.quit {
		t.Fatalf("paste changed search or ran a command: %q", a.workspace.Query)
	}
}

func TestScopedWorkspaceOpensSettingsAndCreateThroughBindings(t *testing.T) {
	core := homeTMT(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	board, err := OpenBoard(core, BoardOptions{Squads: []string{"product"}})
	if err != nil {
		t.Fatal(err)
	}
	job, _ := board.Reload()
	board.Apply(job.Run(core))
	board.Draw(170, 50)
	board.Input(tui.KeyInputEvent(tui.CharKey(','), 0))
	if !board.OverlayOpen() || !bufferContains(board.Draw(170, 50), "Squad settings: product") {
		t.Fatal("comma must open the settings rows for the selected squad")
	}
	board.Input(tui.KeyInputEvent(tui.KeyCode{Kind: tui.KeyEsc}, 0))
	board.Input(tui.KeyInputEvent(tui.CharKey('N'), 0))
	if !bufferContains(board.Draw(170, 50), "Squad name") {
		t.Fatal("create-squad binding did not open the reviewed form")
	}
}
