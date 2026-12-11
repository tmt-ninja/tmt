//go:build darwin || linux

package pty

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

func TestObserveMemberCallerPinsExactOwnedProcess(t *testing.T) {
	if args := flag.Args(); len(args) == 4 && args[0] == "relaunch-caller" {
		observeRelaunchedCaller(t, home.Root{Dir: args[1]}, args[2], args[3])
		return
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	root := shortMemberRoot(t)
	size := ptyprotocol.Size{Cols: 80, Rows: 24}
	const id = "pty_callerproof"
	member, err := startMemberProcess(ctx, root, id, size, ports.ProcessSpec{
		Path: "/bin/sh", Args: []string{"-c", "read line; exit 7"},
	})
	if err != nil {
		t.Fatal(err)
	}
	pid := member.child.pid
	address := member.socket.listener.Addr().(*net.UnixAddr)
	done := make(chan error, 1)
	go func() { done <- member.serve(ctx, size) }()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Error(err)
			}
		case <-time.After(4 * time.Second):
			t.Error("member service did not stop")
		}
	}()
	if got, err := ObserveMemberCaller(ctx, root, id, address.Name+".replacement", pid); got != nil || !errors.Is(err, ErrTerminalUnverified) {
		t.Fatalf("foreign socket claim: %+v, %v", got, err)
	}
	if got, err := ObserveMemberCaller(ctx, root, id, address.Name, os.Getpid()); got != nil || err != nil {
		t.Fatalf("outside caller claim: %+v, %v", got, err)
	}
	got, err := ObserveMemberCaller(ctx, root, id, address.Name, pid)
	if err != nil || got == nil || got.PaneID != id || got.Socket != address.Name ||
		got.Program.PID != uint64(pid) || got.Supervisor.PID != uint64(os.Getpid()) ||
		got.Depth != 0 || got.Marker != nil || got.Relaunching || !strings.HasPrefix(got.Program.StartIdentity, "ps-v1:") ||
		!strings.HasPrefix(got.Supervisor.StartIdentity, "ps-v1:") {
		t.Fatalf("owned caller: %+v, %v", got, err)
	}
	await := startLaunchWait(ctx, root, id)
	if err := got.WaitLauncher(ctx, root); err != nil {
		t.Fatal(err)
	}
	identity := core.Identity{ID: "identity", Name: "member", CanonicalName: "member"}
	binding := core.Binding{ID: "binding", IdentityID: identity.ID,
		PaneID: id, PanePID: got.Program.PID, PaneIncarnation: &got.Program.StartIdentity,
		Server: core.ServerEvidence{Host: "pty", Socket: got.Socket, ID: "3fa85f64-5717-4562-b3fc-2c963f66afa6",
			PID: got.Supervisor.PID, StartTime: got.Supervisor.StartIdentity}}
	if err := ConfirmMemberLaunch(ctx, root, binding, identity); !errors.Is(err, ErrTerminalUnverified) {
		t.Fatalf("launch was confirmed before publishing: %v", err)
	}
	stale := *got
	stale.Program.StartIdentity = "a different incarnation"
	if applied, err := stale.PublishBinding(ctx, root, binding, identity, nil); applied || !errors.Is(err, ErrTerminalUnverified) {
		t.Fatalf("stale launcher published: %t %v", applied, err)
	}
	if applied, err := got.PublishBinding(ctx, root, binding, identity, nil); !applied || err != nil {
		t.Fatalf("exact launcher publication: %t %v", applied, err)
	}
	if err := ConfirmMemberLaunch(ctx, root, binding, identity); err != nil {
		t.Fatal(err)
	}
	result := <-await
	marker, err := terminalMarker(&result.value.Marker)
	if result.err != nil || err != nil || marker == nil || marker.BindingID != binding.ID || marker.IdentityID != identity.ID {
		t.Fatalf("parent launch receipt: %+v, %v, %v", result.value, result.err, err)
	}
	if applied, err := stale.ClearBinding(ctx, root, binding); applied || !errors.Is(err, ErrTerminalUnverified) {
		t.Fatalf("stale launcher cleared: %t %v", applied, err)
	}
	replacement := binding
	replacement.ID = "replacement"
	if applied, err := got.PublishBinding(ctx, root, replacement, identity, &binding.ID); !applied || err != nil {
		t.Fatalf("replacement marker: %t %v", applied, err)
	}
	if applied, err := got.ClearBinding(ctx, root, binding); applied || err != nil {
		t.Fatalf("cleared replacement marker: %t %v", applied, err)
	}
	foreign := replacement
	foreign.IdentityID = "foreign"
	if applied, err := got.ClearBinding(ctx, root, foreign); applied || err != nil {
		t.Fatalf("cleared foreign marker: %t %v", applied, err)
	}
	if applied, err := got.ClearBinding(ctx, root, replacement); !applied || err != nil {
		t.Fatalf("exact marker clear: %t %v", applied, err)
	}
	if applied, err := got.PublishBinding(ctx, root, binding, identity, nil); !applied || err != nil {
		t.Fatalf("restore fixture marker: %t %v", applied, err)
	}
	client := connectMemberService(t, address)
	sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("\r")})
	waitRelaunchExit(t, client, 7)
	if got, err := ObserveMemberCaller(ctx, root, id, address.Name, pid); got != nil || err != nil {
		t.Fatalf("kept ended member claimed a caller: %+v, %v", got, err)
	}

	// Native host/pty.rs::snapshot_from grants the pending view only to
	// the relaunched pane process itself, even to another reader of the socket.
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if !memberControl(t, client, ptyprotocol.Control{
		Tag: ptyprotocol.ControlRelaunch, RelaunchKind: ptyprotocol.RelaunchResume,
		Program: []string{executable, "-test.run=^TestObserveMemberCallerPinsExactOwnedProcess$", "--",
			"relaunch-caller", root.Dir, id, address.Name},
	}).Applied {
		t.Fatal("relaunch was refused")
	}
	waitMemberOutput(t, client, "exact relaunch caller observed")
	state := memberControl(t, client, ptyprotocol.Control{Tag: ptyprotocol.ControlInspect})
	if !state.Relaunching || state.PanePID == uint32(pid) {
		t.Fatalf("expected pending replacement, got %+v", state)
	}
	if got, err := ObserveMemberCaller(ctx, root, id, address.Name, int(state.PanePID)); got != nil || !errors.Is(err, ErrTerminalUnverified) {
		t.Fatalf("external reader received a transitional view: %+v, %v", got, err)
	}
	sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("\r")})
	waitRelaunchExit(t, client, 0)
	if state := memberControl(t, client, ptyprotocol.Control{Tag: ptyprotocol.ControlInspect}); state.Relaunching ||
		state.PanePID != uint32(pid) || state.Marker == nil || *state.Marker != result.value.Marker {
		t.Fatalf("unadmitted launcher failed to restore its predecessor: %+v", state)
	}
}

func observeRelaunchedCaller(t *testing.T, root home.Root, id, socket string) {
	t.Helper()
	evidence, err := ObserveMemberCaller(t.Context(), root, id, socket, os.Getpid())
	if err != nil || evidence == nil || !evidence.Relaunching || evidence.Depth != 0 || evidence.Marker != nil ||
		evidence.Program.PID != uint64(os.Getpid()) {
		t.Fatalf("exact transitional launcher: %+v, %v", evidence, err)
	}
	stale := *evidence
	stale.Relaunching = false
	if err := stale.WaitLauncher(t.Context(), root); !errors.Is(err, ErrTerminalUnverified) {
		t.Fatalf("changed transition accepted by the wait: %v", err)
	}
	identity := core.Identity{ID: "identity", Name: "member", CanonicalName: "member"}
	binding := core.Binding{ID: "successor", IdentityID: identity.ID, PaneID: id,
		PanePID: evidence.Program.PID, PaneIncarnation: &evidence.Program.StartIdentity,
		Server: core.ServerEvidence{Host: "pty", Socket: socket, ID: "3fa85f64-5717-4562-b3fc-2c963f66afa6",
			PID: evidence.Supervisor.PID, StartTime: evidence.Supervisor.StartIdentity}}
	if applied, err := stale.PublishBinding(t.Context(), root, binding, identity, nil); applied || !errors.Is(err, ErrTerminalUnverified) {
		t.Fatalf("changed transition accepted by publication: %t, %v", applied, err)
	}
	fmt.Println("exact relaunch caller observed")
	if _, err := bufio.NewReader(os.Stdin).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
}
