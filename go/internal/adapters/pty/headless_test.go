//go:build darwin || linux

package pty

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

// A headless member's terminal only shows. Every frame that can put a byte
// into it is sent here as any client, also an older one, can send it. The
// program answers what it reads, so one byte that comes through is seen. The
// same frames reach a program with a screen, which proves that they can.
func TestHeadlessTerminalTakesNoInput(t *testing.T) {
	const script = `stty -echo -icanon -isig; printf 'ready\n'; while :; do c=$(dd bs=1 count=1 2>/dev/null | od -An -tx1 | tr -d " "); printf 'read:%s\n' "$c"; done`
	for _, tc := range []struct {
		host string
		took bool
	}{{HeadlessHost, false}, {"pty", true}} {
		t.Run(tc.host, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			size := ptyprotocol.Size{Cols: 80, Rows: 24}
			member, err := startMemberProcess(ctx, shortMemberRoot(t), "quiet", size, ports.ProcessSpec{
				Path: "/bin/sh", Args: []string{"-c", script, "run", "--host", tc.host, "--", "name"},
			})
			if err != nil {
				t.Fatal(err)
			}
			served := make(chan error, 1)
			go func() { served <- member.serve(ctx, size) }()
			defer func() {
				cancel()
				if err := <-served; !errors.Is(err, context.Canceled) {
					t.Error(err)
				}
			}()
			address := member.socket.listener.Addr().(*net.UnixAddr)
			client := connectMemberService(t, address)
			watcher := connectMemberService(t, address)
			screen := func() string {
				return memberControl(t, watcher, ptyprotocol.Control{Tag: ptyprotocol.ControlCapture}).Text
			}
			until := func(word string) {
				for !strings.Contains(screen(), word) {
					if ctx.Err() != nil {
						t.Fatalf("%q was not shown: %q", word, screen())
					}
					time.Sleep(10 * time.Millisecond)
				}
			}
			until("ready")
			for _, request := range []ptyprotocol.Control{
				{Tag: ptyprotocol.ControlPaste, Data: []byte("a")}, {Tag: ptyprotocol.ControlEnter},
			} {
				reply := memberControl(t, client, request)
				if reply.Applied != tc.took || !tc.took && (reply.Tag != ptyprotocol.ReplyError || reply.Text != headlessInputRefused) {
					t.Fatalf("control %v: %+v", request.Tag, reply)
				}
			}
			sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("\x03b")})
			if tc.took {
				until("read:62")
				return
			}
			reply := memberControl(t, client, ptyprotocol.Control{Tag: ptyprotocol.ControlStopKey,
				MemberPID: uint64(member.child.pid), MemberStart: "any", StopKey: ptyprotocol.StopKeyEscape})
			if reply.StopKeyed != ptyprotocol.StopKeyNotForeground {
				t.Fatalf("stop key: %+v", reply)
			}
			// The terminal still works: the writer refuses, not the program.
			if _, err := member.master.WriteString("z"); err != nil {
				t.Fatal(err)
			}
			until("read:7a")
			if text := screen(); strings.Count(text, "read:") != 1 {
				t.Fatalf("input reached the headless program: %q", text)
			}
		})
	}
}

func TestHeadlessProgramReadsOnlyItsOwnOptions(t *testing.T) {
	for _, tc := range []struct {
		args string
		want bool
	}{
		{"resume --operation x --host headless --retry -- name", true},
		{"run --host pty -- name codex --host headless", false},
		{"run --host", false}, {"-l", false}, {"", false},
	} {
		if got := HeadlessProgram(strings.Fields(tc.args)); got != tc.want {
			t.Errorf("%q: %t", tc.args, got)
		}
	}
}
