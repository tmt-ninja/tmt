package workspace

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// A member counts as back only when its own agent process lives in the new
// place and stays there. The record of an old agent never passes for it.
func TestAStartCountsOnlyWhenItsAgentStaysAlive(t *testing.T) {
	observer := runtime.Observer{Process: process.Runner{}}
	incarnation := func(pid int) core.ProcessIncarnation {
		seen, err := observer.Observe(t.Context(), pid)
		if err != nil || seen.State != runtime.Alive {
			t.Fatalf("process %d: %+v, %v", pid, seen, err)
		}
		return core.ProcessIncarnation{PID: uint64(pid), StartIdentity: seen.Incarnation.Start}
	}
	alive := incarnation(os.Getpid())
	child := exec.CommandContext(t.Context(), "/bin/sleep", "60")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	gone := incarnation(child.Process.Pid)
	_ = child.Process.Kill()
	_ = child.Wait()

	record := func(server uint64, state string, agent core.ProcessIncarnation) *core.Binding {
		return &core.Binding{PaneID: "%1", Server: core.ServerEvidence{Host: "tmux", PID: server},
			Session: core.BindingSessionState{RuntimeState: state, Runtime: &agent}}
	}
	member := func() *startedMember {
		return &startedMember{here: func(b core.Binding) bool { return b.Server.PID == 2 && b.PaneID == "%1" }}
	}
	begin := time.Now()
	for _, step := range []struct {
		name    string
		binding *core.Binding
		after   time.Duration
		member  *startedMember
		want    startPhase
	}{
		{"no record", nil, 0, member(), startPending},
		{"the old agent lives, same pane ID on the old server", record(1, "running", alive), time.Hour, member(), startWaiting},
		{"the old agent ended, same pane ID on the old server", record(1, "running", gone), time.Hour, member(), startPending},
		{"the record says running, but nobody lives", record(2, "running", gone), time.Hour, member(), startPending},
		{"just seen", record(2, "running", alive), 0, member(), startPending},
		{"an earlier end in the same pane is not this start", record(2, "ended", gone), 0, member(), startPending},
		{"an answered start whose agent ended", record(2, "ended", gone), 0,
			func() *startedMember { m := member(); m.answered = true; return m }(), startEnded},
		{"the old agent lives in a pane with the same ID", record(2, "running", alive), time.Hour,
			func() *startedMember { m := member(); m.before = &alive; return m }(), startWaiting},
		{"the command ended", nil, 0, func() *startedMember { m := member(); m.ended = func() bool { return true }; return m }(), startEnded},
	} {
		if got := step.member.phase(t.Context(), observer, step.binding, begin.Add(step.after)); got != step.want {
			t.Errorf("%s: phase %d, want %d", step.name, got, step.want)
		}
	}

	closing, over := member(), false
	closing.answered, closing.closing = true, func(context.Context, core.Binding) bool { return !over }
	for _, step := range []struct {
		name  string
		over  bool
		after time.Duration
		want  startPhase
	}{
		{"the agent ended, its command did not", false, 0, startPending},
		{"nor a moment later", false, startSettle - time.Millisecond, startPending},
		{"now it did", true, startSettle - time.Millisecond, startEnded},
		{"it never does", false, startSettle, startEnded},
	} {
		over = step.over
		if got := closing.phase(t.Context(), observer, record(2, "ended", gone), begin.Add(step.after)); got != step.want {
			t.Errorf("%s: phase %d, want %d", step.name, got, step.want)
		}
	}

	back := member()
	for _, step := range []struct {
		agent core.ProcessIncarnation
		after time.Duration
		want  startPhase
	}{{alive, 0, startPending}, {alive, startSettle - time.Millisecond, startPending}, {alive, startSettle, startRuns}, {gone, startSettle, startEnded}} {
		if got := back.phase(t.Context(), observer, record(2, "running", step.agent), begin.Add(step.after)); got != step.want {
			t.Errorf("after %v: phase %d, want %d", step.after, got, step.want)
		}
	}
}

func TestAFailedStartNamesTheCommandThatWorks(t *testing.T) {
	member := startedMember{look: "its pane shows why", retry: func(flag string) string { return "tmt resume " + flag }}
	stale := uint64(1)
	if got := member.failure(&core.ResumeSession{StaleAtMs: &stale}, ""); got.Status != "failed" || *got.Retry != "tmt resume " ||
		!strings.Contains(got.Message, "conversation could not be opened; its pane shows why; tmt resume )") {
		t.Errorf("a lost conversation: %+v", got)
	}
	if got := member.failure(nil, ""); *got.Retry != "tmt resume " || !strings.Contains(got.Message, "it did not start") {
		t.Errorf("a start that never ran: %+v", got)
	}
	member.since = time.Now()
	if got := member.failure(nil, ""); !strings.Contains(got.Message, "it did not stay running") {
		t.Errorf("a start that ended: %+v", got)
	}
}

func TestARestoreRepeatsTheReasonThatAStartLeft(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	TellStartRefusal(root, "Ann", "no restore waits")
	if entries, _ := os.ReadDir(root.Dir); len(entries) != 0 {
		t.Fatalf("a start outside a restore left %v", entries)
	}
	done := openStartRefusals(root)
	asked := stepTime(time.Now())
	TellStartRefusal(root, "ann", "Could not verify\n  the \x1b[31mbinding.")
	reason := startRefusal(root, "Ann", asked)
	if !strings.HasPrefix(reason, "Could not verify the ") || strings.ContainsAny(reason, "\x1b\n") || strings.HasSuffix(reason, ".") {
		t.Errorf("the reason is %q", reason)
	}
	if early := startRefusal(root, "Ann", asked+60_000); early != "" {
		t.Errorf("a later start took the old reason %q", early)
	}
	member := startedMember{look: "its pane shows why", retry: func(string) string { return "tmt resume -- Ann" }}
	if got := member.failure(nil, "Pane is taken"); got.Message != "failed (it did not start; Pane is taken; tmt resume -- Ann)" {
		t.Errorf("the row says %q", got.Message)
	}
	TellStartRefusal(root, "bob", strings.Repeat("é", startRefusalLimit))
	if long := startRefusal(root, "bob", asked); !utf8.ValidString(long) || len(long) > startRefusalLimit+len("…") {
		t.Errorf("a long reason has %d bytes", len(long))
	}
	done()
	if entries, _ := os.ReadDir(root.Dir); len(entries) != 0 {
		t.Errorf("the restore left %v", entries)
	}
}
