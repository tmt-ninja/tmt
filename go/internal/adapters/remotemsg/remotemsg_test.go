package remotemsg

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Ported from native tmt-adapters remote_message/tests.rs.

var message = Message{
	Remote: "bob", RequestUUID: "55555555-5555-4555-8555-555555555555", CreatedAtMs: 1_700_000_000_000,
	FromID: "11111111-1111-4111-8111-111111111111", FromName: "Ben", TargetName: "reviewer", Text: "hello",
	ReplyRequestID: "req_55555555-5555-4555-8555-555555555555", ReplyReceipt: "v2_receipt",
}

// script stands in for tmt-remote: it records argv and stdin, then runs body.
func script(t *testing.T, dir, body string) string {
	t.Helper()
	path := filepath.Join(dir, "tmt-remote")
	text := fmt.Sprintf("#!/bin/sh\nprintf '%%s ' \"$@\" > %q\ncat > %q\n%s\n", filepath.Join(dir, "argv"), filepath.Join(dir, "stdin"), body)
	if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func run(t *testing.T, body string, m Message, budget time.Duration) (Outcome, string) {
	t.Helper()
	dir := t.TempDir()
	program := script(t, dir, body)
	return Send(t.Context(), process.Runner{}, program, home.Root{Dir: t.TempDir()}, m, budget), dir
}

func answer(state string) string {
	return fmt.Sprintf(`printf '%%s' '{"version":1,"state":"%s","remote":"bob","target":{"name":"reviewer"}}'`, state)
}

func readJSON(t *testing.T, path string) any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatalf("%s: %v", data, err)
	}
	return value
}

func TestRequestIsOneJSONDocumentOnStdinAndTheCommandIsMessageJSON(t *testing.T) {
	outcome, dir := run(t, answer("sent"), message, 10*time.Second)
	if outcome.Kind != Sent {
		t.Fatalf("outcome %+v", outcome)
	}
	if argv, _ := os.ReadFile(filepath.Join(dir, "argv")); string(argv) != "message --json " {
		t.Fatalf("argv %q", argv)
	}
	want := map[string]any{
		"version": 1.0, "remote": "bob", "requestId": "55555555-5555-4555-8555-555555555555",
		"createdAtMs": 1_700_000_000_000.0,
		"from":        map[string]any{"id": "11111111-1111-4111-8111-111111111111", "name": "Ben"},
		"target":      map[string]any{"name": "reviewer"}, "message": "hello",
		"reply": map[string]any{"requestId": "req_55555555-5555-4555-8555-555555555555", "receipt": "v2_receipt"},
	}
	if got := readJSON(t, filepath.Join(dir, "stdin")); !reflect.DeepEqual(got, want) {
		t.Fatalf("stdin %#v", got)
	}
}

func TestRemoteChildReceivesTheAbsoluteCoreCallback(t *testing.T) {
	expected, err := os.Executable()
	if err != nil || !filepath.IsAbs(expected) {
		t.Fatalf("core executable %q %v", expected, err)
	}
	dir := t.TempDir()
	callback := filepath.Join(dir, "callback")
	outcome, _ := run(t, fmt.Sprintf("printf '%%s' \"$TMT_EXECUTABLE\" > %q\n%s", callback, answer("sent")), message, 10*time.Second)
	if outcome.Kind != Sent {
		t.Fatalf("outcome %+v", outcome)
	}
	if got, _ := os.ReadFile(callback); string(got) != expected {
		t.Fatalf("callback %q, want %q", got, expected)
	}
}

func TestTargetNamedByUUIDCarriesItsIDAndExpectedName(t *testing.T) {
	id := "7f0c2f2e-2b1a-4c1e-9d2a-0a1b2c3d4e5f"
	m := message
	m.TargetID = &id
	outcome, dir := run(t, answer("held"), m, 10*time.Second)
	if outcome.Kind != Held {
		t.Fatalf("outcome %+v", outcome)
	}
	got := readJSON(t, filepath.Join(dir, "stdin")).(map[string]any)["target"]
	if !reflect.DeepEqual(got, map[string]any{"id": id, "name": "reviewer"}) {
		t.Fatalf("target %#v", got)
	}
}

func TestEveryAnswerStateMapsAndOnlyAFixedReasonIsKept(t *testing.T) {
	code := func(s string) *string { return &s }
	for _, tc := range []struct {
		state, reason string
		want          Outcome
	}{
		{"sent", "", Outcome{Kind: Sent}},
		{"held", "", Outcome{Kind: Held}},
		{"refused", "REMOTE_AGENT_NOT_FOUND", Outcome{Kind: Refused, Reason: code("REMOTE_AGENT_NOT_FOUND")}},
		{"unconfirmed", "REMOTE_CLOUD_UNCONFIRMED", Outcome{Kind: Unconfirmed, Reason: code("REMOTE_CLOUD_UNCONFIRMED")}},
		{"unavailable", "not a fixed code", Outcome{Kind: Unavailable}},
	} {
		reason := ""
		if tc.reason != "" {
			reason = fmt.Sprintf(`,"reason":"%s"`, tc.reason)
		}
		body := fmt.Sprintf(`printf '%%s' '{"version":1,"state":"%s","remote":"bob","target":{"name":"reviewer"}%s}'`, tc.state, reason)
		if got, _ := run(t, body, message, 10*time.Second); !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%s: %+v", tc.state, got)
		}
	}
}

func TestErrorEnvelopeWithNonzeroExitMeansNothingWasSent(t *testing.T) {
	got, _ := run(t, `printf '%s' '{"error":{"code":"REMOTE_CLOUD_MESSAGE_TOO_LARGE","message":"x"}}'; exit 1`, message, 10*time.Second)
	if got != (Outcome{Kind: NotSent, Code: "REMOTE_CLOUD_MESSAGE_TOO_LARGE"}) {
		t.Fatalf("outcome %+v", got)
	}
}

func TestAnythingThatMayHaveSentIsUnknown(t *testing.T) {
	for _, body := range []string{
		"exit 0",
		`printf '%s' 'not json'`,
		`printf '%s' '{"version":2,"state":"sent","remote":"bob"}'`,
		`printf '%s' '{"version":1,"state":"sent","remote":"other"}'`,
		`printf '%s' '{"version":1,"state":"maybe","remote":"bob"}'`,
		`printf '%s' '{"error":{"code":"REMOTE_X"}}'`,
		`printf '%s' '{"error":{"code":"lower case"}}'; exit 1`,
		"exit 3",
	} {
		if got, _ := run(t, body, message, 10*time.Second); got.Kind != Unknown {
			t.Fatalf("%s: %+v", body, got)
		}
	}
}

func TestCommandThatDoesNotAnswerInTimeIsUnknown(t *testing.T) {
	got, _ := run(t, "sleep 30", message, 300*time.Millisecond)
	if got != (Outcome{Kind: Unknown, Detail: "Remote did not answer in time"}) {
		t.Fatalf("outcome %+v", got)
	}
}

func TestProgramThatCannotStartSentNothing(t *testing.T) {
	got := Send(t.Context(), process.Runner{}, "/nonexistent/tmt-remote", home.Root{Dir: t.TempDir()}, message, 5*time.Second)
	if got != (Outcome{Kind: NotSent, Code: "REMOTE_UNAVAILABLE"}) {
		t.Fatalf("outcome %+v", got)
	}
}
