package ops

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The provider form scenes (home/tests/oracle.rs provider_form_scenes):
// read-only views of a question, plan, permission and a stale truncated
// form, and the answer dialogs f opens.

func providerFormCase(t *testing.T, scene string, look Look) *boardApp {
	app := sceneBoard(t, look)
	question := `{"formId":"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa","identityId":"` + sceneMember + `","openedMs":` + itoa(int(frozenNowMS-1000)) +
		`,"kind":"question","truncated":` + boolText(scene == "form-truncated") + `,"answerable":` + boolText(scene != "form-truncated") +
		`,"answerIn":"` + map[bool]string{true: "terminal", false: "client"}[scene == "form-truncated"] + `","questions":QUESTIONS}`
	if scene == "form-question" {
		question = strings.Replace(question, "QUESTIONS", `[{"header":"Approach","text":"Which approach?","choice":"single",
			"options":[{"label":"Use the cached result","description":"Keeps the current view"},{"label":"Recompute"}],"freeText":false},
			{"header":"Evidence","text":"Which checks should run?","choice":"multiple",
			"options":[{"label":"Focused tests"},{"label":"Whole suite"}],"freeText":true}]`, 1)
	} else {
		question = strings.Replace(question, "QUESTIONS", `[{"text":"Which approach?","choice":"single","options":[{"label":"First"},{"label":"Second"}],"freeText":false}]`, 1)
	}
	plan := `{"formId":"bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb","identityId":"` + sceneMember + `","openedMs":` + itoa(int(frozenNowMS-500)) +
		`,"kind":"planApproval","plan":"Review the plan before proceeding.","truncated":false,"answerable":true,"answerIn":"client"}`
	permission := `{"formId":"cccccccc-cccc-4ccc-8ccc-cccccccccccc","identityId":"` + sceneMember + `","openedMs":` + itoa(int(frozenNowMS-500)) +
		`,"kind":"permission","tool":{"name":"Shell","summary":"Run the requested command?"},"truncated":false,"answerable":false,"answerIn":"terminal"}`
	forms := map[string]string{"form-plan": plan, "form-permission": permission, "form-two": question + "," + plan}[scene]
	if forms == "" {
		forms = question
	}
	document, err := Decode([]byte(`{"forms":[` + forms + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	parsed, ok := parseProviderForms(document)
	if !ok {
		t.Fatalf("%s forms parse", scene)
	}
	workspace := &app.view.home.workspace
	workspace.Forms, workspace.FormsRead, workspace.FormsStale = parsed, true, scene == "form-truncated"
	if scene == "form-question" || scene == "form-plan" || scene == "form-two" {
		app.rightTab, app.focus = RightTalk, 1
		app.key(plainKey(tui.CharKey('f')))
		if !app.modalOpen() {
			t.Fatalf("the %s fixture opens an answer action", scene)
		}
		if scene == "form-two" {
			for _, kind := range []tui.KeyCodeKind{tui.KeyEnter, tui.KeyRight, tui.KeyDown, tui.KeyDown, tui.KeyLeft} {
				pressKey(app, kind, 0)
			}
			// The answer goes to the action lane; the fixture does not call Core.
			pressKey(app, tui.KeyEnter, 0)
		}
	}
	return app
}

func boolText(value bool) string {
	if value {
		return "true"
	}
	return "false"
}
