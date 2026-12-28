//go:build darwin || linux

package channel

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

const piTestIdentity = "33333333-3333-4333-8333-333333333333"

type piFixture struct {
	root     home.Root
	binding  core.Binding
	identity core.Identity
	self     core.ProcessIncarnation
	session  string
	frames   chan piFrame
}

// newPiFixture enrolls one Pi binding whose launch owner and foreground are
// this test process, so the socket peer is the recorded foreground.
func newPiFixture(t *testing.T, reply func(piFrame) string, hello string) *piFixture {
	t.Helper()
	seen, err := runtime.Observer{Process: process.Runner{}}.Observe(t.Context(), os.Getpid())
	if err != nil || seen.State != runtime.Alive {
		t.Fatalf("observe self %+v: %v", seen, err)
	}
	self := core.ProcessIncarnation{PID: uint64(seen.Incarnation.PID), StartIdentity: seen.Incarnation.Start}
	// Unix socket paths are short; keep the root under a short private temp dir.
	dir, err := os.MkdirTemp("", "pi")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	session := "pi-session-1"
	f := &piFixture{root: home.Root{Dir: dir}, self: self, session: session, frames: make(chan piFrame, 1),
		identity: core.Identity{ID: piTestIdentity, Name: "Pi"}}
	f.binding = core.Binding{ID: piTestBinding, IdentityID: piTestIdentity, PaneID: "%1", PanePID: 42,
		Server:  core.ServerEvidence{Host: "tmux", ID: "server", Socket: "/tmp/tmux-test", PID: 7, StartTime: "ps-v1:start"},
		Session: core.BindingSessionState{RuntimeState: "running", Runtime: &self, ProviderSessionID: &session, LaunchOwner: &self}}
	record, err := json.Marshal(claudeRecord{Version: 1, BindingID: piTestBinding, IdentityID: piTestIdentity,
		Generation: "22222222-2222-4222-8222-222222222222", LaunchOwner: storedProcess(self),
		Pane: new(recordedPane(f.binding)), Foreground: new(storedProcess(self))})
	if err != nil {
		t.Fatal(err)
	}
	writePiRecord(t, f.root, string(record))
	if reply == nil {
		return f
	}
	listener, err := net.Listen("unix", filepath.Join(piChannelDirectory(f.root), piTestBinding+".sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	if hello == "" {
		hello = fmt.Sprintf(`{"version":1,"session":%q,"pid":%d}`, session, self.PID)
	}
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.Write([]byte(hello + "\n"))
		line, err := bufio.NewReader(conn).ReadBytes('\n')
		if err != nil {
			return
		}
		var frame piFrame
		_ = json.Unmarshal(line, &frame)
		f.frames <- frame
		_, _ = conn.Write([]byte(reply(frame) + "\n"))
	}()
	return f
}

func (f *piFixture) send(t *testing.T, deadlineAfter uint64, request bool) PiSendResult {
	t.Helper()
	const now = 1_000_000
	var req *PiRequest
	if request {
		deadline := uint64(now) + deadlineAfter
		req = &PiRequest{Attempt: "attempt-1", Urgent: true, DeadlineMs: &deadline}
	}
	return SendPi(t.Context(), process.Runner{}, PiDelivery{Root: f.root, Identity: f.identity, Binding: &f.binding,
		Content: "hello pi", Request: req, NowMs: func() uint64 { return now }})
}

func startedReply(f *piFixture, content string) func(piFrame) string {
	return func(frame piFrame) string {
		digest := sha256.Sum256([]byte(content))
		return fmt.Sprintf(`{"outcome":"started","attempt":%q,"generation":%q,"session":%q,"sha256":%q}`,
			frame.Attempt, frame.Generation, f.session, hex.EncodeToString(digest[:]))
	}
}

// Native drivers/pi/channel.rs send: a receipt for this exact attempt,
// generation, session and content is MessageStarted; anything else is
// unacknowledged and never a paste.
func TestSendPiStartsOnlyTheExactCorrelatedMessage(t *testing.T) {
	var f *piFixture
	f = newPiFixture(t, func(frame piFrame) string { return startedReply(f, "hello pi")(frame) }, "")
	got := f.send(t, 5_000, true)
	if got.Outcome != SendQueued || !got.Started {
		t.Fatalf("started = %+v", got)
	}
	frame := <-f.frames
	want := piFrame{Version: 1, Generation: "22222222-2222-4222-8222-222222222222", Session: f.session,
		Attempt: "attempt-1", Urgent: true, Deadline: 1_005_000, Content: "hello pi"}
	if frame != want {
		t.Fatalf("frame %+v, want %+v", frame, want)
	}

	f = newPiFixture(t, func(frame piFrame) string { return startedReply(f, "other text")(frame) }, "")
	if got := f.send(t, 5_000, true); got.Outcome != SendUnacknowledged || got.Started {
		t.Fatalf("wrong digest = %+v", got)
	}
	f = newPiFixture(t, func(piFrame) string { return `{"outcome":"refused"}` }, "")
	if got := f.send(t, 5_000, true); got.Outcome != SendDenied || got.Fault != ChannelRefused {
		t.Fatalf("refused = %+v", got)
	}
	f = newPiFixture(t, func(piFrame) string { return `{"outcome":"refused","extra":1}` }, "")
	if got := f.send(t, 5_000, true); got.Outcome != SendUnacknowledged {
		t.Fatalf("unknown reply field = %+v", got)
	}
}

func TestSendPiRefusesBeforeDisclosingTheMessage(t *testing.T) {
	never := func(piFrame) string { return `{"outcome":"refused"}` }
	for _, tc := range []struct {
		name    string
		hello   string
		change  func(*piFixture)
		after   uint64
		request bool
		outcome SendOutcome
		fault   SendFault
	}{
		{"no request deadline", "", nil, 5_000, false, SendDenied, ChannelRefused},
		{"deadline past the receipt window", "", nil, 30_001, true, SendDenied, ChannelNotReady},
		{"deadline already passed", "", nil, 0, true, SendDenied, ChannelNotReady},
		{"another session greets", `{"version":1,"session":"other","pid":1}`, nil, 5_000, true, SendDenied, ChannelMismatch},
		{"greeting with an unknown field", `{"version":1,"session":"pi-session-1","pid":1,"x":1}`, nil, 5_000, true, SendDenied, ChannelMismatch},
		{"another identity", "", func(f *piFixture) { f.identity.ID = "44444444-4444-4444-8444-444444444444" }, 5_000, true, SendDenied, ChannelMismatch},
		{"another pane", "", func(f *piFixture) { f.binding.PanePID = 43 }, 5_000, true, SendDenied, ChannelMismatch},
		{"not running", "", func(f *piFixture) { f.binding.Session.RuntimeState = "starting" }, 5_000, true, SendDenied, ChannelNotReady},
		{"no provider session", "", func(f *piFixture) { f.binding.Session.ProviderSessionID = nil }, 5_000, true, SendDenied, ChannelNotReady},
		{"another live launch owns the binding", "", func(f *piFixture) {
			other := core.ProcessIncarnation{PID: 1, StartIdentity: "ps-v1:Sat Jan 1 00:00:00 2000"}
			f.binding.Session.LaunchOwner = &other
		}, 5_000, true, SendDenied, ChannelMismatch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPiFixture(t, never, tc.hello)
			if tc.change != nil {
				tc.change(f)
			}
			got := f.send(t, tc.after, tc.request)
			if got.Outcome != tc.outcome || got.Fault != tc.fault || got.Started {
				t.Fatalf("got %+v, want %v %v", got, tc.outcome, tc.fault)
			}
			select {
			case frame := <-f.frames:
				t.Fatalf("message disclosed: %+v", frame)
			default:
			}
		})
	}
	// No record is not enrolled: the pane guard may paste. No socket is unreachable.
	f := newPiFixture(t, nil, "")
	if err := os.Remove(filepath.Join(piChannelDirectory(f.root), piTestBinding+".json")); err != nil {
		t.Fatal(err)
	}
	if got := f.send(t, 5_000, true); got.Outcome != SendUnsupported {
		t.Fatalf("no record = %+v", got)
	}
	f = newPiFixture(t, nil, "")
	if got := f.send(t, 5_000, true); got.Outcome != SendDenied || got.Fault != ChannelUnreachable {
		t.Fatalf("no socket = %+v", got)
	}
}

func TestMemberQuestionBeforeChannelWrite(t *testing.T) {
	f := newPiFixture(t, func(piFrame) string { return "" }, "")
	ctx := WithInputCheck(t.Context(), func(context.Context, func() (string, error)) error { return ErrMemberQuestion })
	deadline := uint64(1005000)
	got := SendPi(ctx, process.Runner{}, PiDelivery{Root: f.root, Identity: f.identity, Binding: &f.binding, Content: "hello", Request: &PiRequest{Attempt: "attempt-1", DeadlineMs: &deadline}, NowMs: func() uint64 { return 1000000 }})
	if got.Outcome != SendQuestion || got.Started {
		t.Fatal(got)
	}
	select {
	case <-f.frames:
		t.Fatal("unexpected message")
	default:
	}
}
