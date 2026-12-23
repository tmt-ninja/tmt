//go:build darwin || linux

package operations

import (
	"context"
	"encoding/json/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// A real Core creates the person on the browser's first send. The agent list
// then still offers exactly the agents, one of which has the person's name.
func TestAgentsListLeavesOutThePersonAfterAFirstSend(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	tmt, err := clitest.CachedBuild(ctx, "../../../../cmd/tmt")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	executable := filepath.Join(root, "tmt")
	if err := clitest.LinkScript(executable, "#!/bin/sh\nexport HOME='"+root+"' TMT_HOME='"+root+"/native' TMT_GO_HOME='"+root+"/go'\nexec '"+tmt+"' \"$@\"\n"); err != nil {
		t.Fatal(err)
	}
	run := func(env []string, args ...string) map[string]any {
		t.Helper()
		cmd := exec.CommandContext(ctx, executable, append(args, "--json")...)
		cmd.Dir, cmd.Env = root, append(append(os.Environ(), "PATH="+clitest.ToolPath), env...)
		output, err := clitest.Output(cmd)
		var document map[string]any
		if err != nil || json.Unmarshal(output, &document) != nil {
			t.Fatalf("%v: %v %s", args, err, output)
		}
		return document
	}
	server := tmuxtest.Start(t)
	pane := strings.Fields(server.Run("display-message", "-p", "#{pid} #{pane_id}"))
	run(nil, "config", "set", "user.name", "Ada", "--global")
	run([]string{"TMUX=" + server.Socket + "," + pane[0] + ",0", "TMUX_PANE=" + pane[1]}, "name", "Ada", "-s")
	reviewer := path(run(nil, "identity", "create", "Reviewer"), "identity", "id").(string)

	// Core admits a device's send only from the door that serves its own data root.
	if err := remotestore.WithDoor(ctx, filepath.Join(root, "go"), nil, func(store *remotestore.Store, _ remotestore.MachineKey, lease *os.File) error {
		core, err := CoreAt(executable)
		if err != nil {
			return err
		}
		door := newOwnerDoor(t, doorOptions{kind: "browser", store: store})
		operations := New(core.Serving(invoke.LaunchOptions{Lifetime: lease}), never, 65536, nil)
		session := door.open()
		offered := func(sequence int) {
			t.Helper()
			var names []string
			for _, row := range door.append(operations, door.wire(session, sequence, "agents.list", []byte("{}")))["identities"].([]any) {
				names = append(names, path(row, "name").(string))
				if has(row.(map[string]any), "person") {
					t.Fatalf("Core's mark was forwarded: %v", row)
				}
			}
			if !slices.Equal(names, []string{"Ada", "Reviewer"}) {
				t.Errorf("offered agents = %q", names)
			}
		}
		offered(1)
		sent := door.append(operations, door.sendWire(session, 2, remoteprotocol.NewID(), reviewer, "first send"))
		if sent["state"] != "accepted" || path(sent, "identity", "name") != "Ada-user" {
			t.Fatalf("first send = %v", sent)
		}
		offered(3)
		run(nil, "rename", "Ada-user", "Grace")
		offered(4)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// Only Core's exact mark leaves a row out. A list without it, from an older
// Core, stays whole, and an explicit grant of the person does not offer them.
func TestAgentsListLeavesOutOnlyMarkedRows(t *testing.T) {
	marked, plain := remoteprotocol.NewID(), remoteprotocol.NewID()
	door := newOwnerDoor(t, doorOptions{agents: sortedIDs(marked, plain)})
	session := door.open()
	for index, row := range []struct {
		mark    string
		offered int
	}{{"", 2}, {`,"person":false`, 2}, {`,"person":null`, 2}, {`,"person":"true"`, 2}, {`,"person":true`, 1}} {
		core := newCoreFixture(t)
		core.write("agents", `{"identities":[{"id":"`+marked+`","name":"Ada","presence":"offline"`+row.mark+`},{"id":"`+plain+`","name":"Ada","presence":"active"}]}`)
		rows := door.append(core.operations(), door.wire(session, index+1, "agents.list", []byte("{}")))["identities"].([]any)
		if len(rows) != row.offered || path(rows[len(rows)-1], "id") != plain {
			t.Fatalf("mark %q: %v", row.mark, rows)
		}
	}
}
