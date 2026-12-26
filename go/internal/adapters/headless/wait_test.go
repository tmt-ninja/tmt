//go:build darwin || linux

package headless

import (
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestWaitIsTheSameInTheListAndStream(t *testing.T) {
	for _, test := range []struct {
		say                string
		event              EventKind
		kind, line, action string
	}{
		{`notify {"method":"thread/status/changed","params":{"status":{"type":"active","activeFlags":["waitingOnUserInput"]}}}`, EventNotice, "input", "input", "moveNow"},
		{`notify {"method":"thread/status/changed","params":{"status":{"type":"systemError"}}}`, EventNotice, "failed", "system error", "moveNow"},
		{"question", EventQuestionOpened, "question", "Which?", "answer"},
		{"command", EventQuestionOpened, "approval", "approval", "answer"},
		{"plan", EventTurnEnded, "plan", "plan", "reply"},
		{"say Which file?", EventTurnEnded, "message", "Which file?", "reply"},
		{"odd", EventNotice, "unknownRequest", "refused", "moveNow"},
		{"running sleep 600", EventWork, "command", "sleep 600", "interrupt"},
		{"running read name", EventWork, "command", "read name", "interrupt"},
		{"url", EventNotice, "mcpSignIn", "trial", "moveNow"},
		{`notify {"method":"mcpServer/startupStatus/updated","params":{"name":"trial","status":"failed","failureReason":"reauthenticationRequired","error":"failed"}}`, EventNotice, "mcpSignIn", "trial", "moveNow"},
		{`notify {"method":"mcpServer/startupStatus/updated","params":{"name":"trial","status":"failed","error":"failed"}}`, EventNotice, "mcpFailed", "trial", "moveNow"},
		{`notify {"method":"account/updated","params":{"authMode":null}}`, EventNotice, "signedOut", "Sign in", "moveNow"},
		{`notify {"method":"account/rateLimits/updated","params":{"rateLimits":{"secondary":{"usedPercent":100}}}}`, EventNotice, "usageLimit", "limit", "moveNow"},
		{`notify {"method":"error","params":{"willRetry":true,"error":{"message":"again","codexErrorInfo":{"responseStreamDisconnected":{"httpStatusCode":null}}}}}`, EventNotice, "network", "retrying", "interrupt"},
		{`notify {"method":"error","params":{"willRetry":true,"error":{"message":"again"}}}`, EventNotice, "retrying", "again", "interrupt"},
		{`notify {"method":"turn/completed","params":{"turn":{"id":"turn-1","status":"failed","error":{"message":"error","codexErrorInfo":"contextWindowExceeded"}}}}`, EventTurnEnded, "contextFull", "Compact", "moveNow"},
		{`notify {"method":"error","params":{"willRetry":false,"error":{"message":"limit","codexErrorInfo":"usageLimitExceeded"}}}`, EventNotice, "usageLimit", "limit", "moveNow"},
		{`notify {"method":"warning","params":{"message":"look\nhere"}}`, EventNotice, "notice", "look here", "moveNow"},
	} {
		t.Run(test.kind, func(t *testing.T) {
			f := newFixture(t, "trusted")
			f.serve()
			f.say(test.say, false)
			event := f.until(test.event)
			state := StatesOf(f.ctx, f.root, []string{testPane})[0]
			stream, err := ReadStream(f.ctx, f.root, testPane, event.Cursor, 0)
			if err != nil || !reflect.DeepEqual(stream.Wait, state.Wait) || len(state.Questions) > 0 {
				t.Fatalf("state %+v stream %+v err %v", state, stream, err)
			}
			v := state.Wait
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
	if state := StatesOf(f.ctx, f.root, []string{testPane})[0]; state.Wait == nil || state.Wait.Kind != "updated" {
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
		r.observe(Event{Kind: EventWork, State: "running", ID: id, Work: &Work{Kind: "command", Command: id}})
	}
	r.observe(Event{Kind: EventWork, State: "done", ID: "two", Work: &Work{Kind: "command"}})
	if r.wait().Line != "one" {
		t.Fatal("lost the first command")
	}
	r.observe(Event{Kind: EventTurnEnded, State: "done"})
	if r.wait() != nil {
		t.Fatal("command still there")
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
