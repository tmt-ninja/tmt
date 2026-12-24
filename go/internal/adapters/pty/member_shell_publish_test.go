//go:build darwin || linux

package pty

import (
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func shellMarker(identity, binding string, pane uint32) string {
	return `{"name":"member","canonicalName":"member","identityId":"` + identity + `","bindingId":"` + binding +
		`","serverId":"3fa85f64-5717-4562-b3fc-2c963f66afa6","panePid":` + strconv.Itoa(int(pane)) + `}`
}

// keptShellPID asks the supervisor, and checks that it names its own child.
func keptShellPID(t *testing.T, client *TerminalConnection) uint32 {
	t.Helper()
	reply := memberControl(t, client, ptyprotocol.Control{Tag: ptyprotocol.ControlShellProcess})
	if reply.Tag != ptyprotocol.ReplyShellProcess || reply.PanePID == 0 {
		t.Fatalf("no shell runs: %+v", reply)
	}
	parent, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{Path: "/bin/ps", Args: []string{"-o", "ppid=", "-p", strconv.Itoa(int(reply.PanePID))}, Timeout: 5 * time.Second, MaxOut: 1 << 10})
	if err != nil || strings.TrimSpace(string(parent.Stdout)) != strconv.Itoa(os.Getpid()) {
		t.Fatalf("the reported shell %d is not this supervisor's child: %q, %v", reply.PanePID, parent.Stdout, err)
	}
	return reply.PanePID
}

func noShellProcess(t *testing.T, client *TerminalConnection, when string) {
	t.Helper()
	if reply := memberControl(t, client, ptyprotocol.Control{Tag: ptyprotocol.ControlShellProcess}); reply.Tag != ptyprotocol.ReplyShellProcess || reply.PanePID != 0 {
		t.Fatalf("a shell was reported %s: %+v", when, reply)
	}
}

// A shell opened on a kept terminal becomes the member's program only by its
// own publication. Every other one leaves the kept binding as it was.
func TestKeptShellPublication(t *testing.T) {
	address, pid := launchControlFixture(t)
	client := connectMemberService(t, address)
	inspect := ptyprotocol.Control{Tag: ptyprotocol.ControlInspect}
	original := shellMarker("identity", "binding", pid)
	if !memberControl(t, client, ptyprotocol.Control{Tag: ptyprotocol.ControlPublish, PanePID: pid, Key: "binding", Marker: original}).Applied {
		t.Fatal("initial marker not published")
	}
	noShellProcess(t, client, "while the member's program runs")
	sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("\r")})
	waitRelaunchExit(t, client, 3)
	noShellProcess(t, client, "after the program ended")
	openShell := ptyprotocol.Control{Tag: ptyprotocol.ControlRelaunch, RelaunchKind: ptyprotocol.RelaunchShell,
		Program: []string{"sh", "-c", "read line; exit 6"}}
	shellPID := func() uint32 { return keptShellPID(t, client) }
	key := "binding"
	publication := func(pane uint32) ptyprotocol.Control {
		return ptyprotocol.Control{Tag: ptyprotocol.ControlPublishIf, PanePID: pane, Key: "next",
			Marker: shellMarker("identity", "next", pane), ExpectedKey: &key}
	}
	refused := func(name string, request ptyprotocol.Control) {
		t.Helper()
		before := memberControl(t, client, inspect)
		if reply := memberControl(t, client, request); reply.Tag != ptyprotocol.ReplyApplied || reply.Applied {
			t.Fatalf("%s was published: %+v", name, reply)
		}
		after := memberControl(t, client, inspect)
		if after.PanePID != before.PanePID || after.Shell != before.Shell || after.Marker == nil || *after.Marker != original {
			t.Fatalf("%s changed the kept binding: %+v", name, after)
		}
	}

	if !memberControl(t, client, openShell).Applied {
		t.Fatal("kept shell was refused")
	}
	shell := shellPID()
	refused("a wrong pid", publication(shell+1))
	refused("a process outside the terminal", publication(uint32(os.Getpid())))
	other := "another"
	wrongKey := publication(shell)
	wrongKey.ExpectedKey = &other
	refused("another key", wrongKey)
	noKey := publication(shell)
	noKey.ExpectedKey = nil
	refused("no key", noKey)
	otherMember := publication(shell)
	otherMember.Marker = shellMarker("someone else", "next", shell)
	refused("another member", otherMember)
	unconditional := publication(shell)
	unconditional.Tag = ptyprotocol.ControlPublish
	refused("an unconditional publication", unconditional)

	sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("\r")})
	waitRelaunchExit(t, client, 6)
	noShellProcess(t, client, "after the shell ended")
	refused("an ended shell", publication(shell))

	// A second shell: the first one's publication is late.
	if !memberControl(t, client, openShell).Applied {
		t.Fatal("second shell was refused")
	}
	second := shellPID()
	refused("the shell before this one", publication(shell))
	if !memberControl(t, client, publication(second)).Applied {
		t.Fatal("the running shell's own publication was refused")
	}
	noShellProcess(t, client, "after the shell became the member's program")
	state := memberControl(t, client, inspect)
	if state.PanePID != second || state.Shell || state.Ended != nil || state.Marker == nil || *state.Marker != shellMarker("identity", "next", second) {
		t.Fatalf("published shell = %+v", state)
	}
	sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("\r")})
	waitRelaunchExit(t, client, 6)
	if state := memberControl(t, client, inspect); state.PanePID != second || state.Ended == nil || state.Marker == nil {
		t.Fatalf("the member's record after its shell ended = %+v", state)
	}
}

// A relaunch that starts between a shell's proof and its publication wins.
func TestKeptShellPublicationLosesToRelaunch(t *testing.T) {
	address, pid := launchControlFixture(t)
	client := connectMemberService(t, address)
	original := shellMarker("identity", "binding", pid)
	memberControl(t, client, ptyprotocol.Control{Tag: ptyprotocol.ControlPublish, PanePID: pid, Key: "binding", Marker: original})
	sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("\r")})
	waitRelaunchExit(t, client, 3)
	shell := ptyprotocol.Control{Tag: ptyprotocol.ControlRelaunch, RelaunchKind: ptyprotocol.RelaunchShell,
		Program: []string{"sh", "-c", "read line; exit 6"}}
	if !memberControl(t, client, shell).Applied {
		t.Fatal("kept shell was refused")
	}
	old := keptShellPID(t, client)
	sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("\r")})
	waitRelaunchExit(t, client, 6)
	launcher := ptyprotocol.Control{Tag: ptyprotocol.ControlRelaunch, RelaunchKind: ptyprotocol.RelaunchResume,
		Program: []string{"sh", "-c", "read line; exit 5"}}
	if !memberControl(t, client, launcher).Applied {
		t.Fatal("relaunch was refused")
	}
	key := "binding"
	request := ptyprotocol.Control{Tag: ptyprotocol.ControlPublishIf, PanePID: old, Key: "next",
		Marker: shellMarker("identity", "next", old), ExpectedKey: &key}
	if reply := memberControl(t, client, request); reply.Applied {
		t.Fatalf("a shell took a terminal that is being relaunched: %+v", reply)
	}
	state := memberControl(t, client, ptyprotocol.Control{Tag: ptyprotocol.ControlInspect})
	if !state.Relaunching || state.Marker != nil {
		t.Fatalf("the pending relaunch changed: %+v", state)
	}
	sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("\r")})
	waitRelaunchExit(t, client, 5)
	if state := memberControl(t, client, ptyprotocol.Control{Tag: ptyprotocol.ControlInspect}); state.Marker == nil || *state.Marker != original {
		t.Fatalf("the ended relaunch did not restore the binding: %+v", state)
	}
}
