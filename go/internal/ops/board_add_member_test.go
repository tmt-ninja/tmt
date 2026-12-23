package ops

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

const addedMember = "44444444-4444-4444-8444-444444444444"

func addMemberScene(t *testing.T) *boardApp {
	t.Helper()
	app := sceneBoard(t, boardLooks()[0].look)
	app.snapshot().Roster.Members[addedMember] = &OpsMember{ID: addedMember, Name: "newbie"}
	app.rosterGen++
	return app
}

// Every step of Create squad reached through its button takes what is typed
// next, and the review holds all of it.
func TestCreateSquadKeepsWhatIsTypedAfterAButton(t *testing.T) {
	for _, via := range []string{"keys", "mouse"} {
		app := addMemberScene(t)
		app.workspaceBegin(kindCreate)
		screenOf(app, 160, 48)
		for _, text := range []string{"alpha", "worker", "newbie", ""} {
			typeText(app, text)
			screenOf(app, 160, 48)
			apply := app.form.controls[buttonApply]
			if apply == nil {
				t.Fatalf("%s: no Review button after %q", via, text)
			}
			if via == "mouse" {
				clickAt(app, *apply)
			} else {
				for range 4 {
					if button := app.form.fieldsButton; button != nil && *button == buttonApply {
						break
					}
					pressKey(app, tui.KeyTab, 0)
				}
				pressKey(app, tui.KeyEnter, 0)
			}
			screenOf(app, 160, 48)
		}
		if app.form.stage != stageReview {
			t.Fatalf("%s: stage %v values %q", via, app.form.stage, app.form.values)
		}
		op := app.form.operation.membership
		if op.name != "alpha" || op.member == nil || *op.member != sceneMember || len(op.members) != 1 || op.members[0] != addedMember {
			t.Fatalf("%s: %+v", via, op)
		}
		if screen := screenOf(app, 160, 48); !strings.Contains(screen, "worker") || !strings.Contains(screen, "newbie") {
			t.Fatalf("%s: the review hides what it creates:\n%s", via, screen)
		}
	}
}

func TestTypingOnAFormButtonGoesToItsField(t *testing.T) {
	app := addMemberScene(t)
	app.workspaceBegin(kindCreate)
	typeText(app, "al")
	screenOf(app, 160, 48)
	pressKey(app, tui.KeyTab, 0)
	if app.form.fieldsButton == nil {
		t.Fatal("Tab reaches a button")
	}
	typeText(app, "p")
	pressKey(app, tui.KeyTab, 0)
	app.paste("ha")
	if app.form.fieldsButton != nil || app.input.text.String() != "alpha" {
		t.Fatalf("field %q button %v", app.input.text.String(), app.form.fieldsButton)
	}
}

// Someone joined while Add member was open: the reviewed add still runs.
func TestAddMemberGoesOnWhenTheSquadChanged(t *testing.T) {
	for _, via := range []string{"keys", "mouse"} {
		app := addMemberScene(t)
		app.workspace.Selected = ptr(squadTarget(sceneRoom))
		app.workspaceBegin(kindAdd)
		typeText(app, "newbie")
		pressKey(app, tui.KeyEnter, 0)
		screenOf(app, 160, 48)
		if app.form == nil || app.form.stage != stageReview {
			t.Fatalf("review: %+v", app.form)
		}
		if via == "mouse" {
			clickAt(app, *app.form.controls[buttonApply])
		} else {
			pressKey(app, tui.KeyEnter, 0)
		}
		f := newMemberFixture(t, rosterMember(sceneMember, Obj()), rosterMember("joined-meanwhile", Obj()))
		f.put(t, "room", `{"room":{"id":"`+sceneRoom+`","name":"squad-product","revision":9,"retired":false}}`)
		f.put(t, addedMember+"-metadata", `{"metadata":{}}`)
		runJobs(t, app, f.core)
		if app.form.stage != stageResult || !strings.Contains(f.calls(), "room join "+sceneRoom+" --identity "+addedMember) {
			t.Fatalf("%s: %q\n%s", via, app.form.result, f.calls())
		}
	}
}

// n and Edit each find their own kept draft.
func TestNewMemberAndEditKeepSeparateDrafts(t *testing.T) {
	for _, via := range []string{"keys", "mouse"} {
		app := editCase(t, "edit-member-form", boardLooks()[0].look)
		// The scene marks its dialog as a modal of its own.
		app.modal = false
		open := func(key rune, action string) {
			screenOf(app, 160, 48)
			if via == "keys" {
				typeText(app, string(key))
				return
			}
			for _, control := range app.agentDock {
				if control.action == action {
					clickAt(app, control.area)
					return
				}
			}
			t.Fatalf("no %s button", action)
		}
		hide := func() {
			screenOf(app, 160, 48)
			if via == "keys" {
				pressKey(app, tui.KeyEsc, 0)
			} else {
				clickAt(app, tui.NewRect(0, 0, 1, 1))
			}
		}
		edit := app.newMember
		edit.draft.set(slotName, "worker-two")
		hide()
		open('n', "NewMember")
		fresh := app.newMember
		if fresh == nil || fresh == edit || fresh.edit != nil || !fresh.shown {
			t.Fatalf("%s: n opened %+v", via, fresh)
		}
		app.finishedNewMemberLoad(newMemberLoaded(t), nil)
		fresh.draft.set(slotName, "night-1")
		hide()
		open('e', "Rename")
		if app.newMember != edit || !edit.shown || edit.draft.text(slotName) != "worker-two" {
			t.Fatalf("%s: Edit lost its draft: %+v", via, app.newMember)
		}
		hide()
		open('n', "NewMember")
		if app.newMember != fresh || !fresh.shown || fresh.draft.text(slotName) != "night-1" {
			t.Fatalf("%s: n lost its draft: %+v", via, app.newMember)
		}
		if !app.reloadBlocked() {
			t.Fatal("a kept draft must hold a reload")
		}
	}
}

func TestAKeptEditOfAGoneAgentIsDropped(t *testing.T) {
	app := editCase(t, "edit-member-form", boardLooks()[0].look)
	app.newMember.draft.set(slotName, "worker-two")
	screenOf(app, 160, 48)
	pressKey(app, tui.KeyEsc, 0)
	app.dropGoneEdits()
	if app.newMember == nil {
		t.Fatal("a listed agent keeps its draft")
	}
	delete(app.snapshot().Roster.Members, sceneMember)
	delete(app.references.agents, sceneMember)
	app.dropGoneEdits()
	if app.newMember != nil || app.notice == nil || app.notice.text != "Dropped the kept Edit of worker: it no longer exists." {
		t.Fatalf("%+v %+v", app.newMember, app.notice)
	}
}

// A result that arrives for a form set aside waits there, not on the front.
func TestAHiddenEditTakesItsOwnResult(t *testing.T) {
	app := editCase(t, "edit-member-form", boardLooks()[0].look)
	edit := app.newMember
	edit.draft.set(slotName, "worker-two")
	edit.stage, edit.shown = memberStageLaunching, false
	app.modal = false
	app.openNewMember()
	front := app.newMember
	app.finishMemberForm(edit, func() { edit.stage, edit.result = memberStageResult, "done"; app.hiddenMemberNotice() })
	if app.newMember != front || edit.stage != memberStageResult || app.notice == nil || !strings.Contains(app.notice.text, "Edit on worker") {
		t.Fatalf("front %v notice %+v", app.newMember == front, app.notice)
	}
}

// Add member and Set lead list who can be chosen; a name typed out is that
// agent, and the review names people, not IDs.
func TestAddMemberAndLeadChooseFromAList(t *testing.T) {
	const similar = "55555555-5555-4555-8555-555555555555"
	open := func(label string) *boardApp {
		app := addMemberScene(t)
		app.snapshot().Roster.Members[similar] = &OpsMember{ID: similar, Name: "a-newbie"}
		app.workspace.Selected = ptr(squadTarget(sceneRoom))
		typeText(app, "e")
		for index, entry := range app.menu.entries {
			if entry.label == label {
				app.menu.selected = index
			}
		}
		pressKey(app, tui.KeyEnter, 0)
		if app.menu == nil || app.menu.find == nil {
			t.Fatalf("%s opens no list", label)
		}
		return app
	}
	for _, label := range []string{"Add member", "Set/clear lead"} {
		app := open(label)
		listed := screenOf(app, 160, 48)
		if !strings.Contains(listed, "a-newbie") || (label == "Add member") == strings.Contains(listed, "› worker") {
			t.Fatalf("%s:\n%s", label, listed)
		}
		typeText(app, "newbie")
		pressKey(app, tui.KeyEnter, 0)
		review := screenOf(app, 160, 48)
		if app.form == nil || app.form.stage != stageReview || *app.form.operation.membership.member != addedMember {
			t.Fatalf("%s: %+v\n%s", label, app.form, review)
		}
		if strings.Contains(review, addedMember) || strings.Contains(review, sceneRoom) || strings.Contains(review, "revision") {
			t.Fatalf("%s reviews IDs:\n%s", label, review)
		}
		if app.input != nil {
			t.Fatalf("%s leaves the prompt %q in the footer", label, app.input.prompt)
		}
	}
}

func TestAFinishedAddSaysWhatHappened(t *testing.T) {
	app := addMemberScene(t)
	app.workspace.Selected = ptr(squadTarget(sceneRoom))
	app.workspaceBegin(kindAdd)
	typeText(app, "newbie")
	pressKey(app, tui.KeyEnter, 0)
	app.form.stage = stagePending
	app.finishedWorkspace(Obj("created", Obj("squad", "x")), true, nil)
	if app.form.result != "newbie is in product now." {
		t.Fatalf("result %q", app.form.result)
	}
	app.workspaceClose()
	if screen := screenOf(app, 160, 48); strings.Contains(screen, "Agent name") || strings.Contains(screen, "{") {
		t.Fatalf("the finished form stays:\n%s", screen)
	}
}

// N makes a squad from every row; A goes to who needs attention.
func TestSquadAndFocusKeysAreTheSameOnEveryRow(t *testing.T) {
	for _, target := range []OpsTarget{squadTarget(sceneRoom), poolTarget(), {Kind: TargetMember, Room: sceneRoom, HasRoom: true, Identity: sceneMember}} {
		app := addMemberScene(t)
		app.workspace.Selected = &target
		typeText(app, "N")
		if app.form == nil || app.form.kind != kindCreate {
			t.Fatalf("N on %+v", target)
		}
		app = addMemberScene(t)
		app.workspace.Selected = &target
		typeText(app, "A")
		if app.menu != nil && app.menu.attention != nil {
			continue
		}
		if app.notice == nil || !strings.Contains(app.notice.text, "Nothing flagged") {
			t.Fatalf("A on %+v: %+v", target, app.notice)
		}
	}
}
