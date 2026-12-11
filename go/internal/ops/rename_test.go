package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newRenameFixture(t *testing.T, writeError string) (string, *Core, *Config) {
	root := t.TempDir()
	path := filepath.Join(root, "ops.toml")
	os.WriteFile(path, []byte("# squads\n[squad.old]\nlayout = \"team\"\n\n[squad.old.states]\nx = 1\n"), 0o600)
	config, err := ReadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	write := `printf '{"id":"` + departRoom + `","name":"squad-new-name","retired":false,"revision":4,"memberIds":["` + departWorker + `"]}\n'`
	if writeError != "" {
		write = `printf '%s\n' '{"error":{"code":"` + writeError + `","message":"Core refused."}}'; exit 1`
	}
	core := fakeTMT(t, `root=`+root+`
printf '%s\n' "$*" >> "$root/calls"
case "$1:$2" in
  room:show)
    [ "$3" = `+departRoom+` ] || { printf '%s\n' '{"error":{"code":"ROOM_NOT_FOUND","message":"no room"}}'; exit 1; }
    printf '{"room":{"id":"%s","name":"squad-old","retired":false,"revision":3,"memberIds":["%s"]}}\n' "`+departRoom+`" "`+departWorker+`" ;;
  identity:meta) printf '{"metadata":{"squad.old.state":"working","task":"kept"}}\n' ;;
  whoami:*) printf '%s\n' '{"error":{"code":"PANE_NOT_FOUND","message":"no pane"}}'; exit 1 ;;
  api:*)
    input=$(cat)
    printf '%s\n' "$input" >> "$root/calls"
    case "$input" in
      *'"storage.root"'*) printf '{"dataRoot":"%s"}\n' "$root/data" ;;
      *'"user.identity"'*) printf '%s\n' '{"error":{"code":"USER_NAME_UNAVAILABLE","message":"none"}}'; exit 1 ;;
      *'"rooms.write"'*) `+write+` ;;
      *'"identity.meta.apply"'*) printf '{"identityId":"%s","changed":true}\n' "`+departWorker+`" ;;
      *) exit 2 ;;
    esac ;;
  *) exit 2 ;;
esac`)
	return root, core, config
}

func TestRenameMovesRoomFieldsAndSettings(t *testing.T) {
	root, core, config := newRenameFixture(t, "")
	request := RenameRequest{RoomID: departRoom, Old: "old", New: "new-name"}
	outcome, err := RenameSquad(core, config, request)
	if err != nil || !outcome.Complete {
		t.Fatal(err, Encode(outcome.Document))
	}
	if text := membershipText("rename", outcome.Document, plain); text != "✓ Renamed squad old to new-name (room "+departRoom+")\n" {
		t.Fatalf("%q", text)
	}
	if body, _ := os.ReadFile(filepath.Join(root, "ops.toml")); string(body) != "# squads\n[squad.new-name]\nlayout = \"team\"\n\n[squad.new-name.states]\nx = 1\n" {
		t.Fatalf("%q", body)
	}
	calls, _ := os.ReadFile(filepath.Join(root, "calls"))
	for _, want := range []string{
		`"operation":"rooms.write","input":{"roomId":"` + departRoom + `","room":{"expectedRevision":3,"name":"squad-new-name","memberIds":["` + departWorker + `"]}},"originator":"anonymous"`,
		`"changes":[{"key":"squad.old.state","expect":{"value":"working"},"then":"remove"},{"key":"squad.new-name.state","expect":"absent","then":{"set":"working"}}]`,
	} {
		if !strings.Contains(string(calls), want) {
			t.Fatalf("missing %s in\n%s", want, calls)
		}
	}
	journal, _ := os.ReadFile(filepath.Join(root, "data", "ops", "renames", departRoom+".json"))
	if !strings.Contains(string(journal), `"configScope":"layout = \"team\"\n","complete":true`) {
		t.Fatalf("%s", journal)
	}
}

func TestARefusedRoomWriteCancelsAndAnIncompleteRenameNeedsRepair(t *testing.T) {
	root, core, config := newRenameFixture(t, "ROOM_REVISION_CONFLICT")
	request := RenameRequest{RoomID: departRoom, Old: "old", New: "new-name"}
	if _, err := RenameSquad(core, config, request); err == nil || err.Code != "ROOM_REVISION_CONFLICT" {
		t.Fatal(err)
	}
	journal, _ := os.ReadFile(filepath.Join(root, "data", "ops", "renames", departRoom+".json"))
	if !strings.HasSuffix(string(journal), `"complete":true,"cancelled":true}`) {
		t.Fatalf("%s", journal)
	}
	root, core, config = newRenameFixture(t, "STORAGE_UNAVAILABLE")
	outcome, err := RenameSquad(core, config, request)
	if err != nil || outcome.Complete || Encode(Path(outcome.Document, "roomStatus")) != `"Unknown"` {
		t.Fatal(err, Encode(outcome.Document))
	}
	failures := membershipFailures("rename", outcome.Document)
	if len(failures) != 1 || failures[0][1] != "tmt ops squad rename old new-name --room-id "+departRoom+" --repair" {
		t.Fatal(failures)
	}
	_, err = RenameSquad(core, config, request)
	if err == nil || err.Code != "SQUAD_RENAME_PENDING" {
		t.Fatal(err)
	}
	if body, _ := os.ReadFile(filepath.Join(root, "ops.toml")); !strings.Contains(string(body), "[squad.old]") {
		t.Fatal("settings moved before the room")
	}
}
