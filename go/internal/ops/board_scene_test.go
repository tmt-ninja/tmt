package ops

import (
	"fmt"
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

// populatedBoard is populated_board: squads with agents dealt round robin.
func populatedBoard(t *testing.T, look Look, squads, agents int) *boardApp {
	app := sceneBoard(t, look)
	workspace := &app.view.home.workspace
	workspace.Roster.Members = map[string]*OpsMember{}
	workspace.Roster.Squads = nil
	for target := range workspace.Rows {
		if target != poolTarget() {
			delete(workspace.Rows, target)
		}
	}
	workspace.SquadLooks = map[string]Look{}
	for ordinal := range squads {
		id, name := fmt.Sprintf("55555555-5555-4555-8555-%012d", ordinal), fmt.Sprintf("squad-%02d", ordinal)
		row, _ := Decode([]byte(fmt.Sprintf(`{"name":%q,"roomId":%q,"revision":1}`, name, id)))
		workspace.Rows[squadTarget(id)] = row.(*Object)
		workspace.Roster.Squads = append(workspace.Roster.Squads, OpsSquad{RoomID: id, Name: name, MemberStates: map[string]OpsMembershipState{}, Observation: ObservationComplete})
	}
	for ordinal := range agents {
		id, name := fmt.Sprintf("66666666-6666-4666-8666-%012d", ordinal), fmt.Sprintf("agent-%05d", ordinal)
		state, phase := "working", PhaseWorking
		if ordinal == 0 {
			state, phase = "blocked", PhaseIdle
		}
		workspace.Roster.Members[id] = &OpsMember{ID: id, Name: name, State: ptr(state), Presence: ptr(true), Activity: ObservedActivity{Phase: phase}}
		var room *string
		if squads > 0 {
			squad := &workspace.Roster.Squads[ordinal%squads]
			squad.Members = append(squad.Members, id)
			squad.MemberStates[id] = OpsMembershipState{State: ptr(state)}
			if ordinal < squads {
				squad.Lead = ptr(id)
			}
			room = &squad.RoomID
		}
		row, _ := Decode([]byte(fmt.Sprintf(`{"id":%q,"name":%q,"state":%q,"task":"Bounded observed task","presence":"active"}`, id, name, state)))
		workspace.Rows[memberTarget(room, id)] = row.(*Object)
	}
	app.workspace.Expanded = map[string]bool{}
	for _, squad := range workspace.Roster.Squads {
		app.workspace.Expanded[squad.RoomID] = true
		workspace.SquadLooks[squad.RoomID] = look
	}
	app.workspace.PoolExpanded = true
	pool := poolTarget()
	app.workspace.Selected = &pool
	return app
}

// sceneCase is capture_case for the scenes ported so far.
func sceneCase(t *testing.T, scene string, look Look) *boardApp {
	var app *boardApp
	switch scene {
	case "squads-eight":
		app = populatedBoard(t, look, 8, 150)
	case "squads-thirty-six":
		app = populatedBoard(t, look, 36, 150)
	case "hidden-group", "hidden-group-open", "scope-agents":
		// visibility_capture_case: the first of three squads is hidden.
		app = populatedBoard(t, look, 3, 4)
		snapshot := &app.view.home.workspace
		preferences := snapshot.Preferences
		preferences.Hidden = map[string]bool{snapshot.Roster.Squads[0].RoomID: true}
		snapshot.setPreferences(preferences)
		snapshot.ShellCounts = snapshot.Roster.counts(nil)
		hidden := OpsTarget{Kind: TargetHidden}
		app.workspace.Selected = &hidden
		switch scene {
		case "hidden-group-open":
			app.workspace.Visibility.RevealHidden = true
		case "scope-agents":
			room := snapshot.Roster.Squads[1].RoomID
			app.workspace.Visibility.Scope = []string{room}
			squad := squadTarget(room)
			app.workspace.Selected = &squad
		}
		return app
	default:
		app = sceneBoard(t, look)
	}
	home := app.view.home
	switch scene {
	case "squads-eight", "squads-thirty-six":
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

func TestSceneFramesMatchTheNativeBoard(t *testing.T) {
	for _, scene := range []string{"empty", "squads-eight", "squads-thirty-six", "hidden-group", "hidden-group-open", "scope-agents"} {
		for _, look := range boardLooks() {
			for _, size := range oracleSizes(t, scene, look.name) {
				app := sceneCase(t, scene, look.look)
				buffer := tui.EmptyBuffer(tui.NewRect(0, 0, size[0], size[1]))
				app.renderFrame(buffer)
				assertFrame(t, scene, look.name, buffer)
			}
		}
	}
}

// oracleSizes are the recorded sizes of a scene in a look.
func oracleSizes(t *testing.T, state, look string) [][2]uint16 {
	t.Helper()
	oracle, err := loadBoardOracle()
	if err != nil {
		t.Fatal(err)
	}
	var sizes [][2]uint16
	for width := uint16(1); width <= 400; width++ {
		for height := uint16(1); height <= 200; height++ {
			if _, ok := oracle.frames[oracleKey(state, look, width, height)]; ok {
				sizes = append(sizes, [2]uint16{width, height})
			}
		}
	}
	if len(sizes) == 0 {
		t.Fatalf("no recorded %s frames in %s", state, look)
	}
	return sizes
}
