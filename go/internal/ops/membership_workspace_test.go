package ops

import "testing"

func TestAReviewedRoomThatChangedIsNotWritten(t *testing.T) {
	core := fakeTMT(t, `printf '%s\n' '{"room":{"id":"r1","name":"squad-core","revision":4,"retired":false}}'`)
	member := "m1"
	_, err := applyWorkspace(core, nil, &workspaceOperation{kind: "remove", room: &roomTarget{"r1", "core", 3}, member: &member}, nil)
	if err == nil || err.Code != "ROOM_REVISION_CONFLICT" || err.Message != "The displayed squad changed; close and refresh before applying." {
		t.Fatalf("err = %v", err)
	}
}

func TestCreatingASquadThatExistsChangesNothing(t *testing.T) {
	core := fakeTMT(t, `case "$1 $2" in
"room show") printf '%s\n' '{"room":{"id":"r1","name":"squad-core","revision":1,"retired":false}}' ;;
*) exit 9 ;;
esac`)
	config, cerr := ReadConfig(t.TempDir() + "/missing")
	if cerr != nil {
		t.Fatal(cerr)
	}
	_, err := applyWorkspace(core, config, &workspaceOperation{kind: "create", name: "core"}, nil)
	if err == nil || err.Code != "SQUAD_ALREADY_EXISTS" {
		t.Fatalf("err = %v", err)
	}
}
