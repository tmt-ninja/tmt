package ops

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The board fixture (board/app/workspace/tests.rs board()) and its scenes.

const (
	sceneRoom   = "11111111-1111-4111-8111-111111111111"
	sceneMember = "22222222-2222-4222-8222-222222222222"
)

func sceneBoard(t *testing.T, look Look) *boardApp {
	t.Helper()
	room := sceneRoom
	working := "working"
	roster := OpsRoster{
		Members: map[string]*OpsMember{sceneMember: {ID: sceneMember, Name: "worker", State: &working, Presence: ptr(true),
			Activity: ObservedActivity{Phase: PhaseWorking}}},
		Squads: []OpsSquad{{RoomID: room, Name: "product", Members: []string{sceneMember},
			MemberStates: map[string]OpsMembershipState{sceneMember: {State: &working}}, Observation: ObservationComplete}},
		MembershipComplete: true,
		Observation:        ObservationComplete,
	}
	object := func(text string) *Object {
		value, err := Decode([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		return value.(*Object)
	}
	snapshot := OpsWorkspaceSnapshot{Roster: roster, Rows: map[OpsTarget]*Object{
		poolTarget():                     object(`{"name":"Common pool","kind":"pool"}`),
		squadTarget(room):                object(`{"name":"product","roomId":"` + room + `","revision":2,"memberIds":["` + sceneMember + `"]}`),
		memberTarget(&room, sceneMember): object(`{"id":"` + sceneMember + `","name":"worker","state":"working","presence":"active","pane":{"location":{"host":"tmux"}}}`),
	}}
	path := filepath.Join(t.TempDir(), "ops.toml")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	config, err := ReadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := snapshot.configure(config); err != nil {
		t.Fatal(err)
	}
	snapshot.SquadLooks = map[string]Look{room: look}
	selected := memberTarget(&room, sceneMember)
	return &boardApp{
		view:      &boardView{home: &boardHome{workspace: snapshot}, me: ptr("Owner"), meID: ptr("33333333-3333-4333-8333-333333333333")},
		tab:       TabAgents,
		workspace: OpsWorkspace{Selected: &selected, Expanded: map[string]bool{room: true}},
		look:      look,
		chart:     newUsageChart(),
		scrolls:   scrollOffsets{},
		follow:    true,
		driver:    "tmux",
		nowMS:     1_791_600_000_000,
	}
}

// sceneCase is capture_case for the scenes ported so far.
func sceneCase(t *testing.T, scene string, look Look) *boardApp {
	app := sceneBoard(t, look)
	home := app.view.home
	switch scene {
	case "overview":
	case "empty":
		home.workspace.Roster.Members = map[string]*OpsMember{}
		home.workspace.Roster.Squads = nil
		for target := range home.workspace.Rows {
			if target != poolTarget() {
				delete(home.workspace.Rows, target)
			}
		}
		pool := poolTarget()
		app.workspace.Selected = &pool
	default:
		t.Fatalf("scene %s is not ported", scene)
	}
	home.workspace.ShellCounts = home.workspace.Roster.counts(nil)
	return app
}

func TestWorkspaceShellRowsMatchTheNativeBoard(t *testing.T) {
	for _, look := range boardLooks() {
		for _, scene := range []string{"empty", "overview"} {
			for _, width := range []uint16{160, 100, 80, 60} {
				for _, height := range []uint16{36, 8} {
					app := sceneCase(t, scene, look.look)
					buffer := tui.EmptyBuffer(tui.NewRect(0, 0, width, height))
					app.renderFrame(buffer)
					_, _, body, _ := workspaceBands(buffer.Area)
					rows := []int{0, 1, int(height) - 1}
					if layout, ok := app.agentsBody(body); ok && layout.column == body {
						end := layout.usage.Bottom()
						// The overview list shares its column with the composer and its
						// member pane (S5).
						if scene == "empty" {
							end = body.Bottom()
						}
						for y := layout.usage.Y; y < end; y++ {
							rows = append(rows, int(y))
						}
					}
					assertFrameRows(t, scene, look.name, buffer, rows...)
				}
			}
		}
	}
}

func TestEmptySceneFramesMatchTheNativeBoard(t *testing.T) {
	for _, look := range boardLooks() {
		for _, width := range []uint16{160, 100, 80, 60} {
			for _, height := range []uint16{36, 8} {
				app := sceneCase(t, "empty", look.look)
				buffer := tui.EmptyBuffer(tui.NewRect(0, 0, width, height))
				app.renderFrame(buffer)
				assertFrame(t, "empty", look.name, buffer)
			}
		}
	}
}
