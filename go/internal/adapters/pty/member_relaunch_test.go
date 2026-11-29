//go:build darwin || linux

package pty

import (
	"bytes"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

func TestKeptMemberRelaunchRestoresBindingAfterFailedAdmission(t *testing.T) {
	for _, test := range []struct {
		name string
		kind ptyprotocol.RelaunchKind
	}{
		{"resume", ptyprotocol.RelaunchResume}, {"new", ptyprotocol.RelaunchNew},
	} {
		t.Run(test.name, func(t *testing.T) { exerciseKeptMemberRelaunch(t, test.kind) })
	}
}

func exerciseKeptMemberRelaunch(t *testing.T, kind ptyprotocol.RelaunchKind) {
	t.Helper()
	address, pid := launchControlFixture(t)
	client := connectMemberService(t, address)
	inspect := ptyprotocol.Control{Tag: ptyprotocol.ControlInspect}
	relaunch := ptyprotocol.Control{Tag: ptyprotocol.ControlRelaunch, RelaunchKind: kind,
		Program: []string{"/bin/sh", "-c", "read line; printf 'successor:%s\n' \"$line\"; exit 5"}}
	publish := ptyprotocol.Control{Tag: ptyprotocol.ControlPublish, PanePID: pid, Key: "binding", Marker: "original"}
	if !memberControl(t, client, publish).Applied {
		t.Fatal("initial marker not published")
	}
	if reply := memberControl(t, client, relaunch); reply.Tag != ptyprotocol.ReplyError || reply.Text != "the program is still running; exit it first" {
		t.Fatalf("running relaunch = %+v", reply)
	}
	sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("first\r")})
	waitRelaunchExit(t, client, 3)
	bad := relaunch
	bad.Program = []string{"/nonexistent/fixture-provider"}
	if reply := memberControl(t, client, bad); reply.Tag != ptyprotocol.ReplyError {
		t.Fatalf("missing relaunch = %+v", reply)
	}
	if state := memberControl(t, client, inspect); state.PanePID != pid || state.Marker == nil || *state.Marker != "original" || state.Ended == nil {
		t.Fatalf("failed spawn changed marker: %+v", state)
	}
	sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("lost\r")})
	if !memberControl(t, client, relaunch).Applied {
		t.Fatal("kept member did not relaunch")
	}
	state := memberControl(t, client, inspect)
	if state.PanePID == 0 || state.PanePID == pid || state.Marker != nil || !state.Relaunching || state.Ended != nil {
		t.Fatalf("pending successor state = %+v", state)
	}
	sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("new\r")})
	if output := waitRelaunchExit(t, client, 5); !bytes.Contains(output, []byte("successor:new\r\n")) || bytes.Contains(output, []byte("successor:lost")) {
		t.Fatalf("kept master did not deliver fresh input and output: %q", output)
	}
	if state := memberControl(t, client, inspect); state.PanePID != pid || state.Marker == nil || *state.Marker != "original" || state.Relaunching || state.Ended == nil {
		t.Fatalf("unadmitted relaunch did not restore original binding: %+v", state)
	}
	capture := memberControl(t, client, ptyprotocol.Control{Tag: ptyprotocol.ControlCapture})
	if capture.Tag != ptyprotocol.ReplyScreen || !bytes.Contains([]byte(capture.Text), []byte("first")) ||
		!bytes.Contains([]byte(capture.Text), []byte("successor:new")) {
		t.Fatalf("kept terminal lost visible state: %+v", capture)
	}

}

func TestKeptMemberShellDoesNotReplaceBinding(t *testing.T) {
	address, pid := launchControlFixture(t)
	client := connectMemberService(t, address)
	inspect := ptyprotocol.Control{Tag: ptyprotocol.ControlInspect}
	publish := ptyprotocol.Control{Tag: ptyprotocol.ControlPublish, PanePID: pid, Key: "binding", Marker: "original"}
	if !memberControl(t, client, publish).Applied {
		t.Fatal("initial marker not published")
	}
	sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("\r")})
	waitRelaunchExit(t, client, 3)
	relaunch := ptyprotocol.Control{Tag: ptyprotocol.ControlRelaunch, RelaunchKind: ptyprotocol.RelaunchShell,
		Program: []string{"sh", "-c", "read line; exit 6"}}
	if !memberControl(t, client, relaunch).Applied {
		t.Fatal("kept shell was refused")
	}
	state := memberControl(t, client, inspect)
	if state.PanePID != pid || state.Marker == nil || *state.Marker != "original" || !state.Shell || state.Relaunching || state.Ended != nil {
		t.Fatalf("kept shell changed binding: %+v", state)
	}
	if reply := memberControl(t, client, relaunch); reply.Tag != ptyprotocol.ReplyError || reply.Text != "the shell is still running; exit it first" {
		t.Fatalf("running shell relaunch = %+v", reply)
	}
	sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("\r")})
	waitRelaunchExit(t, client, 6)
	if state := memberControl(t, client, inspect); state.PanePID != pid || state.Shell || state.Ended == nil {
		t.Fatalf("kept shell exit = %+v", state)
	}
}

func waitRelaunchExit(t *testing.T, client *TerminalConnection, code int32) []byte {
	t.Helper()
	var output []byte
	for {
		frame, err := client.receive()
		if err != nil {
			t.Fatal(err)
		}
		switch frame.Tag {
		case ptyprotocol.ServerExited:
			if frame.Exit != (ptyprotocol.Exit{Kind: ptyprotocol.ExitCode, Value: code}) {
				t.Fatalf("member exit=%+v after %q, want %d", frame.Exit, output, code)
			}
			return output
		case ptyprotocol.ServerOutput:
			output = append(output, frame.Data...)
		default:
			t.Fatalf("unexpected member frame: %+v", frame)
		}
	}
}
