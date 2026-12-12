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
