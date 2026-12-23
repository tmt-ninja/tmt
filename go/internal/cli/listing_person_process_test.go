package cli

import (
	"database/sql"
	"os/user"
	"path/filepath"
	"testing"
)

// The person is marked by the stored metadata entry, never by a name: an agent
// that holds the login name stays an ordinary row beside them.
func TestPersonMarkedListingProcess(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		account, err := user.Current()
		if err != nil {
			t.Fatal(err)
		}
		agent := w.createIdentity(account.Username)
		db, err := sql.Open("sqlite", w.database+"?_pragma=foreign_keys(1)")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		// A recorded pane makes the name an agent's, so the person goes beside it.
		if _, err := db.ExecContext(w.ctx, `INSERT INTO bindings(id,identity_id,transport,pane_id,server_id,socket_path,
			server_pid,server_start_time,pane_pid,bound_at,last_verified_at,runtime_state)
			VALUES('ba7df390-63bb-41b5-ad6f-25f403780080',?1,'tmux','%1','server',?2,10,'start',11,'1','1','unknown')`,
			agent, filepath.Join(w.sandbox, "absent.sock")); err != nil {
			t.Fatal(err)
		}
		reply := w.api("user.identity", map[string]any{}, "")
		person, ok := reply.body["identityId"].(string)
		if reply.status != 0 || !ok || person == agent || reply.body["name"] != account.Username+"-user" {
			t.Fatalf("person %+v", reply)
		}
		for _, args := range [][]string{{"ls"}, {"list", "--saved"}} {
			marks := map[string]any{}
			for _, row := range w.jsonCommand(args...)["identities"].([]any) {
				row := row.(map[string]any)
				mark, present := row["person"]
				if !present {
					mark = "absent"
				}
				marks[row["id"].(string)] = mark
			}
			requireJSONEqual(t, "person marks", marks, map[string]any{agent: "absent", person: true})
		}
	})
}
