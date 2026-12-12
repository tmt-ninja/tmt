package ops

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func typeText(app *boardApp, text string) {
	for _, r := range text {
		app.key(plainKey(tui.CharKey(r)))
	}
}

func TestTalkKeepsTheDraftPerRecipientAcrossEscAndReopen(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	app.tab = TabAgents
	app.composeMessage()
	if app.input == nil || app.input.compose != composeTalk || app.focus != 1 {
		t.Fatalf("Talk opens the focused composer: %+v focus %d", app.input, app.focus)
	}
	typeText(app, "draft words")
	app.key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyEnter}, Modifiers: tui.KeyModAlt, Kind: tui.KeyPress})
	typeText(app, "two")
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	if app.input != nil || app.focus != 0 || app.notice == nil || app.notice.text != "Nothing sent." {
		t.Fatalf("Esc keeps the draft and leaves: %+v %d %+v", app.input, app.focus, app.notice)
	}
	if projection := app.composerProjection(); projection == nil || projection.focused || projection.text == nil || projection.text.String() != "draft words\ntwo" {
		t.Fatal("the unfocused composer shows the kept draft")
	}
	app.composeMessage()
	if app.input.text.String() != "draft words\ntwo" {
		t.Fatalf("reopening restores the draft: %q", app.input.text.String())
	}
	// Ctrl-X cuts the selection to the clipboard.
	app.key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyHome}, Modifiers: tui.KeyModShift, Kind: tui.KeyPress})
	app.key(tui.KeyEvent{Code: tui.CharKey('x'), Modifiers: tui.KeyModControl, Kind: tui.KeyPress})
	if app.input.text.String() != "draft words\n" || len(app.TakeJobs()) != 1 {
		t.Fatalf("cut: %q", app.input.text.String())
	}
	// Emptied and left, nothing is kept.
	app.key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyBackspace}, Kind: tui.KeyPress})
	for !app.input.text.IsEmpty() {
		app.key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyBackspace}, Kind: tui.KeyPress})
	}
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	if len(app.composer.drafts) != 0 {
		t.Fatal("an empty draft is dropped")
	}
}

// mentionPickerCase is mentions/tests.rs capture_case: three night agents
// in product, tmt/ni typed and the second chosen.
func mentionPickerCase(t *testing.T, look Look) *boardApp {
	app := sceneCase(t, "conversation", look)
	roster := &app.view.home.workspace.Roster
	agents := []struct {
		id, name string
		phase    Phase
		waiting  bool
	}{
		{"66666666-6666-4666-8666-000000000001", "night-lead", PhaseWorking, false},
		{"66666666-6666-4666-8666-000000000002", "night-1", PhaseIdle, false},
		{"66666666-6666-4666-8666-000000000003", "night-2", PhaseWorking, true},
	}
	var identities []any
	for _, agent := range agents {
		roster.Members[agent.id] = &OpsMember{ID: agent.id, Name: agent.name, Waiting: agent.waiting, Presence: ptr(true), Activity: ObservedActivity{Phase: agent.phase}}
		squad := &roster.Squads[0]
		squad.Members = append(squad.Members, agent.id)
		squad.MemberStates[agent.id] = OpsMembershipState{Waiting: agent.waiting}
		identities = append(identities, Obj("id", agent.id, "name", agent.name, "canonicalName", agent.name))
	}
	roster.Squads[0].Lead = ptr(agents[0].id)
	app.references = inventoryFromListed(Obj("identities", identities))
	app.input.text = tui.Editor{}
	typeText(app, "tmt/ni")
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyDown}))
	if !app.mentions.completion.Open() {
		t.Fatal("the scene shows the picker")
	}
	return app
}

func TestAChosenMentionIsAnExpandedFoldNamingTheIdentityAndEscDismissesIt(t *testing.T) {
	app := mentionPickerCase(t, boardLooks()[0].look)
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyTab}))
	folds := app.input.text.Folds()
	if app.input.text.String() != "tmt/night-2 " || app.mentions.completion.Open() || len(folds) != 1 || !folds[0].Expanded ||
		folds[0].Label != mentionIdentity+"66666666-6666-4666-8666-000000000003" {
		t.Fatalf("%q %+v", app.input.text.String(), folds)
	}
	typeText(app, "@ni")
	if !app.mentions.completion.Open() {
		t.Fatal("@ opens the picker too")
	}
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	if app.mentions.completion.Open() || app.input == nil {
		t.Fatal("Esc closes the picker, not the composer")
	}
}
