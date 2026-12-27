//go:build darwin || linux

package headless

import (
	"io"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestUsageResetBelongsToTheExhaustedWindow(t *testing.T) {
	other := limitWindow{Used: 20, ResetsAt: 1900000000}
	full := limitWindow{Used: 100}
	if got := usageWait(other, full); got != usageLine {
		t.Fatal(got)
	}
	full.ResetsAt = 1800000000
	if got := usageWait(other, full); got != usageLine+" · resets "+time.Unix(full.ResetsAt, 0).Local().Format("Jan 2 15:04") {
		t.Fatal(got)
	}
}

func TestWaitIsTheSameInTheListAndStream(t *testing.T) {
	for _, test := range []struct {
		say                string
		event              EventKind
		kind, line, action string
	}{
		{`notify {"method":"thread/status/changed","params":{"status":{"type":"active","activeFlags":["waitingOnUserInput"]}}}`, EventNotice, "input", "input", "moveNow"},
		{`notify {"method":"thread/status/changed","params":{"status":{"type":"systemError"}}}`, EventNotice, "failed", "system error", "moveNow"},
		{`notify {"method":"item/autoApprovalReview/started","params":{"turnId":"turn-1","reviewId":"r"}}`, EventNotice, "review", "reviewing", "interrupt"},
		{`notify {"method":"item/autoApprovalReview/completed","params":{"turnId":"turn-1","reviewId":"r","review":{"status":"denied","rationale":"Outside the request"}}}`, EventNotice, "reviewStopped", "Outside the request", "interrupt"},
		{`notify {"method":"autoApprovalReview/strictReviewRequired","params":{"turnId":"turn-1"}}`, EventNotice, "review", "stricter", "interrupt"},
		{`notify {"method":"guardianWarning","params":{"message":"Check this action"}}`, EventNotice, "notice", "Check this action", "interrupt"},
		{"question", EventQuestionOpened, "question", "Which?", "answer"},
		{"command", EventQuestionOpened, "approval", "Asks: Run /bin/zsh", "answer"},
		{"plan", EventTurnEnded, "plan", "plan", "reply"},
		{"say Which file?", EventTurnEnded, "message", "Which file?", "reply"},
		{"odd", EventNotice, "unknownRequest", "refused", "moveNow"},
		{"running sleep 600", EventWork, "command", "sleep 600", "interrupt"},
		{"running read name", EventWork, "command", "read name", "interrupt"},
		{"url", EventNotice, "mcpSignIn", "trial", "moveNow"},
		{`notify {"method":"mcpServer/startupStatus/updated","params":{"name":"trial","status":"failed","failureReason":"reauthenticationRequired","error":"failed"}}`, EventNotice, "mcpSignIn", "trial", "moveNow"},
		{`notify {"method":"mcpServer/startupStatus/updated","params":{"name":"trial","status":"failed","error":"failed"}}`, EventNotice, "mcpFailed", "trial", "moveNow"},
		{`notify {"method":"account/updated","params":{"authMode":null}}`, EventNotice, "signedOut", "signed out", "moveNow"},
		{`notify {"method":"account/rateLimits/updated","params":{"rateLimits":{"secondary":{"usedPercent":100}}}}`, EventNotice, "usageLimit", "limit", "moveNow"},
		{`notify {"method":"error","params":{"willRetry":true,"error":{"message":"again","codexErrorInfo":{"responseStreamDisconnected":{"httpStatusCode":null}}}}}`, EventNotice, "network", "tries again", "interrupt"},
		{`notify {"method":"error","params":{"willRetry":true,"error":{"message":"again"}}}`, EventNotice, "retrying", "again", "interrupt"},
		{`notify {"method":"turn/completed","params":{"turn":{"id":"turn-1","status":"failed","error":{"message":"error","codexErrorInfo":"contextWindowExceeded"}}}}`, EventTurnEnded, "contextFull", "conversation is full", "moveNow"},
		{`notify {"method":"error","params":{"willRetry":false,"error":{"message":"limit","codexErrorInfo":"usageLimitExceeded"}}}`, EventNotice, "usageLimit", "limit", "moveNow"},
		{`notify {"method":"warning","params":{"message":"look\nhere"}}`, EventNotice, "notice", "look here", "moveNow"},
	} {
		t.Run(test.kind, func(t *testing.T) {
			f := newFixture(t, "trusted")
			f.serve()
			f.say(test.say, false)
			event := f.until(test.event)
			state := QuestionsOf(f.ctx, f.root, []string{testPane})[0]
			stream, err := ReadStream(f.ctx, f.root, testPane, event.Cursor, 0)
			if err != nil || !reflect.DeepEqual(stream.Wait, state.Wait) || state.Working != stream.Working || len(state.Questions) != len(stream.Questions) {
				t.Fatalf("state %+v stream %+v err %v", state, stream, err)
			}
			v := state.Wait
			if v != nil && v.Kind == "input" && (strings.Contains(v.Line, "Open the request") || slices.Contains(v.Actions, "answer")) {
				t.Fatalf("no form: %+v", v)
			}
			if v == nil || v.Kind != test.kind || !strings.Contains(v.Line, test.line) || v.SinceMs == 0 || v.SinceMs > event.AtMs || !slices.Contains(v.Actions, test.action) || !slices.Contains(v.Actions, "moveNow") {
				t.Fatalf("want %+v got %+v", test, v)
			}
		})
	}
}

func TestReplacementOfTheInstalledToolIsVisible(t *testing.T) {
	f := newFixture(t, "trusted")
	// Substitute another recorded file identity, without touching the executable.
	info, err := os.Stat(f.dir + "/config.json")
	if err != nil {
		t.Fatal(err)
	}
	f.agent.installed = info
	f.serve()
	f.until(EventNotice)
	if state := QuestionsOf(f.ctx, f.root, []string{testPane})[0]; state.Wait == nil || state.Wait.Kind != "updated" {
		t.Fatalf("%+v", state)
	}
}

func TestWaitClearsOnProgressAndMatchingCompletion(t *testing.T) {
	r := &runner{working: true}
	r.observe(Event{Kind: EventNotice, cause: "network", AtMs: 1})
	r.observe(Event{Kind: EventNotice, cause: "network", AtMs: 2})
	if r.wait().SinceMs != 1 {
		t.Fatal("a retry reset its time")
	}
	r.observe(Event{Kind: EventTextPart})
	if r.wait() != nil {
		t.Fatal("still retrying")
	}
	for _, id := range []string{"one", "two"} {
		r.observe(Event{Kind: EventWork, AtMs: uint64(time.Now().UnixMilli()), State: "running", ID: id, Work: &Work{Kind: "command", Command: id}})
	}
	r.observe(Event{Kind: EventWork, State: "done", ID: "two", Work: &Work{Kind: "command"}})
	if r.wait().Line != "Runs one" {
		t.Fatal("lost the first command")
	}
	for _, id := range []string{"review/a", "review/b"} {
		r.observe(Event{Kind: EventNotice, ID: id, Text: id, cause: "review"})
	}
	r.observe(Event{Kind: EventNotice, ID: "review/b", cause: "resolved"})
	if v := r.wait(); v == nil || v.Kind != "review" || v.Line != "review/a" {
		t.Fatalf("other review lost: %+v", v)
	}
	r.observe(Event{Kind: EventNotice, ID: "review/a", cause: "reviewStopped", Text: "Denied"})
	if v := r.wait(); v == nil || v.Kind != "reviewStopped" || v.Line != "Denied" {
		t.Fatalf("missing refusal: %+v", v)
	}
	r.observe(Event{Kind: EventTextPart})
	r.running[0].since = uint64(time.Now().Add(-6 * time.Minute).UnixMilli())
	if v := r.wait(); !strings.Contains(v.Line, "If it waits for a key") || v.SinceMs != r.running[0].since || !slices.Contains(v.Actions, "interrupt") {
		t.Fatalf("long command: %+v", v)
	}
	r.observe(Event{Kind: EventTurnEnded, State: "done"})
	if r.wait() != nil {
		t.Fatal("command still there")
	}
}

func TestWorkOutlivesAnMCPFailure(t *testing.T) {
	r := &runner{Member: Member{Screen: io.Discard}, changed: make(chan struct{})}
	failed := Event{Kind: EventNotice, ID: "mcp/docs", cause: "mcpFailed", Text: "docs failed"}
	r.take(failed)
	r.take(Event{Kind: EventTurnStarted})
	if w := r.wait(); w != nil {
		t.Errorf("covered new turn: %+v", w)
	}
	r.take(failed)
	r.take(Event{Kind: EventTextPart, Text: "working"})
	if w := r.wait(); w != nil {
		t.Errorf("covered progress: %+v", w)
	}
	if r.cursor != 3 {
		t.Errorf("repeated notice: %+v", r.events)
	}
	r.take(Event{Kind: EventNotice, ID: failed.ID, cause: "resolved"})
	r.take(failed)
	if w := r.wait(); w == nil || w.Kind != "mcpFailed" {
		t.Fatalf("second outage: %+v", w)
	}
	r.take(Event{Kind: EventWork, State: "done", Work: &Work{Kind: "files"}})
	if w := r.wait(); w != nil {
		t.Fatalf("covered file edit: %+v", w)
	}
}

func TestLimitEndSurvivesTheTurnError(t *testing.T) {
	r := &runner{}
	r.observe(Event{Kind: EventTurnStarted})
	when := usageWait(limitWindow{Used: 100, ResetsAt: 1800000000}, limitWindow{Used: 40, ResetsAt: 1900000000})
	r.observe(Event{Kind: EventNotice, ID: "limit/codex", cause: "usageLimit", Text: when})
	r.observe(Event{Kind: EventNotice, cause: "usageLimit", Text: usageLine})
	r.observe(Event{Kind: EventTurnEnded, State: "failed", cause: "usageLimit", Text: usageLine})
	if w := r.wait(); w == nil || w.Line != when {
		t.Fatalf("lost reset: %+v", w)
	}
	r.observe(Event{Kind: EventTurnStarted})
	r.observe(Event{Kind: EventNotice, ID: "limit/other", cause: "usageLimit", Text: usageLine})
	r.observe(Event{Kind: EventTurnEnded, State: "failed", cause: "usageLimit", Text: usageLine})
	if w := r.wait(); w == nil || w.Line != usageLine {
		t.Fatalf("guessed which limit: %+v", w)
	}
	r.observe(Event{Kind: EventNotice, ID: "limit/other", cause: "resolved"})
	r.observe(Event{Kind: EventNotice, ID: "limit/codex", cause: "resolved"})
	r.observe(Event{Kind: EventTurnEnded, State: "failed", cause: "usageLimit", Text: usageLine})
	if w := r.wait(); w == nil || w.Line != usageLine {
		t.Fatalf("invented reset: %+v", w)
	}
}

func TestAReplyGetsThroughAnUnrelatedMCPFailure(t *testing.T) {
	r := &runner{}
	r.observe(Event{Kind: EventNotice, ID: "mcp/broken", Text: "server missing", cause: "mcpFailed", AtMs: 1})
	for _, kind := range []string{"message", "plan"} {
		r.observe(Event{Kind: EventTurnStarted})
		r.working = true
		if kind == "plan" {
			r.observe(Event{Kind: EventWork, Work: &Work{Kind: "plan"}, AtMs: 3})
		} else {
			r.observe(Event{Kind: EventText, Text: "Which file?", AtMs: 3})
		}
		r.observe(Event{Kind: EventTurnEnded, State: "done"})
		r.working = false
		if w := r.wait(); w == nil || w.Kind != kind || !slices.Contains(w.Actions, "reply") {
			t.Fatalf("lost %s: %+v", kind, w)
		}
		r.observe(Event{Kind: EventTurnStarted})
		if w := r.wait(); w != nil || r.problemIndex("mcp/broken") < 0 {
			t.Fatalf("server should remain known without covering the next turn: %+v", w)
		}
	}
}

func TestOnlyTheRecoveredServerClears(t *testing.T) {
	r := &runner{}
	r.observe(Event{Kind: EventNotice, ID: "one", cause: "mcpFailed", Text: "one"})
	r.observe(Event{Kind: EventNotice, ID: "two", cause: "mcpSignIn", Text: "two"})
	r.observe(Event{Kind: EventNotice, ID: "two", cause: "resolved"})
	if v := r.wait(); v == nil || v.Line != "one" {
		t.Fatalf("lost the first server: %+v", v)
	}
	r.observe(Event{Kind: EventNotice, ID: "one", cause: "resolved"})
	if r.wait() != nil {
		t.Fatal("both servers recovered")
	}
}

func TestReviewStoppedUntilWorkContinues(t *testing.T) {
	r := &runner{working: true}
	r.observe(Event{Kind: EventNotice, ID: "review/r", cause: "reviewStopped", Text: "Denied"})
	r.observe(Event{Kind: EventWork, ID: "item", State: "failed", Work: &Work{Kind: "command"}})
	r.observe(Event{Kind: EventNotice, cause: "notice", Text: "Review finished"})
	if v := r.wait(); v == nil || v.Kind != "reviewStopped" || !slices.Contains(v.Actions, "interrupt") {
		t.Fatal(v)
	}
	r.observe(Event{Kind: EventTurnEnded, State: "done"})
	r.working = false
	if v := r.wait(); v == nil || v.Kind != "reviewStopped" || !slices.Contains(v.Actions, "reply") {
		t.Fatal(v)
	}
	r.observe(Event{Kind: EventTurnStarted})
	if v := r.wait(); v != nil {
		t.Fatal(v)
	}
}
