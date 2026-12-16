package ops

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A reload reads the rooms, the config and the inbox through board API
// requests; it starts no `tmt room list`, `tmt config show` or `tmt inbox`
// process (#7784). The member listing stays `tmt ls` until board.members
// carries the host and session evidence ls has (#7868).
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
ls) printf '%s\n' '{"identities":[` + identity + `]}' ;;
api) input=$(cat)
  case "$input" in
  *rooms.roster*) printf '%s\n' '{"room":` + room + `,"members":[{"id":"` + sceneMember + `","name":"worker","lifetime":"saved","status":null,"metadata":{}}]}' ;;
  *user.identity*) printf '%s\n' '{"identityId":"33333333-3333-4333-8333-333333333333","name":"Owner"}' ;;
  *board.config*) printf '%s\n' '{"paths":{"global":"` + filepath.Join(root, "config.toml") + `"}}' ;;
  *board.rooms*) printf '%s\n' '{"rooms":[` + room + `]}' ;;
  *board.inbox*) printf '%s\n' '{"identity":{"id":"33333333-3333-4333-8333-333333333333"},"items":[],"more":false}' ;;
  *) printf '%s\n' '{}' ;;
  esac ;;
*) exit 9 ;;
esac
`
	writeRawExecutable(t, program, script)
	core := &Core{executable: program}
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
	core = &Core{executable: changed}
	reload()
	if a.rosterGen == rosterGen || a.references.generation == namesGen || a.references.agents[sceneMember].name != "renamed" ||
		!slices.ContainsFunc(a.rows(), func(row OpsTreeRow) bool { return row.Title == "renamed" }) {
		t.Fatal("the changed listing did not reach the tree and inventory")
	}
	raw, _ := os.ReadFile(log)
	started := strings.Fields(string(raw))
	for _, forbidden := range []string{"room", "config", "inbox"} {
		if slices.Contains(started, forbidden) {
			t.Fatalf("the reload started tmt %s (started %v)", forbidden, started)
		}
	}
}
