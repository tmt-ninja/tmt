package ops

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestEnterOnARenamedNameSavesTheRenameThroughTheLane(t *testing.T) {
	app := editCase(t, "edit-member-rename", boardLooks()[0].look)
	app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 160, 48)))
	requests := filepath.Join(t.TempDir(), "requests")
	row := `{"id":"` + sceneMember + `","name":"worker","pane":"%old","driverSupport":"full","runningDriver":"codex","location":{"host":"tmux","session":"work"},"resume":{"driver":"codex","session":"thread-worker","model":"gpt-6.1-sol","observedModel":{"model":"gpt-6.1-sol","observedAtMs":100}}}`
	room := app.newMember.edit.target.source
	if room == nil {
		t.Fatal("the scene member is in a squad")
	}
	shown := `{"room":{"id":"` + room.id + `","name":"` + roomName(room.name) + `","revision":` + strconv.FormatUint(room.revision, 10) + `,"retired":false}}`
	core := fakeTMT(t, `case "$1" in
room) printf '%s\n' '`+shown+`' ;;
ls) printf '%s\n' '{"identities":[`+row+`]}' ;;
api) cat >> '`+requests+`'; printf '%s\n' '{"identityId":"`+sceneMember+`","outcome":"applied","name":"worker-two","changed":true}' ;;
*) exit 9 ;;
esac`)
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
	c := app.newMember
	if c.stage != memberStageLaunching {
		t.Fatalf("stage %v notice %v", c.stage, c.notice)
	}
	runJobs(t, app, core)
	raw, _ := os.ReadFile(requests)
	if !strings.Contains(string(raw), `"operation":"identity.rename"`) || !strings.Contains(string(raw), `"name":"worker-two"`) {
		t.Fatalf("request = %s; %v %q %v", raw, c.stage, c.result, *c.notice)
	}
	if c.stage != memberStageResult || c.result != "✓ Applied · Name: worker-two" {
		t.Fatalf("result %v %q notice %v", c.stage, c.result, c.notice)
	}
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	if app.newMember != nil && app.newMember.shown {
		t.Fatal("Esc closes the result")
	}
}
