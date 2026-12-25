package ops

import (
	"fmt"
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

// editWorld is the open Edit of worker beside a Core whose list, launch
// settings and names change while the form is open.
type editWorld struct {
	app  *boardApp
	core *Core
	dir  string
}

const editWorldRow = `{"id":"` + sceneMember + `","name":"%s","pane":"%%old","driverSupport":"full","runningDriver":"codex","location":{"host":"tmux","session":"work"},"resume":{"driver":"codex","session":"%s","model":"%s"}}`

func newEditWorld(t *testing.T) *editWorld {
	t.Helper()
	app := editCase(t, "edit-member-form", boardLooks()[0].look)
	app.TakeJobs() // The first load, which the case answered itself.
	w := &editWorld{app: app, dir: t.TempDir()}
	app.references = w.list(t, "worker", "thread-worker", "gpt-6.1-sol")
	app.newMember.edit.target.observation = app.references.agents[sceneMember].parameters
	room := app.newMember.edit.target.source
	w.put(t, "room", `{"room":{"id":"`+room.id+`","name":"`+roomName(room.name)+`","revision":`+strconv.FormatUint(room.revision, 10)+`,"retired":false}}`)
	w.put(t, "renamed", `{"identityId":"`+sceneMember+`","outcome":"applied","name":"worker-two","changed":true}`)
	w.core = fakeTMT(t, `cd '`+w.dir+`'
case "$1 $2" in
"room show") cat room ;;
"host templates") printf '%s\n' '{"version":1,"hosts":[{"host":"tmux","state":"builtin","launch":{"argv":["host","{session}","{command}"],"placeholders":["session","command"]}}]}' ;;
"config "*) printf '%s\n' '{"paths":{"global":"`+w.dir+`/config.toml"}}' ;;
"ls "*) cat ls ;;
"resume "*) printf '%s\n' '{"identity":"`+sceneMember+`","launch":{"executable":"codex","effort":"medium","associated":true},"remembered":["codex"]}' ;;
"api "*) request=$(cat); case "$request" in *identity.rename*) printf '%s\n' "$request" >> requests; cat renamed ;; *) printf '%s\n' '{"drivers":[]}' ;; esac ;;
*) exit 9 ;;
esac`)
	return w
}

func (w *editWorld) put(t *testing.T, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(w.dir, name), []byte(body+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// list makes the member what Core lists now, and is the board's next read of it.
func (w *editWorld) list(t *testing.T, name, session, model string) boardInventory {
	t.Helper()
	document := `{"identities":[` + fmt.Sprintf(editWorldRow, name, session, model) + `]}`
	w.put(t, "ls", document)
	listed, err := Decode([]byte(document))
	if err != nil {
		t.Fatal(err)
	}
	return inventoryFromListed(listed.(*Object))
}

func (w *editWorld) requests() string {
	raw, _ := os.ReadFile(filepath.Join(w.dir, "requests"))
	return string(raw)
}

func (w *editWorld) save(t *testing.T) {
	t.Helper()
	c := w.app.newMember
	screenOf(w.app, 160, 48)
	for index := range c.edit.buttons(c, true) {
		if act, ok := c.edit.act(c, true, index); ok && act == editSave {
			w.app.memberEditChoose(index, c.edit.currentError(w.app) == "")
			runJobs(t, w.app, w.core)
			return
		}
	}
	t.Fatalf("no Save: %s", c.edit.currentError(w.app))
}

// #9100, 51: a name that is taken keeps the form and what the person typed.
func TestEditKeepsTheDraftWhenTheNameIsTaken(t *testing.T) {
	w := newEditWorld(t)
	c := w.app.newMember
	c.draft.set(slotName, "scout")
	c.draft.set(slotModel, "gpt-6.1-terra")
	w.core = fakeTMT(t, strings.ReplaceAll(`cd 'DIR'
case "$1" in
room) cat room ;;
ls) cat ls ;;
resume) printf '%s\n' '{"identity":"`+sceneMember+`","launch":{"executable":"codex","effort":"medium","associated":true},"remembered":["codex"]}' ;;
api) printf '%s\n' '{"error":{"code":"NAME_ALREADY_ACTIVE","message":"Another identity is already named scout."}}'; exit 1 ;;
esac`, "DIR", w.dir))
	w.save(t)
	if c.stage != memberStageForm || c.notice == nil || *c.notice != "Not saved: another member is named scout. Choose another name." {
		t.Fatalf("stage %v, notice %v, result %q", c.stage, c.notice, c.result)
	}
	if c.draft.text(slotName) != "scout" || c.draft.text(slotModel) != "gpt-6.1-terra" {
		t.Fatalf("the draft is lost: %q, %q", c.draft.text(slotName), c.draft.text(slotModel))
	}
}

// Somebody takes a squad's new name at the same moment: nothing was applied.
func TestATakenSquadNameKeepsTheForm(t *testing.T) {
	if !renameRefused(newError("ROOM_NAME_TAKEN", "taken")) {
		t.Fatal("the form would close")
	}
}

// #9100, 53 and 54: the member goes on while the form is open.
func TestEditTakesWhatChangedMeanwhile(t *testing.T) {
	t.Run("the board shows it first", func(t *testing.T) {
		w := newEditWorld(t)
		c := w.app.newMember
		c.draft.set(slotName, "worker-two")
		w.app.references = w.list(t, "worker", "thread-next", "gpt-6.1-terra")
		w.app.followEdit()
		runJobs(t, w.app, w.core)
		if got := c.draft.text(slotModel); got != "gpt-6.1-terra" || c.draft.text(slotName) != "worker-two" {
			t.Fatalf("model %q, name %q", got, c.draft.text(slotName))
		}
		w.save(t)
		if c.stage != memberStageResult || !strings.Contains(w.requests(), `"name":"worker-two"`) {
			t.Fatalf("stage %v, notice %v, requests %s", c.stage, c.notice, w.requests())
		}
	})
	t.Run("only Core knows it at Save", func(t *testing.T) {
		w := newEditWorld(t)
		c := w.app.newMember
		c.draft.set(slotName, "worker-two")
		w.list(t, "worker", "thread-next", "gpt-6.1-sol")
		w.save(t)
		runJobs(t, w.app, w.core) // The Save that goes on by itself.
		if c.stage != memberStageResult || c.result != "✓ Applied · Name: worker-two" {
			t.Fatalf("stage %v, notice %v, result %q", c.stage, c.notice, c.result)
		}
	})
	t.Run("both changed the name", func(t *testing.T) {
		w := newEditWorld(t)
		c := w.app.newMember
		c.draft.set(slotName, "worker-two")
		w.list(t, "helper", "thread-worker", "gpt-6.1-sol")
		w.save(t)
		if c.stage != memberStageForm || w.requests() != "" {
			t.Fatalf("it wrote over the other name: stage %v, %s", c.stage, w.requests())
		}
		if screen := screenOf(w.app, 160, 48); !strings.Contains(screen, "Name · saved helper · yours worker-two · Save keeps yours.") {
			t.Fatalf("the form does not show both names:\n%s", screen)
		}
		w.save(t) // The person saw both.
		if c.stage != memberStageResult || !strings.Contains(w.requests(), `"expectedName":"helper"`) {
			t.Fatalf("stage %v, notice %v, requests %s", c.stage, c.notice, w.requests())
		}
	})
	t.Run("the member is gone", func(t *testing.T) {
		w := newEditWorld(t)
		c := w.app.newMember
		c.draft.set(slotName, "worker-two")
		w.put(t, "ls", `{"identities":[]}`)
		w.save(t)
		if c.stage != memberStageForm || *c.notice != "Not saved: worker no longer exists." || w.requests() != "" {
			t.Fatalf("stage %v, notice %v, requests %s", c.stage, *c.notice, w.requests())
		}
	})
}
