package ops

import (
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestRenamingAMemberTypesReviewsAndAppliesThroughTheLane(t *testing.T) {
	app := crudCase(t, "crud-member", boardLooks()[0].look)
	app.workspaceBegin(kindRenameMember)
	if app.input == nil {
		t.Fatal("the rename field opens")
	}
	app.input.text = tui.NewEditor("")
	paint := func() { app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 160, 36))) }
	for _, c := range "worker-two" {
		app.key(plainKey(tui.CharKey(c)))
	}
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
	if app.form == nil || app.form.stage != stageReview {
		t.Fatalf("review: %+v", app.form)
	}
	paint()
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
	if app.form.stage != stagePending {
		t.Fatalf("pending: stage %v notice %+v", app.form.stage, app.notice)
	}
	core, requests := recordingTMT(t, `{"identityId":"`+sceneMember+`","outcome":"applied","name":"worker-two","changed":true}`)
	if progress := runJobs(t, app, core); len(progress) != 1 || progress[0] != "Applying workspace operation…" {
		t.Fatalf("jobs = %q", progress)
	}
	raw, _ := os.ReadFile(requests)
	if !strings.Contains(string(raw), `"operation":"identity.rename"`) || !strings.Contains(string(raw), `"name":"worker-two"`) {
		t.Fatalf("request = %s", raw)
	}
	if app.form.stage != stageResult || !strings.HasPrefix(app.form.result, `Renamed: "worker-two".`) {
		t.Fatalf("result = %v %q", app.form.stage, app.form.result)
	}
}

func TestEmptyWorkspaceCreationRetainsDiscardsAndReviews(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	app.snapshot().Roster.Squads = nil
	const lead = "33333333-3333-4333-8333-333333333333"
	app.snapshot().Roster.Members[lead] = &OpsMember{ID: lead, Name: "Ben"}
	app.workspace.Selected = ptr(poolTarget())
	draw := func() *tui.Buffer {
		frame := tui.EmptyBuffer(tui.NewRect(0, 0, 160, 50))
		app.renderFrame(frame)
		return frame
	}
	draw()
	typeText(app, "Nproduct1")
	pressKey(app, tui.KeyEsc, 0)
	typeText(app, "N")
	frame := draw()
	if !bufferContains(frame, "product1") || !bufferContains(frame, "Discard") {
		t.Fatal("reopened draft lost its name or discard control")
	}
	for _, key := range []tui.KeyCodeKind{tui.KeyDown, tui.KeyRight, tui.KeyEnter} {
		pressKey(app, key, 0)
		draw()
	}
	typeText(app, "N")
	if app.input == nil || app.input.text.String() != "" || bufferContains(draw(), "Discard") {
		t.Fatal("discard left draft state")
	}
	for _, text := range []string{"product", "Ben", "worker", ""} {
		typeText(app, text)
		pressKey(app, tui.KeyEnter, 0)
		draw()
	}
	if !bufferContains(draw(), "New squad: product") || len(app.TakeJobs()) != 0 {
		t.Fatalf("expected review before any write: %+v", app.form)
	}
	pressKey(app, tui.KeyEnter, 0)
	if app.form.stage != stagePending || len(app.TakeJobs()) != 1 {
		t.Fatalf("missing create: %+v", app.notice)
	}
}
