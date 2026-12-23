package workspace

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// A running member is never saved as an empty pane (#8844): not after the board
// renamed it, which leaves the older name in its pane, and not when its pane
// lost the marker. A member that no snapshot holds is named by the list.
func TestWorkspaceCaptureKeepsARenamedOrUnmarkedMemberAndNamesAnUnsavedOne(t *testing.T) {
	withRestoreWorld(t, func(t *testing.T, w *restoreWorld) {
		var bound struct{ ID string }
		w.nameCaptured(restoreRun{}, &bound, "First Name")
		saved := func(label string) map[string]any {
			t.Helper()
			resetCaptureAttempt(t, filepath.Dir(w.snapshotPath()))
			report, err := w.captureAPI(w.ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, pane := range asMaps(w.readSnapshot()["panes"]) {
				if pane["id"] == w.pane {
					if identity, _ := pane["identity"].(map[string]any); identity["id"] == bound.ID {
						return identity
					}
				}
			}
			t.Fatalf("%s: the member is saved as an empty pane; capture %v", label, report)
			return nil
		}

		rename := fmt.Sprintf(`{"version":1,"operation":"identity.rename","input":{"identityId":%q,"expectedName":"First Name","name":"Second Name"}}`, bound.ID)
		res, err := clitest.RunSpec(w.ctx, ports.ProcessSpec{Path: w.rt.executable, Args: []string{"api"}, Dir: w.workspace,
			Env: w.env(restoreRun{outside: true}), Stdin: []byte(rename), Timeout: 5 * time.Second, MaxOut: 1 << 20})
		if err != nil || res.ExitCode != 0 || !strings.Contains(string(res.Stdout), `"applied"`) {
			t.Fatalf("rename: %v %d %s%s", err, res.ExitCode, res.Stdout, res.Stderr)
		}
		if marker := w.tmux("show-options", "-p", "-qv", "-t", w.pane, w.option("agent")); !strings.Contains(marker, "First Name") {
			t.Fatalf("the pane no longer has the older name, so this proves nothing: %s", marker)
		}
		if identity := saved("after a rename on the board"); identity["name"] != "Second Name" || identity["unverified"] != nil {
			t.Fatalf("saved %v", identity)
		}

		w.tmux("set-option", "-pu", "-t", w.pane, w.option("agent"))
		if identity := saved("without its marker"); identity["name"] != "Second Name" || identity["unverified"] != "pane_marker" {
			t.Fatalf("saved %v", identity)
		}

		w.exec("UPDATE bindings SET runtime_state='running' WHERE identity_id=?", bound.ID)
		list := func(args ...string) string {
			t.Helper()
			res := w.run(restoreRun{outside: true}, append([]string{"workspace", "ls", "--socket", w.socket}, args...)...)
			w.requireOK(res, "workspace ls")
			return string(res.Stdout)
		}
		if text := list(); strings.Contains(text, "does not bring back") {
			t.Fatalf("a saved member is reported missing:\n%s", text)
		}
		if err := os.RemoveAll(filepath.Join(w.globalDir, "workspace")); err != nil {
			t.Fatal(err)
		}
		if text := list(); !strings.Contains(text, "Second Name (tmux): this host has no snapshot; it has no session to resume") {
			t.Fatalf("the unsaved member is not named:\n%s", text)
		}
		var listed struct {
			Unsaved []UnsavedMember `json:"unsaved"`
		}
		if err := json.Unmarshal([]byte(list("--json")), &listed); err != nil || len(listed.Unsaved) != 1 ||
			listed.Unsaved[0] != (UnsavedMember{Name: "Second Name", Host: "tmux", Reason: "no_snapshot"}) {
			t.Fatalf("unsaved = %+v, %v", listed.Unsaved, err)
		}
	})
}
