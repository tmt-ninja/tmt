package cli

import (
	"maps"
	"testing"
)

// The person is the identity holding user=true, whatever it is called: here
// an agent has taken the login name the person was first resolved under.
func TestListMarksThePersonByItsMetadataEntryNotItsName(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		reply := w.api("user.identity", map[string]any{}, "")
		login, _ := reply.body["name"].(string)
		id, _ := reply.body["identityId"].(string)
		if reply.status != 0 || login == "" || id == "" {
			t.Fatalf("user.identity %+v", reply)
		}
		w.jsonCommand("identity", "mv", login, "captain")
		w.createdIdentity(login)

		marks := map[string]any{}
		for _, item := range w.jsonCommand("list")["identities"].([]any) {
			row := item.(map[string]any)
			mark, present := row["person"]
			if !present {
				mark = "absent"
			}
			marks[row["name"].(string)] = mark
		}
		if want := (map[string]any{"captain": true, login: "absent"}); !maps.Equal(marks, want) {
			t.Fatalf("person marks %v, want %v", marks, want)
		}
		w.requireOutput([]string{"ls", "--all"}, "captain", login)
	})
}
