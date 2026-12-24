package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type proofRecords struct {
	ports.StoreTx
	ports.BindingRepo
	binding *core.Binding
}

func (r proofRecords) Bindings() ports.BindingRepo { return r }
func (r proofRecords) ReadResume(core.IdentityID) (*core.ResumeSnapshot, error) {
	return &core.ResumeSnapshot{}, nil
}

func (r proofRecords) FindByIdentity(core.IdentityID) (*core.Binding, error) { return r.binding, nil }

// proofProcess names a live process; proofProgram starts one under this test
// process, which stands for the member's launcher.
func proofProcess(t *testing.T, observer runtime.Observer, pid int) *core.ProcessIncarnation {
	t.Helper()
	seen, err := observer.Observe(t.Context(), pid)
	if err != nil || seen.State != runtime.Alive {
		t.Fatalf("process %d: %+v, %v", pid, seen, err)
	}
	return &core.ProcessIncarnation{PID: uint64(pid), StartIdentity: seen.Incarnation.Start}
}

func proofProgram(t *testing.T, observer runtime.Observer) *core.ProcessIncarnation {
	t.Helper()
	command := exec.CommandContext(t.Context(), "/bin/sleep", "60")
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = command.Process.Kill(); _ = command.Wait() })
	return proofProcess(t, observer, command.Process.Pid)
}

// Only the member's own program in its own terminal passes, whatever its hooks
// wrote in between.
func TestProveAgent(t *testing.T) {
	observer := runtime.Observer{Process: process.Runner{}}
	terminal, launcher := proofProcess(t, observer, os.Getppid()), proofProcess(t, observer, os.Getpid())
	program, other := proofProgram(t, observer), proofProgram(t, observer)
	known := core.Binding{ID: "binding", IdentityID: "identity", PaneID: "pane", PanePID: terminal.PID}
	known.Session.Runtime, known.Session.LaunchOwner, known.Session.RuntimeState = program, launcher, "running"
	active := func(context.Context) core.BindingEvidence { return core.BindingActive }
	for _, tc := range []struct {
		name     string
		known    func(*core.Binding)
		now      func(*core.Binding)
		endpoint func(context.Context) core.BindingEvidence
		want     error
		gone     bool
	}{
		{name: "the same agent"},
		{name: "its hooks wrote a state and another conversation", now: func(b *core.Binding) {
			b.Session.RuntimeState, b.Session.LastTransition, b.Session.ProviderSessionID = "unknown", new("ended"), new("another")
		}},
		{name: "another process in the record", now: func(b *core.Binding) { b.Session.Runtime = other }, want: errAgentReplaced},
		{name: "another start of that process number", now: func(b *core.Binding) {
			b.Session.Runtime = &core.ProcessIncarnation{PID: program.PID, StartIdentity: "ps-v1:Mon Jan 1 00:00:00 2001"}
		}, want: errAgentReplaced},
		{name: "another terminal in the record", now: func(b *core.Binding) { b.PaneID = "other" }, want: errAgentReplaced},
		{name: "another binding", now: func(b *core.Binding) { b.ID = "other" }, want: errAgentReplaced},
		{name: "a process that another launcher started", known: func(b *core.Binding) { b.Session.LaunchOwner = other }, want: errAgentUnproven},
		{name: "a launcher outside the terminal", known: func(b *core.Binding) { b.PanePID = other.PID }, want: errAgentUnproven},
		{name: "no recorded launch", known: func(b *core.Binding) { b.Session.LaunchOwner = nil }, want: errAgentUnproven},
		{name: "a terminal that does not answer", endpoint: func(context.Context) core.BindingEvidence { return core.BindingUnknown }, want: errTerminalChanged},
		{name: "ended", known: func(b *core.Binding) {
			b.Session.Runtime = &core.ProcessIncarnation{PID: program.PID, StartIdentity: "ps-v1:Mon Jan 1 00:00:00 2001"}
		}, gone: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			expected := known
			if tc.known != nil {
				tc.known(&expected)
			}
			now := expected
			if tc.now != nil {
				tc.now(&now)
			}
			endpoint := active
			if tc.endpoint != nil {
				endpoint = tc.endpoint
			}
			found, err := proveAgent(t.Context(), proofRecords{binding: &now}, observer, endpoint, expected)
			if !errors.Is(err, tc.want) || found.gone != tc.gone {
				t.Fatalf("proof = gone %t, %v; want gone %t, %v", found.gone, err, tc.gone, tc.want)
			}
		})
	}
}
