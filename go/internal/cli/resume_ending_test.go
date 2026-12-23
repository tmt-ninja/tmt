package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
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
