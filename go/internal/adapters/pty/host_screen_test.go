//go:build darwin || linux

package pty

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

func TestReadMemberScreenRequiresExactPrivateBinding(t *testing.T) {
	address := jobFixture(t, ports.ProcessSpec{Path: "/bin/sh", Args: []string{
		"-c", "stty -echo; printf 'ready\\n'; read ready; printf '\\033[31mvisible-pty\\033[0m\\n'; read hold",
	}}, 15*time.Second)
	root, client, identity, binding := publishPrivateJobBinding(t, address)
	waitMemberOutput(t, client, "ready")
	sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("inspect\r")})
	waitMemberOutput(t, client, "visible-pty")
	evidence, text, err := ReadMemberScreen(t.Context(), root, identity, binding)
	if err != nil || evidence != core.BindingActive || !strings.Contains(text, "visible-pty") || strings.Contains(text, "\x1b") {
		t.Fatalf("plain screen = %v, %q, %v", evidence, text, err)
	}
	binding.ID = "other-binding"
	if evidence, text, err := ReadMemberScreen(t.Context(), root, identity, binding); evidence != core.BindingUnknown || text != "" || err == nil {
		t.Fatalf("mismatched binding exposed a screen: %v, %q, %v", evidence, text, err)
	}
}

// publishPrivateJobBinding uses the fixture's current supervisor and child
// incarnations to establish the same marker checked by member API callers.
func publishPrivateJobBinding(t *testing.T, address *net.UnixAddr) (home.Root, *TerminalConnection, core.Identity, core.Binding) {
	t.Helper()
	root := home.Root{Dir: filepath.Dir(filepath.Dir(address.Name))}
	client := connectMemberService(t, address)
	state := memberControl(t, client, ptyprotocol.Control{Tag: ptyprotocol.ControlInspect})
	starts, err := (runtime.Observer{Process: process.Runner{}}).ObserveStarts(t.Context(), []int{int(state.PanePID), os.Getpid()})
	pane, supervisor := starts[int(state.PanePID)], starts[os.Getpid()]
	if err != nil || !pane.Valid() || !supervisor.Valid() {
		t.Fatalf("fixture starts = %+v, %v", starts, err)
	}
	identity := core.Identity{ID: fixtureMemberIdentity, Name: "Worker", CanonicalName: "worker"}
	binding := core.Binding{ID: fixtureMemberBinding, IdentityID: identity.ID, PaneID: "job",
		PanePID: uint64(pane.PID), PaneIncarnation: &pane.Start,
		Server: core.ServerEvidence{Host: "pty", Socket: address.Name, PID: uint64(supervisor.PID),
			StartTime: supervisor.Start, ID: "3fa85f64-5717-4562-b3fc-2c963f66afa6"}}
	marker, err := json.Marshal(driverprotocol.Marker{Name: string(identity.Name), CanonicalName: identity.CanonicalName,
		IdentityID: string(identity.ID), BindingID: string(binding.ID), ServerID: binding.Server.ID, PanePID: binding.PanePID})
	if err != nil {
		t.Fatal(err)
	}
	if reply := memberControl(t, client, ptyprotocol.Control{Tag: ptyprotocol.ControlPublishIf,
		PanePID: state.PanePID, Key: "worker", Marker: string(marker)}); !reply.Applied {
		t.Fatalf("fixture binding refused: %+v", reply)
	}
	return root, client, identity, binding
}
