package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestTheOfflineCaptureOpensTheAskAndAResumeRelaunchesThroughTheLane(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	digest := strings.Repeat("ab", 32)
	requests := filepath.Join(t.TempDir(), "requests")
	// One fake tmt answers both: the capture for `workspace show`, the relaunch for `api`.
	script := `if [ "$1" = workspace ]; then printf '%s\n' '{"version":1,"host":"pty","name":null,"digest":"` + digest +
		`","capturedAtMs":5,"members":[{"identityId":"11111111-1111-4111-8111-111111111111","name":"core-1","cwd":null,"action":"resumable"},{"identityId":"55555555-5555-4555-8555-555555555555","name":"live-1","cwd":null,"action":"live"}]}'; exit 0; fi
cat >> '` + requests + `'; printf '%s\n' '{"identityId":"11111111-1111-4111-8111-111111111111"}'`
	core := fakeTMT(t, script)
	for _, job := range app.StartJobs() {
		app.Apply(job.Run(core))
	}
	d := app.offline.dialog
	if d == nil || len(d.rows) != 1 || d.rows[0].member.name != "core-1" {
		t.Fatalf("dialog = %+v", d)
	}
	// Only the terminal keys are read again.
	if len(app.StartJobs()) != 1 {
		t.Fatal("the capture is read once")
	}
	app.key(plainKey(tui.CharKey('a')))
	if progress := runJobs(t, app, core); len(progress) != 1 || progress[0] != "Resuming offline members…" {
		t.Fatalf("jobs = %q", progress)
	}
	raw, _ := os.ReadFile(requests)
	if !strings.Contains(string(raw), `"operation":"terminal.relaunch"`) || !strings.Contains(string(raw), `"kind":"resume"`) {
		t.Fatalf("request = %s", raw)
	}
	if app.offline.dialog.rows[0].now != rowDone {
		t.Fatalf("row = %+v", app.offline.dialog.rows[0])
	}
}
