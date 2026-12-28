//go:build darwin || linux

package pty

import (
	"bytes"
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

func TestMemberResumeContinuesPausedLauncherAndIsRepeatable(t *testing.T) {
	address := jobFixture(t, ports.ProcessSpec{Path: "/bin/sh", Args: []string{
		"-c", "read line; printf 'got:%s\n' \"$line\"; read request; kill -STOP $$; read line; printf 'got:%s\n' \"$line\"; read keep",
	}}, 90*time.Second)
	exerciseMemberResume(t, address, []byte("stop\r"))
}

func TestMemberResumeContinuesSeparateForegroundGroup(t *testing.T) {
	// This is the native test's foreground-group fixture. The child's own
	// group takes this private controlling terminal and the launcher waits.
	program := `$SIG{TTOU} = "IGNORE";
my $script = $ARGV[0];
my $pid = fork() // die "fork: $!";
if ($pid == 0) {
    setpgid(0, 0) or die "setpgid: $!";
    tcsetpgrp(0, getpgrp()) or die "tcsetpgrp: $!";
    exec("/bin/sh", "-c", $script) or die "exec: $!";
}
waitpid($pid, 0);
exit(WIFEXITED($?) ? WEXITSTATUS($?) : 128 + WTERMSIG($?));`
	address := jobFixture(t, ports.ProcessSpec{Path: "/usr/bin/perl", Args: []string{
		"-MPOSIX", "-e", program, `while IFS= read -r line; do printf 'got:%s\n' "$line"; done`,
	}}, 90*time.Second)
	exerciseMemberResume(t, address, []byte{0x1a})
}

func exerciseMemberResume(t *testing.T, address *net.UnixAddr, stop []byte) {
	t.Helper()
	terminal := connectMemberService(t, address)
	control := connectMemberService(t, address)
	resume := ptyprotocol.Control{Tag: ptyprotocol.ControlResume}
	if reply := jobControl(t, control, resume); !reply.Applied {
		t.Fatalf("running resume: %+v", reply)
	}
	sendMemberFrame(t, terminal, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("ready\r")})
	waitMemberOutput(t, terminal, "got:ready")
	waitMemberPaused(t, control, false)
	sendMemberFrame(t, terminal, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: stop})
	waitMemberPaused(t, control, true)
	sendMemberFrame(t, terminal, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("queued\r")})
	if reply := jobControl(t, control, resume); !reply.Applied {
		t.Fatalf("paused resume: %+v", reply)
	}
	waitMemberPaused(t, control, false)
	waitMemberOutput(t, terminal, "got:queued")
	if reply := jobControl(t, control, resume); !reply.Applied {
		t.Fatalf("repeated resume: %+v", reply)
	}
}

func TestMemberAdmissionTimeoutRestoresKeptBinding(t *testing.T) {
	address := jobFixture(t, ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", "read line; exit 3"}}, 650*time.Millisecond)
	client := connectMemberService(t, address)
	inspect := ptyprotocol.Control{Tag: ptyprotocol.ControlInspect}
	initial := memberControl(t, client, inspect)
	if !memberControl(t, client, ptyprotocol.Control{Tag: ptyprotocol.ControlPublish,
		PanePID: initial.PanePID, Key: "kept", Marker: "original"}).Applied {
		t.Fatal("original binding was not published")
	}
	sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("\r")})
	waitRelaunchExit(t, client, 3)
	if !memberControl(t, client, ptyprotocol.Control{Tag: ptyprotocol.ControlRelaunch, RelaunchKind: ptyprotocol.RelaunchNew,
		Program: []string{"/bin/sh", "-c", "trap 'exit 9' HUP; printf 'replacement-ready\n'; read line"}}).Applied {
		t.Fatal("exact kept relaunch was not started")
	}
	waitMemberOutput(t, client, "replacement-ready")
	waitRelaunchExit(t, client, 9)
	state := memberControl(t, client, inspect)
	if state.PanePID != initial.PanePID || state.Marker == nil || *state.Marker != "original" ||
		state.Relaunching || state.Ended == nil || state.Ended.Value != 9 {
		t.Fatalf("kept binding was not restored: %+v", state)
	}
}

func jobControl(t *testing.T, conn *TerminalConnection, request ptyprotocol.Control) ptyprotocol.ControlReply {
	t.Helper()
	sendMemberFrame(t, conn, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientControl, Control: &request})
	for {
		frame, err := conn.receive()
		if err != nil {
			t.Fatal(err)
		}
		switch frame.Tag {
		case ptyprotocol.ServerOutput, ptyprotocol.ServerResized:
		case ptyprotocol.ServerControl:
			if frame.Control != nil {
				return *frame.Control
			}
			t.Fatal("missing control payload")
		default:
			t.Fatalf("unexpected control frame: %+v", frame)
		}
	}
}

func waitMemberPaused(t *testing.T, client *TerminalConnection, want bool) {
	t.Helper()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		state := jobControl(t, client, ptyprotocol.Control{Tag: ptyprotocol.ControlInspect})
		if state.Tag != ptyprotocol.ReplyState || state.Ended != nil {
			t.Fatalf("member ended while waiting for paused=%t: %+v", want, state)
		}
		if state.Paused == want {
			return
		}
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatalf("paused=%t, want %t", state.Paused, want)
		}
	}
}

func waitMemberOutput(t *testing.T, client *TerminalConnection, want string) {
	t.Helper()
	var output []byte
	for {
		frame, err := client.receive()
		if err != nil || frame.Tag != ptyprotocol.ServerOutput {
			t.Fatalf("waiting for %q, got %q followed by %+v, %v", want, output, frame, err)
		}
		output = append(output, frame.Data...)
		if bytes.Contains(output, []byte(want)) {
			return
		}
	}
}

func jobFixture(t *testing.T, spec ports.ProcessSpec, admission time.Duration) *net.UnixAddr {
	t.Helper()
	return agedJobFixture(t, spec, admission, 0)
}

// agedJobFixture is a program that started that long ago.
func agedJobFixture(t *testing.T, spec ports.ProcessSpec, admission, age time.Duration) *net.UnixAddr {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	t.Cleanup(cancel)
	size := ptyprotocol.Size{Cols: 80, Rows: 24}
	member, err := startMemberProcess(ctx, shortMemberRoot(t), "job", size, spec)
	if err != nil {
		t.Fatal(err)
	}
	member.child.started = member.child.started.Add(-age)
	address := member.socket.listener.Addr().(*net.UnixAddr)
	done := make(chan error, 1)
	go func() { done <- member.serveWithAdmission(ctx, size, admission) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Error(err)
			}
		case <-time.After(4 * time.Second):
			t.Error("member service did not stop")
		}
	})
	return address
}
