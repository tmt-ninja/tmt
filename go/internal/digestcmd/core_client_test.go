package digestcmd

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type observedCore func(context.Context, ports.ProcessSpec) (ports.Bounded, error)

func (observe observedCore) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	return observe(ctx, spec)
}

func TestCoreClockUsesPublicAPIAndRequiresTheExactParentAndToken(t *testing.T) {
	for _, row := range []struct {
		name, response, code string
		status               int
		err                  error
	}{
		{"exact", `{"schemaVersion":1,"state":"running","holder":{"token":"exact","pid":42}}`, "", 0, nil},
		{"token", `{"schemaVersion":1,"state":"running","holder":{"token":"other","pid":42}}`, "DIGEST_CLOCK_LOST", 0, nil},
		{"parent", `{"schemaVersion":1,"state":"running","holder":{"token":"exact","pid":43}}`, "DIGEST_CLOCK_LOST", 0, nil},
		{"state", `{"schemaVersion":1,"state":"unconfirmed","holder":{"token":"exact","pid":42}}`, "DIGEST_CLOCK_LOST", 0, nil},
		{"version", `{"schemaVersion":2,"state":"running","holder":{"token":"exact","pid":42}}`, "DIGEST_CLOCK_LOST", 0, nil},
		{"response", "not JSON", "CORE_RESPONSE_INVALID", 0, nil},
		{"api failure", `{"error":{"code":"STORAGE_BUSY","message":"Busy"}}`, "STORAGE_BUSY", 1, nil},
		{"spawn failure", "", "CORE_UNAVAILABLE", 0, process.ErrChildNotStarted},
		{"uncertain deadline", "", "CORE_UNAVAILABLE", 0, errors.Join(context.DeadlineExceeded, process.ErrChildCleanupUnconfirmed)},
	} {
		t.Run(row.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "fake-core")
			calls := 0
			client := coreClient{program: path, runner: observedCore(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				calls++
				if spec.Path != path || !slices.Equal(spec.Args, []string{"api"}) ||
					string(spec.Stdin) != `{"version":1,"operation":"tick.status","input":{}}` ||
					spec.Timeout != 15*time.Second || spec.MaxOut != 1<<20 {
					t.Fatalf("unexpected Core call: %s %q %s %s %d", spec.Path, spec.Args, spec.Stdin, spec.Timeout, spec.MaxOut)
				}
				return ports.Bounded{ExitCode: row.status, Stdout: []byte(row.response)}, row.err
			})}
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
		err  error
	}
	sent   [][]byte
	closed bool
}

func (s *fakeCoreSession) Exchange(_ context.Context, input []byte) ([]byte, error) {
	s.sent = append(s.sent, input)
	reply := s.replies[0]
	s.replies = s.replies[1:]
	return []byte(reply.body), reply.err
}

func (s *fakeCoreSession) Close() error {
	s.closed = true
	return nil
}

func TestPersistentCoreAPIKeepsOrdinaryErrorsAndNeverReplays(t *testing.T) {
	first := &fakeCoreSession{replies: []struct {
		body string
		err  error
	}{
		{body: `{"error":{"code":"STORAGE_BUSY","message":"Busy"}}`},
		{err: context.DeadlineExceeded},
	}}
	second := &fakeCoreSession{replies: []struct {
		body string
		err  error
	}{
		{body: `{"error":{"code":"API_SESSION_STALE","message":"Stale"}}`},
	}}
	third := &fakeCoreSession{replies: []struct {
		body string
		err  error
	}{
		{body: `{"version":1}`},
	}}
	sessions := []*fakeCoreSession{first, second, third}
	dials, captures := 0, 0
	client := (coreClient{program: "/fake-core", runner: observedCore(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		captures++
		if string(spec.Stdin) != `{"version":1,"operation":"capabilities","input":{}}` {
			t.Fatalf("unexpected one-shot call: %q", spec.Stdin)
		}
		return ports.Bounded{Stdout: []byte(`{"session":{"framing":"ndjson"}}`)}, nil
	})}).persistent(func(context.Context, string) (coreLineSession, error) {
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
	client := (coreClient{program: "/fake-core", runner: observedCore(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		captures = append(captures, string(spec.Stdin))
		return ports.Bounded{Stdout: []byte(`{"version":1}`)}, nil
	})}).persistent(func(context.Context, string) (coreLineSession, error) {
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
