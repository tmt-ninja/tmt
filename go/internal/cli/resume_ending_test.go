package cli

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// An agent that lost its pane needs a moment to end (#8875). The pane's own
// host decides which agent is ending; one in a living pane is never waited for.
func TestResumeWaitsOnlyForAnAgentWhosePaneIsGone(t *testing.T) {
	const start = "ps-v1:Sun Jan 2 00:00:00 2000"
	agent, owner := core.ProcessIncarnation{PID: 300, StartIdentity: start}, core.ProcessIncarnation{PID: 200, StartIdentity: start}
	snapshot := core.ResumeSnapshot{Identity: core.Identity{ID: "id", Name: "Worker", CanonicalName: "worker"},
		PriorBinding: &core.Binding{ID: "binding", IdentityID: "id", PaneID: "pty_a",
			Server:  core.ServerEvidence{Host: "pty", ID: "server", PID: 100, StartTime: start},
			Session: core.BindingSessionState{RuntimeState: "running", Runtime: &agent, LaunchOwner: &owner}}}
	for _, test := range []struct {
		name  string
		host  runtime.State // of the supervisor
		ends  map[int]int   // reads of a process that still find it
		want  bool
		fails string
		text  bool
	}{
		{"both processes end", runtime.Gone, map[int]int{300: 3, 200: 5}, true, "", true},
		{"the launcher still writes the end", runtime.Gone, map[int]int{200: 4}, true, "", true},
		{"the agent never ends", runtime.Gone, map[int]int{300: 1 << 30}, false, "process 300", true},
		{"the host does not answer", runtime.Unknown, map[int]int{300: 1 << 30}, false, "", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			reads := map[int]int{}
			b := bindingCLI{process: func(_ context.Context, pid int) (runtime.Observation, error) {
				if pid == 100 {
					return runtime.Observation{State: test.host}, nil
				}
				if reads[pid]++; reads[pid] <= test.ends[pid] {
					return runtime.Observation{State: runtime.Alive, Incarnation: runtime.Incarnation{PID: pid, Start: start}}, nil
				}
				return runtime.Observation{State: runtime.Gone}, nil
			}}
			limit := 10 * time.Second
			if test.fails != "" {
				limit = 120 * time.Millisecond
			}
			var stderr bytes.Buffer
			ended, failure := b.awaitEndingAgent(t.Context(), snapshot, limit, &stderr)
			if ended != test.want || (failure != nil) != (test.fails != "") || (stderr.Len() > 0) != test.text {
				t.Fatalf("ended=%t failure=%+v stderr=%q", ended, failure, &stderr)
			}
			if failure != nil && (failure.Code != "RUNTIME_CONFLICT" || !strings.Contains(failure.Message, test.fails) ||
				!strings.Contains(failure.Suggestion, "kill 300; then run: ")) {
				t.Fatalf("failure = %+v", failure)
			}
			if ended && (reads[300] <= test.ends[300] || reads[200] <= test.ends[200]) {
				t.Fatalf("started before both processes had ended: %v", reads)
			}
		})
	}
}

// A failed read of the recorded process is no proof that the agent has ended,
// and a suspended agent does not end by waiting (#8964).
func TestResumeRefusesAnUnboundAgentThatIsNotProvenGone(t *testing.T) {
	const start, session = "ps-v1:Sun Jan 2 00:00:00 2000", "session"
	alive := runtime.Incarnation{PID: 300, Start: start}
	for _, test := range []struct {
		name   string
		read   func(int) (runtime.Observation, error) // by the number of the read
		waited bool
		says   []string
	}{
		{"gone", func(int) (runtime.Observation, error) { return runtime.Observation{State: runtime.Gone}, nil }, false, nil},
		{"its number was reused", func(int) (runtime.Observation, error) {
			return runtime.Observation{State: runtime.Alive, Incarnation: runtime.Incarnation{PID: 300, Start: "ps-v1:Mon Jan 3 00:00:00 2000"}}, nil
		}, false, nil},
		{"one failed read", func(n int) (runtime.Observation, error) {
			if n < 3 {
				return runtime.Observation{}, errors.New("no answer")
			}
			return runtime.Observation{State: runtime.Gone}, nil
		}, true, nil},
		{"every read fails", func(int) (runtime.Observation, error) { return runtime.Observation{}, errors.New("no answer") }, true,
			[]string{"cannot confirm", "ps -p 300; then run: again"}},
		{"it runs", func(int) (runtime.Observation, error) {
			return runtime.Observation{State: runtime.Alive, Incarnation: alive}, nil
		}, true, []string{"still runs in process 300", "kill 300; then run: again"}},
		{"it is suspended", func(int) (runtime.Observation, error) {
			return runtime.Observation{State: runtime.Suspended, Incarnation: alive}, nil
		}, false, []string{"is suspended in process 300", "with: fg; then exit it; then run: again"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			reads := 0
			store, err := storage.Open(t.Context(), storagetest.Seed(t, filepath.Join(t.TempDir(), "state")))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			id := core.IdentityID("04de7153-8b12-4665-8fba-718e358fa68c")
			if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
				return tx.Identities().Insert(core.Identity{ID: id, Name: "Worker", CanonicalName: "worker", Lifetime: core.LifetimeSaved}, 1000)
			}); err != nil {
				t.Fatal(err)
			}
			b := bindingCLI{store: detachedStore{store, core.ProcessIncarnation{PID: 300, StartIdentity: start}},
				process: func(context.Context, int) (runtime.Observation, error) { reads++; return test.read(reads) }}
			snapshot := core.ResumeSnapshot{Identity: core.Identity{ID: id, Name: "Worker"},
				Selected: &core.ResumeSession{Driver: core.DriverCodex, Mode: "embedded", ProviderSession: session}}
			var stderr bytes.Buffer
			waited, failure := b.awaitUnboundAgent(t.Context(), snapshot, 150*time.Millisecond, "again", &stderr)
			if waited != test.waited || (stderr.Len() > 0) != test.waited || (failure != nil) != (test.says != nil) {
				t.Fatalf("waited=%t failure=%+v stderr=%q", waited, failure, &stderr)
			}
			for _, words := range test.says {
				if failure.Status != 5 || !strings.Contains(failure.Message+" "+failure.Suggestion, words) {
					t.Errorf("missing %q in %+v", words, failure)
				}
			}
		})
	}
}

// detachedStore answers one detached agent for every session.
type detachedStore struct {
	ports.Store
	agent core.ProcessIncarnation
}

func (s detachedStore) Read(ctx context.Context, read func(ports.StoreTx) error) error {
	return s.Store.Read(ctx, func(tx ports.StoreTx) error { return read(detachedTx{tx, s.agent}) })
}

type detachedTx struct {
	ports.StoreTx
	agent core.ProcessIncarnation
}

func (t detachedTx) Bindings() ports.BindingRepo {
	return detachedBindings{t.StoreTx.Bindings(), t.agent}
}

type detachedBindings struct {
	ports.BindingRepo
	agent core.ProcessIncarnation
}

func (b detachedBindings) FindDetachedAgent(core.IdentityID, string) (*core.ProcessIncarnation, error) {
	return &b.agent, nil
}
