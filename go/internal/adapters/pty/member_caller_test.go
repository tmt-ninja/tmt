//go:build darwin || linux

package pty

import (
	"context"
	"errors"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

func TestObserveMemberCallerPinsExactOwnedProcess(t *testing.T) {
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
		got.Depth != 0 || got.Marker != nil || !strings.HasPrefix(got.Program.StartIdentity, "ps-v1:") ||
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
	client := connectMemberService(t, address)
	sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("\r")})
	waitRelaunchExit(t, client, 7)
	if got, err := ObserveMemberCaller(ctx, root, id, address.Name, pid); got != nil || err != nil {
		t.Fatalf("kept ended member claimed a caller: %+v, %v", got, err)
	}
}
