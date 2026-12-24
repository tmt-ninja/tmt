//go:build darwin || linux

package pty

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

func TestTerminalStateAndResumeUseExactPrivateMember(t *testing.T) {
	address := jobFixture(t, ports.ProcessSpec{Path: "/bin/sh", Args: []string{
		"-c", "read start; kill -STOP $$; printf 'continued\\n'; read end; exit 7",
	}}, 15*time.Second)
	root, client, identity, binding := publishPrivateJobBinding(t, address)
	initial, err := ReadTerminalState(t.Context(), root, identity, binding)
	if err != nil || initial.Paused || initial.Ended != nil || initial.Shell {
		t.Fatalf("running member = %+v, %v", initial, err)
	}
	requireTerminalProbe(t, initial.Probe, binding, identity, true)
	sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("start\r")})
	control := connectMemberService(t, address)
	waitMemberPaused(t, control, true)

	wrong := binding
	wrong.ID = "different"
	if state, err := ReadTerminalState(t.Context(), root, identity, wrong); !errors.Is(err, ErrTerminalUnverified) ||
		state.Probe.State != core.EndpointProbeUnknown || len(state.Probe.Panes) != 0 {
		t.Fatalf("unverified member exposed a probe: %+v, %v", state, err)
	}
	if err := ResumeTerminal(t.Context(), root, identity, wrong); !errors.Is(err, ErrTerminalUnverified) {
		t.Fatalf("changed binding resume = %v", err)
	}
	paused, err := ReadTerminalState(t.Context(), root, identity, binding)
	if err != nil || !paused.Paused {
		t.Fatalf("member changed after wrong-binding resume: %+v, %v", paused, err)
	}
	// A read of a running member starts no program: the runner that it hands on
	// still offers the native reads (#9080).
	if member, _, err := openTerminalState(t.Context(), root, identity, binding, false, nativeOnly{}); err != nil {
		t.Fatalf("a native read = %v", err)
	} else {
		_ = member.Close()
	}
	for range 2 {
		if err := ResumeTerminal(t.Context(), root, identity, binding); err != nil {
			t.Fatal(err)
		}
	}
	waitMemberOutput(t, client, "continued")
	sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("end\r")})
	waitRelaunchExit(t, client, 7)
	ended, err := ReadTerminalState(t.Context(), root, identity, binding)
	if err != nil || ended.Paused || ended.Ended == nil || *ended.Ended != (ptyprotocol.Exit{Kind: ptyprotocol.ExitCode, Value: 7}) {
		t.Fatalf("ended member = %+v, %v", ended, err)
	}
	requireTerminalProbe(t, ended.Probe, binding, identity, false)
	if err := ResumeTerminal(t.Context(), root, identity, binding); err != nil {
		t.Fatalf("idempotent ended resume: %v", err)
	}

	if _, err := RelaunchTerminal(t.Context(), root, identity, binding, ptyprotocol.RelaunchShell,
		[]string{"/bin/sh", "-c", "read end"}); err != nil {
		t.Fatal(err)
	}
	shell, err := ReadTerminalState(t.Context(), root, identity, binding)
	if err != nil || !shell.Shell || shell.Ended != nil {
		t.Fatalf("kept shell = %+v, %v", shell, err)
	}
	requireTerminalProbe(t, shell.Probe, binding, identity, false)
	sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("end\r")})
	waitRelaunchExit(t, client, 0)
}

// nativeOnly has the native reads of the product's runner and starts nothing.
type nativeOnly struct{ process.Runner }

func (nativeOnly) Run(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
	return ports.Bounded{}, errors.New("a program was started for a native read")
}

// A process table that comes too late is a busy computer, not a silent
// terminal, which a person may agree to end (#9080).
func TestALateProcessTableIsNoSilentTerminal(t *testing.T) {
	late := causeRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
		return ports.Bounded{}, context.DeadlineExceeded
	})
	if _, err := readTree(t.Context(), runtime.Observer{Process: late}, 1); !errors.Is(err, ErrHostBusy) || TerminalSilent(err) {
		t.Fatalf("a late process table = %v", err)
	}
}

func requireTerminalProbe(t *testing.T, probe core.EndpointProbe, binding core.Binding, identity core.Identity, running bool) {
	t.Helper()
	if probe.State != core.EndpointProbeLive || probe.Server != binding.Server || len(probe.Panes) != 1 {
		t.Fatalf("incomplete verified probe: %+v", probe)
	}
	pane := probe.Panes[0]
	if pane.ID != binding.PaneID || pane.PID != binding.PanePID || pane.Marker == nil || *pane.Marker != binding.Marker(identity) {
		t.Fatalf("probe did not preserve the authenticated pane marker: %+v", pane)
	}
	if running {
		if pane.Incarnation == nil || *pane.Incarnation != *binding.PaneIncarnation {
			t.Fatalf("probe did not preserve the observed live start: %+v", pane)
		}
	} else if pane.Incarnation != nil {
		t.Fatalf("kept terminal reported a live pane incarnation: %+v", pane)
	}
}

// Native conditional_clear on a built-in member (tmt rm of an ended member):
// only the exact binding's marker is cleared, and an ended member stays
// verifiable until then.
func TestClearMemberBindingClearsOnlyTheExactEndedMarker(t *testing.T) {
	address := jobFixture(t, ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", "read end; exit 3"}}, 15*time.Second)
	root, client, identity, binding := publishPrivateJobBinding(t, address)
	// Production publishes under the binding ID (MemberCallerEvidence.PublishBinding).
	state := memberControl(t, client, ptyprotocol.Control{Tag: ptyprotocol.ControlInspect})
	fixtureKey := "worker"
	if state.Marker == nil {
		t.Fatalf("fixture member has no marker: %+v", state)
	}
	if reply := memberControl(t, client, ptyprotocol.Control{Tag: ptyprotocol.ControlPublishIf, PanePID: state.PanePID,
		Key: string(binding.ID), ExpectedKey: &fixtureKey, Marker: *state.Marker}); !reply.Applied {
		t.Fatalf("rekeyed binding refused: %+v", reply)
	}
	sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("end\r")})
	waitRelaunchExit(t, client, 3)
	wrong := binding
	wrong.ID = "different"
	if applied, err := ClearMemberBinding(t.Context(), root, identity, wrong); applied || !errors.Is(err, ErrTerminalUnverified) {
		t.Fatalf("changed binding clear = %t, %v", applied, err)
	}
	ended, err := ReadTerminalState(t.Context(), root, identity, binding)
	if err != nil || ended.Ended == nil {
		t.Fatalf("ended member = %+v, %v", ended, err)
	}
	requireTerminalProbe(t, ended.Probe, binding, identity, false)
	if applied, err := ClearMemberBinding(t.Context(), root, identity, binding); !applied || err != nil {
		t.Fatalf("exact clear = %t, %v", applied, err)
	}
	if _, err := ReadTerminalState(t.Context(), root, identity, binding); !errors.Is(err, ErrTerminalUnverified) {
		t.Fatalf("cleared member still verifies its binding: %v", err)
	}
}
