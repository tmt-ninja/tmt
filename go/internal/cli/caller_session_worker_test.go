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
	refused.StartRefusal = new(`{"driver":"claude","session":"s-1","reason":"previous_session_live","atMs":1}`)
	if got := sessionUnbound(refused, remembered); got == nil || !*got {
		t.Fatalf("refused start unbound = %v", got)
	}
	identity := core.Identity{ID: "11111111-1111-4111-8111-111111111111", Name: "Member", Lifetime: core.LifetimeSaved}
	report := bindingSuccess(bindingEntry{identity: &identity, binding: &core.Binding{PaneID: "%1"}})
	*report.completion = bindCompletion{unbound: new(true), warning: &bindCompletionWarning{
		code:   sessionNotRecorded,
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

// Native drivers' starting propose for a caller-session observation: a
// Codex same-runtime thread change is a Resumed turnover
// (codex/caller_session.rs:56-83); Claude, Agy and Pi admit only a matching
// or fresh key; another live runtime refuses.
func TestProposeCallerSessionMatchesNativeDrivers(t *testing.T) {
	runtime, other := core.ProcessIncarnation{PID: 7, StartIdentity: "a"}, core.ProcessIncarnation{PID: 8, StartIdentity: "b"}
	old := "019a0000-0000-7000-8000-000000000001"
	started := string(core.LaunchTransitionStarted)
	running := core.BindingSessionState{RuntimeState: "running", LastTransition: &started, Runtime: &runtime, ProviderSessionID: &old}
	next, ok := proposeCallerSession(core.DriverCodex, running, runtime, "019a0000-0000-7000-8000-000000000002", livenessAlive)
	if !ok || next.ProviderSessionID == nil || *next.ProviderSessionID != "019a0000-0000-7000-8000-000000000002" ||
		next.LastTransition == nil || *next.LastTransition != string(core.LaunchTransitionResumed) || next.RuntimeState != "running" {
		t.Fatalf("codex turnover = %+v %t", next, ok)
	}
	for _, driver := range []core.DriverName{core.DriverClaude, core.DriverAgy, "pi"} {
		if _, ok := proposeCallerSession(driver, running, runtime, "other", livenessAlive); ok {
			t.Fatalf("%s admitted another session on the same runtime", driver)
		}
		if next, ok := proposeCallerSession(driver, running, runtime, old, livenessAlive); !ok || *next.ProviderSessionID != old {
			t.Fatalf("%s same session = %+v %t", driver, next, ok)
		}
	}
	for _, driver := range []core.DriverName{core.DriverClaude, core.DriverCodex} {
		if _, ok := proposeCallerSession(driver, running, other, old, livenessAlive); ok {
			t.Fatalf("%s admitted a runtime beside a live one", driver)
		}
		if next, ok := proposeCallerSession(driver, running, other, old, livenessGone); !ok || *next.Runtime != other {
			t.Fatalf("%s replacement after a gone runtime = %+v %t", driver, next, ok)
		}
	}
}

// Native name in a built-in member pane (eb41d40f64): agentName
// {status:not_linked} before session, and the completion's warning after
// session, with or without a recorded-session warning.
func TestBuiltInNameKeepsNotLinkedWithTheCompletion(t *testing.T) {
	identity := core.Identity{ID: "11111111-1111-4111-8111-111111111111", Name: "Helper", Lifetime: core.LifetimeSaved}
	document := builtInNameDocument(bindingEntry{identity: &identity, binding: &core.Binding{PaneID: "pty_1"}})
	body, err := json.Marshal(document(bindCompletion{}))
	if err != nil || !strings.HasSuffix(string(body), `"agentName":{"status":"not_linked"},"session":{"unbound":null}}`) {
		t.Fatalf("plain = %s %v", body, err)
	}
	body, err = json.Marshal(document(bindCompletion{unbound: new(true), warning: &bindCompletionWarning{code: sessionNotRecorded, reason: "r", fix: "f"}}))
	if err != nil || !strings.HasSuffix(string(body),
		`"agentName":{"status":"not_linked"},"session":{"unbound":true},"warnings":[{"code":"SESSION_NOT_RECORDED","reason":"r","fix":"f"}]}`) {
		t.Fatalf("warned = %s %v", body, err)
	}
}

func TestCodexCallerProofUsesExplicitHomeWithoutUserHome(t *testing.T) {
	t.Setenv("HOME", "")
	dir := t.TempDir()
	lookup := func(key string) (string, bool) {
		if key == "CODEX_HOME" {
			return dir, true
		}
		return "", false
	}
	candidate := callerSessionCandidate{
		harness: core.DriverCodex,
		session: core.CallerSession{Session: "019a0000-0000-7000-8000-000000000001"},
	}
	// The private Codex home lacks an index. Reaching that refusal layer
	// proves the explicit directory was admitted without the account home.
	if got := verifyCallerSessionProof(t.Context(), candidate, lookup, time.Now().Add(time.Second)); got != string(core.CallerSessionIndexUnavailable) {
		t.Fatalf("caller proof layer = %q, want %q", got, core.CallerSessionIndexUnavailable)
	}
}
