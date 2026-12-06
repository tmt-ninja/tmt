package cli

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Native caller_session_command::worker: a caller outside a provider, or one
// whose marker names another provider, refuses as "environment" with the one
// exact line the discovering parent reads, before any probe or store read.
func TestCallerSessionWorkerRefusesAnotherProviderAsEnvironment(t *testing.T) {
	environment := map[string]string{"CODEX_THREAD_ID": "019a0000-0000-7000-8000-000000000001"}
	app := application{caller: callerSelector{lookup: func(key string) (string, bool) {
		value, ok := environment[key]
		return value, ok
	}}}
	for _, provider := range []string{"claude", "codex"} {
		if provider == "codex" {
			environment = map[string]string{}
		}
		var stderr bytes.Buffer
		inv := invocation{operands: []string{provider}, options: map[string]string{"work-budget-ms": "500"}}
		if code := app.runCallerSessionWorker(t.Context(), home.Root{Dir: filepath.Join(t.TempDir(), "missing")}, inv, &stderr); code != 1 ||
			stderr.String() != "warning: caller session not recorded: environment\n" {
			t.Fatalf("%s worker = %d %q", provider, code, stderr.String())
		}
	}
}

// Native at_deadline keeps a definitive layer and turns a probe refusal
// past the allowance into the budget.
func TestCallerSessionLayerAtDeadline(t *testing.T) {
	spent := time.Now().Add(-time.Millisecond)
	for _, layer := range []string{"native-admission", "main-provider", "storage", "stale-commit"} {
		if got := callerLayerAtDeadline(layer, spent); got != "budget" {
			t.Fatalf("%s after the deadline = %q", layer, got)
		}
		if got := unrecordedReason(callerLayerAtDeadline(layer, spent)); got != "the bounded session-verification allowance was exhausted" {
			t.Fatalf("%s reason = %q", layer, got)
		}
	}
	if got := callerLayerAtDeadline("binding", spent); got != "binding" {
		t.Fatalf("binding after the deadline = %q", got)
	}
	if got := callerLayerAtDeadline("", spent); got != "" {
		t.Fatalf("success after the deadline = %q", got)
	}
}

// Native BindingSessionState::unbound and the Bound JSON's session and
// SESSION_NOT_RECORDED warning (binding_command.rs:959-971).
func TestBindCompletionDocument(t *testing.T) {
	session, runtime := "s-1", core.ProcessIncarnation{PID: 7, StartIdentity: "start"}
	running := core.BindingSessionState{RuntimeState: "running", Runtime: &runtime, ProviderSessionID: &session}
	remembered := &core.ResumeSession{Driver: core.DriverClaude, ProviderSession: session}
	if got := sessionUnbound(running, remembered); got == nil || *got {
		t.Fatalf("remembered running session unbound = %v", got)
	}
	if got := sessionUnbound(running, nil); got != nil {
		t.Fatalf("unremembered session unbound = %v", *got)
	}
	refused := running
	refused.StartRefusal = new("previous_session_live")
	if got := sessionUnbound(refused, remembered); got == nil || !*got {
		t.Fatalf("refused start unbound = %v", got)
	}
	identity := core.Identity{ID: "11111111-1111-4111-8111-111111111111", Name: "Member", Lifetime: core.LifetimeSaved}
	report := bindingSuccess(bindingEntry{identity: &identity, binding: &core.Binding{PaneID: "%1"}})
	*report.completion = bindCompletion{unbound: new(true), warning: &bindCompletionWarning{
		reason: "The pane is bound, but the provider session was not recorded: " + startRefusalExplanation("previous_session_live"),
		fix:    "Exit the agent in that pane, then run: tmt resume -- Member"}}
	body, err := json.Marshal(report.JSON())
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	if !strings.Contains(text, `"session":{"unbound":true},"warnings":[{"code":"SESSION_NOT_RECORDED"`) ||
		!strings.Contains(text, "the recorded session is still running") {
		t.Fatalf("bound document = %s", text)
	}
	var stderr bytes.Buffer
	report.completion.writeWarning(&stderr)
	if !strings.Contains(stderr.String(), "the recorded session is still running") ||
		!strings.Contains(stderr.String(), "tmt resume -- Member") {
		t.Fatalf("human warning = %q", stderr.String())
	}
	*report.completion = bindCompletion{}
	if body, _ := json.Marshal(report.JSON()); !strings.HasSuffix(string(body), `"session":{"unbound":null}}`) {
		t.Fatalf("plain bound document = %s", body)
	}
}
