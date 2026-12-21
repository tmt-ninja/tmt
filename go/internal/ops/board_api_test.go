package ops

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The read lane reloads rooms, config, members and inbox through its
// board API session without launching separate commands (#7784).
func TestReloadReadsThroughTheBoardAPIWithoutStartingProcesses(t *testing.T) {
	root := t.TempDir()
	log := filepath.Join(root, "argv")
	room := `{"id":"` + sceneRoom + `","name":"squad-product","revision":2,"retired":false,"memberIds":["` + sceneMember + `"]}`
	identity := `{"id":"` + sceneMember + `","name":"worker","lifetime":"saved","presence":"active","state":"working"}`
	program := filepath.Join(root, "tmt")
	script := `printf '%s\n' "$1" >> "` + log + `"
case "$1" in
room) printf '%s\n' '{"rooms":[` + room + `]}' ;;
config) printf '%s\n' '{"paths":{"global":"` + filepath.Join(root, "config.toml") + `"}}' ;;
api) while read -r input || [ -n "$input" ]; do
  case "$input" in
  *board.members*) echo "members:$2" >> "` + log + `"; printf '%s\n' '{"identities":[` + identity + `]}' ;;
  *rooms.roster*) printf '%s\n' '{"room":` + room + `,"members":[{"id":"` + sceneMember + `","name":"worker","lifetime":"saved","status":null,"metadata":{}}]}' ;;
  *user.identity*) printf '%s\n' '{"identityId":"33333333-3333-4333-8333-333333333333","name":"Owner"}' ;;
  *board.config*) printf '%s\n' '{"paths":{"global":"` + filepath.Join(root, "config.toml") + `"}}' ;;
  *board.rooms*) printf '%s\n' '{"rooms":[` + room + `]}' ;;
  *board.inbox*) printf '%s\n' '{"identity":{"id":"33333333-3333-4333-8333-333333333333"},"items":[],"more":false}' ;;
  *) printf '%s\n' '{}' ;;
  esac
  done ;;
*) exit 9 ;;
esac
`
	writeRawExecutable(t, program, script)
	reader := func(path string) *Core {
		core := (&Core{executable: path}).BoardReader()
		t.Cleanup(func() {
			if err := core.CloseReader(); err != nil {
				t.Error(err)
			}
		})
		return core
	}
	core := reader(program)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	board, err := OpenBoard(core, BoardOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(log); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	job, ok := board.Reload()
	if !ok {
		t.Fatal("the first reload is due")
	}
	board.Apply(job.Run(core))
	if board.app.err != nil {
		t.Fatalf("load failed: %s", *board.app.err)
	}
	if references := board.app.references; references.err != nil || len(references.agents) != 1 {
		t.Fatalf("the listing did not reach the board: %+v", references)
	}
	a := board.app
	a.workspace.Expanded = map[string]bool{sceneRoom: true}
	board.Draw(200, 60)
	rosterGen, namesGen := a.rosterGen, a.references.generation
	original := a.tree.rows
	if len(original) == 0 || rosterGen == 0 {
		t.Fatal("no initial tree")
	}
	reload := func() {
		t.Helper()
		job, ok := board.Reload()
		if !ok {
			t.Fatal("reload unavailable")
		}
		board.Apply(job.Run(core))
		if a.err != nil {
			t.Fatal(*a.err)
		}
		board.Draw(200, 60)
	}
	reload()
	if a.rosterGen != rosterGen || a.references.generation != namesGen || &original[0] != &a.tree.rows[0] {
		t.Fatal("an identical answer discarded the projected roster or resolved names")
	}
	changed := filepath.Join(root, "renamed-tmt")
	writeRawExecutable(t, changed, strings.ReplaceAll(script, "worker", "renamed"))
	core = reader(changed)
	reload()
	if a.rosterGen == rosterGen || a.references.generation == namesGen || a.references.agents[sceneMember].name != "renamed" ||
		!slices.ContainsFunc(a.rows(), func(row OpsTreeRow) bool { return row.Title == "renamed" }) {
		t.Fatal("the changed listing did not reach the tree and inventory")
	}
	raw, _ := os.ReadFile(log)
	started := strings.Fields(string(raw))
	if strings.Count(string(raw), "members:--session\n") != 3 {
		t.Fatalf("expected one board.members per reload on the read lane: %v", started)
	}
	for _, forbidden := range []string{"room", "config", "inbox", "ls"} {
		if slices.Contains(started, forbidden) {
			t.Fatalf("the reload started tmt %s (started %v)", forbidden, started)
		}
	}
}

// oldCore is a Core from before the board API (5.0.0-alpha.821): it lists
// no board.* operation and refuses one as API_INPUT_INVALID.
func oldCore(t *testing.T) *Core {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tmt")
	writeRawExecutable(t, path, `case "$1" in
--version) echo 5.0.0-alpha.821 ;;
api) read -r request; case "$request" in
  *capabilities*) printf '%s\n' '{"version":1,"operations":["digest.rhythm","requests.list"]}' ;;
  *) printf '%s\n' '{"error":{"code":"API_INPUT_INVALID","message":"Invalid operation, fields or bounded input."}}'; exit 1 ;;
  esac ;;
*) exit 9 ;;
esac
`)
	return &Core{executable: path}
}

// A Core without the board API is named with its version and the upgrade,
// both up front and when a squad command meets its refusal, instead of
// Core's bare "Invalid operation".
func TestACoreWithoutTheBoardAPINamesItsVersionAndTheUpgrade(t *testing.T) {
	core := oldCore(t)
	for name, err := range map[string]*SquadError{
		"RequireBoardAPI": RequireBoardAPI(core),
		"ListSquads":      func() *SquadError { _, err := ListSquads(core); return err }(),
	} {
		if err == nil || err.Code != "SQUAD_CORE_TOO_OLD" {
			t.Fatalf("%s: %v", name, err)
		}
		what, hint := err.human()
		if !strings.Contains(what, "tmt 5.0.0-alpha.821 is too old for Ops") ||
			!strings.Contains(what, "board.config, board.rooms, board.inbox, board.members") || hint != "Run: tmt upgrade --channel alpha" {
			t.Fatalf("%s: %q / %q", name, what, hint)
		}
	}
}

// A Core with the board API passes, and its other refusals stay as they are.
func TestACoreWithTheBoardAPIKeepsItsOwnRefusals(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tmt")
	writeRawExecutable(t, path, `case "$1" in
api) read -r request; case "$request" in
  *capabilities*) printf '%s\n' '{"version":1,"operations":["board.config","board.rooms","board.inbox","board.members"]}' ;;
  *) printf '%s\n' '{"error":{"code":"API_INPUT_INVALID","message":"Invalid operation, fields or bounded input."}}'; exit 1 ;;
  esac ;;
*) exit 9 ;;
esac
`)
	core := &Core{executable: path}
	if err := RequireBoardAPI(core); err != nil {
		t.Fatal(err)
	}
	if _, err := ListSquads(core); err == nil || err.Code != "API_INPUT_INVALID" {
		t.Fatalf("a bad board request on a current Core became %v", err)
	}
}
