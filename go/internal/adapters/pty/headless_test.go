//go:build darwin || linux

package pty

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/headless"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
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
	}{{core.HeadlessHost, false}, {"pty", true}} {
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
			// A pre-message clock accepts only the ordinary state frame before
			// pasting. Once it attempts a paste it can only report uncertainty.
			state := memberControl(t, client, ptyprotocol.Control{Tag: ptyprotocol.ControlInspect})
			ordinary := (ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyState}).Kind()
			if state.Tag != ptyprotocol.ReplyState || (state.Kind() == ordinary) != tc.took {
				t.Errorf("old clock would admit the wrong terminal: %+v", state)
			}
			if !tc.took {
				// A sender that already inspected a terminal can race a relaunch.
				c, err := dialMember(ctx, address.String(), 0)
				if err != nil {
					t.Fatal(err)
				}
				defer c.Close()
				if err := c.withDeadline(ctx, c.hello); err != nil {
					t.Fatal(err)
				}
				outcome, err := sendPaste(ctx, c, ptyprotocol.Control{Tag: ptyprotocol.ControlPaste, Data: []byte("no")})
				if outcome != ports.DeliveryNotStarted || !errors.Is(err, ErrHeadlessKeys) {
					t.Fatalf("refused paste: %v %v", outcome, err)
				}
			}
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

// The way back keeps the terminal, but not what the headless agent wrote there:
// it says that nobody can type, which is no longer so.
func TestAProgramWithAScreenBeginsWithoutWhatAHeadlessOneShowed(t *testing.T) {
	const line = "this terminal only shows"
	words := func(say, host string) []string {
		return []string{"/bin/sh", "-c", "printf '" + say + "\n'; exit 4", "run", "--host", host}
	}
	for _, tc := range []struct {
		name, before, after string
		kind                ptyprotocol.RelaunchKind
		kept                bool
	}{
		{"back to a terminal", core.HeadlessHost, "pty", ptyprotocol.RelaunchResume, false},
		{"to a shell", core.HeadlessHost, "pty", ptyprotocol.RelaunchShell, false},
		{"headless again", core.HeadlessHost, core.HeadlessHost, ptyprotocol.RelaunchResume, true},
		{"a terminal again", "pty", "pty", ptyprotocol.RelaunchResume, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			address, _ := launchControlFixture(t)
			watcher, attached := connectMemberService(t, address), connectMemberService(t, address)
			sendMemberFrame(t, watcher, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("\r")})
			waitRelaunchExit(t, watcher, 3)
			waitRelaunchExit(t, attached, 3)
			relaunch := func(kind ptyprotocol.RelaunchKind, program []string) []byte {
				t.Helper()
				if reply := memberControl(t, watcher, ptyprotocol.Control{Tag: ptyprotocol.ControlRelaunch, RelaunchKind: kind, Program: program}); !reply.Applied {
					t.Fatalf("relaunch: %+v", reply)
				}
				waitRelaunchExit(t, watcher, 4)
				return waitRelaunchExit(t, attached, 4)
			}
			relaunch(ptyprotocol.RelaunchResume, words(line, tc.before))
			captured := func() string {
				return memberControl(t, watcher, ptyprotocol.Control{Tag: ptyprotocol.ControlCapture}).Text
			}
			if text := captured(); !strings.Contains(text, line) {
				t.Fatalf("before: %q", text)
			}
			// A start that fails changes nothing.
			memberControl(t, watcher, ptyprotocol.Control{Tag: ptyprotocol.ControlRelaunch, RelaunchKind: tc.kind, Program: []string{"/nonexistent/program"}})
			if text := captured(); !strings.Contains(text, line) {
				t.Fatalf("after a failed start: %q", text)
			}
			output := relaunch(tc.kind, words("new program", tc.after))
			if text := captured(); strings.Contains(text, line) != tc.kept || !strings.Contains(text, "new program") {
				t.Fatalf("after: %q", text)
			}
			// Whoever was attached through the change has the same screen.
			if cleared := strings.HasPrefix(string(output), string(clearRows(24))); cleared == tc.kept || !strings.HasSuffix(string(output), "new program\r\n") {
				t.Fatalf("told the one attached: %q", output)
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

// noted is an agent that only keeps what it was told.
type noted struct {
	told   chan string
	events chan headless.Event
}

func (n noted) Open(context.Context, headless.Start) (string, error) { return "", nil }
func (n noted) Send(_ context.Context, message headless.Message) (headless.Outcome, error) {
	if message.Text == "refuse" {
		return headless.OutcomeRefused, errors.New("not now")
	}
	n.told <- message.Text
	return headless.OutcomeAccepted, nil
}
func (noted) Interrupt(context.Context) error                       { return nil }
func (noted) Answer(context.Context, string, core.FormAnswer) error { return nil }
func (n noted) Events() <-chan headless.Event                       { return n.events }
func (noted) Process() runtime.Incarnation                          { return runtime.Incarnation{} }
func (n noted) Stop()                                               { close(n.events) }

// Digest, wake and talk all end in DeliverMember or DeliverPane. For a
// headless member that is a message to its runner, and without one nothing
// is sent; its terminal gets nothing in either case.
func TestDeliveryToAHeadlessMemberGoesToItsRunner(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	root, size := shortMemberRoot(t), ptyprotocol.Size{Cols: 80, Rows: 24}
	member, err := startMemberProcess(ctx, root, "quiet", size, ports.ProcessSpec{
		Path: "/bin/sh", Args: []string{"-c", `stty -echo; printf ready; read line; printf "read:$line"; sleep 30`, "run", "--host", core.HeadlessHost, "--", "name"},
	})
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- member.serve(ctx, size) }()
	defer func() { cancel(); <-served }()
	pane := PaneEvidence{Socket: member.socket.listener.Addr().String(), PaneID: "quiet"}
	if outcome, err := DeliverPane(ctx, root, pane, "early", 0, true); outcome != ports.DeliveryNotStarted || !errors.Is(err, headless.ErrNoRunner) {
		t.Fatalf("without a runner: %v %v", outcome, err)
	}
	agent := noted{told: make(chan string, 1), events: make(chan headless.Event)}
	running, stop := context.WithCancel(ctx)
	runner := make(chan error, 1)
	go func() {
		_, err := headless.Serve(running, headless.Member{Root: root, Pane: "quiet", Agent: agent, Observer: runtime.Observer{Process: process.Runner{}},
			Screen: io.Discard, BelowAgent: func(context.Context, int) (bool, error) { return false, nil }})
		runner <- err
	}()
	defer func() { stop(); <-runner }()
	for {
		if _, err := os.Lstat(headless.SocketPath(root, "quiet")); err == nil {
			break
		} else if ctx.Err() != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if outcome, err := DeliverPane(ctx, root, pane, "hello\nthere", 0, true); outcome != ports.DeliveryDelivered || err != nil {
		t.Fatalf("%v %v", outcome, err)
	}
	if got := <-agent.told; got != "hello\nthere" {
		t.Fatalf("told %q", got)
	}
	if outcome, err := DeliverPane(ctx, root, pane, "refuse", 0, true); outcome != ports.DeliveryNotStarted || err == nil {
		t.Fatalf("refused: %v %v", outcome, err)
	}
	client := connectMemberService(t, member.socket.listener.Addr().(*net.UnixAddr))
	if text := memberControl(t, client, ptyprotocol.Control{Tag: ptyprotocol.ControlCapture}).Text; strings.Contains(text, "read:") {
		t.Fatalf("the terminal got input: %q", text)
	}
}
