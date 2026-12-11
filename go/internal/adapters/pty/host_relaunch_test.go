//go:build darwin || linux

package pty

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

func TestRelaunchTerminalRequiresExactKeptMemberAndKeepsKnownExit(t *testing.T) {
	for _, kind := range []ptyprotocol.RelaunchKind{ptyprotocol.RelaunchResume, ptyprotocol.RelaunchNew, ptyprotocol.RelaunchShell} {
		name := map[ptyprotocol.RelaunchKind]string{
			ptyprotocol.RelaunchResume: "resume", ptyprotocol.RelaunchNew: "new", ptyprotocol.RelaunchShell: "shell",
		}[kind]
		t.Run(name, func(t *testing.T) {
			address := jobFixture(t, ports.ProcessSpec{Path: "/bin/sh", Args: []string{
				"-c", "read end; exit 3",
			}}, 15*time.Second)
			root, client, identity, binding := publishPrivateJobBinding(t, address)
			status := int32(8)
			if kind == ptyprotocol.RelaunchResume {
				status = 0
			}
			program := []string{"/bin/sh", "-c", "printf 'relaunch-output\\n'; exit " + strconv.Itoa(int(status))}
			if kind == ptyprotocol.RelaunchShell {
				program[2] = "printf 'relaunch-output\\n'; read keep; exit 8"
			}
			var refused *RelaunchRefused
			if _, err := RelaunchTerminal(t.Context(), root, identity, binding, kind, program); !errors.As(err, &refused) ||
				refused.Reason != "the program is still running; exit it first" {
				t.Fatalf("running relaunch = %v", err)
			}
			sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("end\r")})
			waitRelaunchExit(t, client, 3)
			changed := binding
			changed.ID = "other-binding"
			if _, err := RelaunchTerminal(t.Context(), root, identity, changed, kind, program); !errors.Is(err, ErrTerminalUnverified) {
				t.Fatalf("wrong marker = %v", err)
			}
			result, err := RelaunchTerminal(t.Context(), root, identity, binding, kind, program)
			if err != nil {
				t.Fatal(err)
			}
			if kind == ptyprotocol.RelaunchShell {
				waitMemberOutput(t, client, "relaunch-output")
				state, err := ReadTerminalState(t.Context(), root, identity, binding)
				if err != nil || !state.Shell || state.Ended != nil {
					t.Fatalf("restarted shell = %+v, %v", state, err)
				}
				sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("end\r")})
				waitRelaunchExit(t, client, 8)
			} else if result.Exited == nil || *result.Exited != (ptyprotocol.Exit{Kind: ptyprotocol.ExitCode, Value: status}) ||
				!strings.Contains(result.Output, "relaunch-output") || result.Marker != "" {
				t.Fatalf("early exit = %+v", result)
			}
			state, err := ReadTerminalState(t.Context(), root, identity, binding)
			if err != nil || state.Ended == nil || state.Ended.Value != status {
				t.Fatalf("kept binding after exit = %+v, %v", state, err)
			}
		})
	}
}

func TestRelaunchTerminalWaitsForSuccessorBinding(t *testing.T) {
	for _, kind := range []ptyprotocol.RelaunchKind{ptyprotocol.RelaunchResume, ptyprotocol.RelaunchNew} {
		address := jobFixture(t, ports.ProcessSpec{Path: "/bin/sh", Args: []string{
			"-c", "read end; exit 3",
		}}, 15*time.Second)
		root, client, identity, binding := publishPrivateJobBinding(t, address)
		sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("end\r")})
		waitRelaunchExit(t, client, 3)

		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		type outcome struct {
			result MemberLaunchResult
			err    error
		}
		done := make(chan outcome, 1)
		go func() {
			result, err := RelaunchTerminal(ctx, root, identity, binding, kind,
				[]string{"/bin/sh", "-c", "printf 'successor-started\\n'; read keep"})
			done <- outcome{result, err}
		}()
		waitMemberOutput(t, client, "successor-started")
		control := connectMemberService(t, address)
		state := memberControl(t, control, ptyprotocol.Control{Tag: ptyprotocol.ControlInspect})
		if !state.Relaunching || state.PanePID == 0 || uint64(state.PanePID) == binding.PanePID || state.Marker != nil {
			t.Fatalf("pending successor = %+v", state)
		}
		select {
		case completed := <-done:
			t.Fatalf("relaunch completed before admission: %+v", completed)
		default:
		}
		const marker = "successor-binding"
		for _, request := range []ptyprotocol.Control{
			{Tag: ptyprotocol.ControlPublishIf, PanePID: state.PanePID, Key: "worker", Marker: marker},
			{Tag: ptyprotocol.ControlLaunchReady, PanePID: state.PanePID},
		} {
			if reply := memberControl(t, control, request); !reply.Applied {
				t.Fatalf("successor admission = %+v", reply)
			}
		}
		select {
		case completed := <-done:
			if completed.err != nil || completed.result.Marker != marker || completed.result.Exited != nil {
				t.Fatalf("relaunch admission = %+v", completed)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}
