//go:build darwin || linux

package pty

import (
	"errors"
	"testing"
	"time"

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
	sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("start\r")})
	control := connectMemberService(t, address)
	waitMemberPaused(t, control, true)

	wrong := binding
	wrong.ID = "different"
	if err := ResumeTerminal(t.Context(), root, identity, wrong); !errors.Is(err, ErrTerminalUnverified) {
		t.Fatalf("changed binding resume = %v", err)
	}
	paused, err := ReadTerminalState(t.Context(), root, identity, binding)
	if err != nil || !paused.Paused {
		t.Fatalf("member changed after wrong-binding resume: %+v, %v", paused, err)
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
	if err := ResumeTerminal(t.Context(), root, identity, binding); err != nil {
		t.Fatalf("idempotent ended resume: %v", err)
	}
}
