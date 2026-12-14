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
