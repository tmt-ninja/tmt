package digestcmd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

func TestCoreClockUsesPublicAPIAndRequiresTheExactParentAndToken(t *testing.T) {
	for _, row := range []struct {
		name, response, code string
		status               int
		err                  *invoke.Error
	}{
		{"exact", `{"schemaVersion":1,"state":"running","holder":{"token":"exact","pid":42}}`, "", 0, nil},
		{"token", `{"schemaVersion":1,"state":"running","holder":{"token":"other","pid":42}}`, "DIGEST_CLOCK_LOST", 0, nil},
		{"parent", `{"schemaVersion":1,"state":"running","holder":{"token":"exact","pid":43}}`, "DIGEST_CLOCK_LOST", 0, nil},
		{"state", `{"schemaVersion":1,"state":"unconfirmed","holder":{"token":"exact","pid":42}}`, "DIGEST_CLOCK_LOST", 0, nil},
		{"version", `{"schemaVersion":2,"state":"running","holder":{"token":"exact","pid":42}}`, "DIGEST_CLOCK_LOST", 0, nil},
		{"response", "not JSON", "CORE_RESPONSE_INVALID", 0, nil},
		{"api failure", `{"error":{"code":"STORAGE_BUSY","message":"Busy"}}`, "STORAGE_BUSY", 1, nil},
		{"spawn failure", "", "CORE_UNAVAILABLE", 0, &invoke.Error{Kind: invoke.FailureSpawn}},
		{"uncertain deadline", "", "CORE_UNAVAILABLE", 0, &invoke.Error{Kind: invoke.FailureDeadline, Cleanup: invoke.CleanupUnconfirmed}},
	} {
		t.Run(row.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "fake-core")
			calls := 0
			client := coreClient{program: path, run: func(spec invoke.Request, _ func() bool) (*invoke.Output, *invoke.Error) {
				calls++
				if spec.Program != path || !slices.Equal(spec.Args, []string{"api"}) ||
					string(spec.Input) != `{"version":1,"operation":"tick.status","input":{}}` ||
					time.Until(spec.Deadline) > 15*time.Second || spec.MaxStreamBytes != 1<<20 {
					t.Fatalf("unexpected Core call: %s %q %s %s %d", spec.Program, spec.Args, spec.Input, time.Until(spec.Deadline), spec.MaxStreamBytes)
				}
				return &invoke.Output{Status: invoke.ExitStatus{Code: row.status}, Stdout: []byte(row.response)}, row.err
			}}
			failure := client.verifyClock(t.Context(), "exact", 42)
			if calls != 1 || (failure == nil) != (row.code == "") || (failure != nil && failure.Code != row.code) {
				t.Fatalf("calls = %d, failure = %+v, want one call and code %q", calls, failure, row.code)
			}
			if row.name == "uncertain deadline" && failure.Message != "Invocation failed: Deadline (cleanup unconfirmed; outcome unknown)" {
				t.Fatalf("uncertain failure = %+v", failure)
			}
		})
	}
}

type fakeCoreSession struct {
	replies []struct {
		body string
		err  *invoke.Error
	}
	sent   [][]byte
	closed bool
}

func (s *fakeCoreSession) Exchange(input []byte, _ time.Time, _ func() bool) ([]byte, *invoke.Error) {
	s.sent = append(s.sent, input)
	reply := s.replies[0]
	s.replies = s.replies[1:]
	return []byte(reply.body), reply.err
}

func (s *fakeCoreSession) Close(_ time.Time, _ func() bool) (*invoke.Output, *invoke.Error) {
	s.closed = true
	return nil, nil
}

func TestPersistentCoreAPIKeepsOrdinaryErrorsAndNeverReplays(t *testing.T) {
	first := &fakeCoreSession{replies: []struct {
		body string
		err  *invoke.Error
	}{
		{body: `{"error":{"code":"STORAGE_BUSY","message":"Busy"}}`},
		{err: &invoke.Error{Kind: invoke.FailureDeadline}},
	}}
	second := &fakeCoreSession{replies: []struct {
		body string
		err  *invoke.Error
	}{
		{body: `{"error":{"code":"API_SESSION_STALE","message":"Stale"}}`},
	}}
	third := &fakeCoreSession{replies: []struct {
		body string
		err  *invoke.Error
	}{
		{body: `{"version":1}`},
	}}
	sessions := []*fakeCoreSession{first, second, third}
	dials, captures := 0, 0
	client := (coreClient{program: "/fake-core", run: func(spec invoke.Request, _ func() bool) (*invoke.Output, *invoke.Error) {
		captures++
		if string(spec.Input) != `{"version":1,"operation":"capabilities","input":{}}` {
			t.Fatalf("unexpected one-shot call: %q", spec.Input)
		}
		return &invoke.Output{Stdout: []byte(`{"session":{"framing":"ndjson"}}`)}, nil
	}}).persistent(func(options invoke.LineChannelOptions, _ func() bool) (coreLineSession, *invoke.Error) {
		if options.Program != "/fake-core" || !slices.Equal(options.Args, []string{"api", "--session"}) ||
			options.MaxFrameBytes != 1<<20 || time.Until(options.Deadline) > 15*time.Second {
			t.Fatalf("unexpected session options: %+v", options)
		}
		if dials == len(sessions) {
			t.Fatal("unexpected new session")
		}
		session := sessions[dials]
		dials++
		return session, nil
	})
	defer client.session.close()

	for _, row := range []struct {
		operation, code string
		dials           int
		firstClosed     bool
	}{
		{"first", "STORAGE_BUSY", 1, false},
		{"failed-write", "CORE_UNAVAILABLE", 1, true},
		{"stale", "API_SESSION_STALE", 2, true},
		{"after-stale", "", 3, true},
	} {
		_, failure := client.api(t.Context(), row.operation, struct{}{})
		code := ""
		if failure != nil {
			code = failure.Code
		}
		if code != row.code || captures != 1 || dials != row.dials || first.closed != row.firstClosed {
			t.Fatalf("%s: code=%q captures=%d dials=%d first closed=%t", row.operation, code, captures, dials, first.closed)
		}
	}
	if len(first.sent) != 2 || len(second.sent) != 1 || len(third.sent) != 1 || !second.closed {
		t.Fatalf("unexpected session lifecycle: %d, %d, %d, stale closed=%t",
			len(first.sent), len(second.sent), len(third.sent), second.closed)
	}
}

func TestPersistentCoreAPIFallsBackOnlyWhenFramingIsAbsent(t *testing.T) {
	var captures []string
	client := (coreClient{program: "/fake-core", run: func(spec invoke.Request, _ func() bool) (*invoke.Output, *invoke.Error) {
		captures = append(captures, string(spec.Input))
		return &invoke.Output{Stdout: []byte(`{"version":1}`)}, nil
	}}).persistent(func(invoke.LineChannelOptions, func() bool) (coreLineSession, *invoke.Error) {
		t.Fatal("older Core must not start a persistent child")
		return nil, nil
	})
	for _, operation := range []string{"first", "second"} {
		if _, failure := client.api(t.Context(), operation, struct{}{}); failure != nil {
			t.Fatalf("%s: %+v", operation, failure)
		}
	}
	want := []string{
		`{"version":1,"operation":"capabilities","input":{}}`,
		`{"version":1,"operation":"first","input":{}}`,
		`{"version":1,"operation":"second","input":{}}`,
	}
	if !slices.Equal(captures, want) {
		t.Fatalf("one-shot captures = %q, want %q", captures, want)
	}
}

func TestPersistentCoreUsesSharedInvokeForARealPrivatePeer(t *testing.T) {
	root := t.TempDir()
	core := filepath.Join(root, "core-fixture")
	program := `#!/bin/sh
case "$*" in
api)
	IFS= read -r request || :
	case "$request" in
	*capabilities*) printf '%s\n' '{"session":{"framing":"ndjson"}}' ;;
	*) exit 2 ;;
	esac
	;;
'api --session')
	while IFS= read -r request; do
		printf '{"pid":%s}\n' "$$"
	done
	printf closed > "${0%/*}/closed"
	;;
*) exit 3 ;;
esac
`
	if err := os.WriteFile(core, []byte(program), 0700); err != nil {
		t.Fatal(err)
	}
	client := newCoreClient(core).persistent(dialCoreSession)
	defer client.session.close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	pid := 0
	for _, operation := range []string{"tick.status", "storage.root"} {
		reply, failure := client.api(ctx, operation, struct{}{})
		var report struct{ PID int }
		if failure != nil || json.Unmarshal(reply, &report) != nil || report.PID <= 0 {
			t.Fatalf("request %s: %s, %+v", operation, reply, failure)
		}
		if pid != 0 && pid != report.PID {
			t.Fatalf("request used a different API child: %d -> %d", pid, report.PID)
		}
		pid = report.PID
	}
	client.session.close()
	marker, err := os.ReadFile(filepath.Join(root, "closed"))
	if err != nil || string(marker) != "closed" {
		t.Fatalf("API child did not see EOF before being reaped: %q, %v", marker, err)
	}
}

func TestCoreDeadlineKeepsTheEarlierCallerBudget(t *testing.T) {
	want := time.Now().Add(time.Second)
	ctx, cancel := context.WithDeadline(t.Context(), want)
	if got := coreDeadline(ctx); !got.Equal(want) {
		t.Fatalf("request deadline = %v, want %v", got, want)
	}
	cancel()
	if !coreStop(ctx)() {
		t.Fatal("explicit cancellation cannot interrupt the invocation")
	}
}
