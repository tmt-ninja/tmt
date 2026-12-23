//go:build darwin || linux

package pty

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

type attachFixture struct {
	Root     home.Root
	Identity core.Identity
	Binding  core.Binding
}

func TestAttachAuthenticatesAndDetachesOnTheSameConnection(t *testing.T) {
	script, err := exec.LookPath("script")
	if err != nil {
		t.Skip("script is required for a private interactive terminal")
	}
	root, err := os.MkdirTemp("/tmp", "tmtgo-attach-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	dir := filepath.Join(root, "pty")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "fixture.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, "/bin/sleep", "15")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = child.Process.Kill(); _ = child.Wait() }()
	pid := os.Getpid()
	starts, err := (runtime.Observer{Process: process.Runner{}}).ObserveStarts(ctx, []int{pid, child.Process.Pid})
	if err != nil || len(starts) != 2 {
		t.Fatalf("fixture incarnation = %+v, %v", starts, err)
	}
	identity := core.Identity{ID: "identity", Name: "Fixture", CanonicalName: "fixture"}
	paneStart := starts[child.Process.Pid].Start
	binding := core.Binding{ID: "binding", IdentityID: identity.ID,
		Server: core.ServerEvidence{Host: "pty", ID: "fixture", Socket: path, PID: uint64(pid), StartTime: starts[pid].Start},
		PaneID: "fixture", PanePID: uint64(child.Process.Pid), PaneIncarnation: &paneStart}
	fixture := attachFixture{Root: home.Root{Dir: root}, Identity: identity, Binding: binding}
	raw, err := json.Marshal(fixture)
	if err != nil {
		t.Fatal(err)
	}
	incorrect := binding
	incorrect.Server.PID++
	if client, err := OpenTerminal(ctx, fixture.Root, identity, incorrect); !errors.Is(err, ErrTerminalUnverified) {
		if client != nil {
			_ = client.Close()
		}
		t.Fatalf("wrong supervisor incarnation accepted: %v", err)
	}
	deadline, _ := ctx.Deadline()
	if err := listener.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	rejected, err := listener.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	if err := rejected.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	var nothing [1]byte
	n, readErr := rejected.Read(nothing[:])
	_ = rejected.Close()
	if n != 0 || !errors.Is(readErr, io.EOF) {
		t.Fatalf("unverified peer received a frame: %d, %v", n, readErr)
	}
	config := filepath.Join(root, "fixture.json")
	if err := os.WriteFile(config, raw, 0600); err != nil {
		t.Fatal(err)
	}

	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args := []string{executable, "-test.run=^TestAttachFixtureHelper$"}
	var command *exec.Cmd
	if goruntime.GOOS == "darwin" {
		command = exec.CommandContext(ctx, script, append([]string{"-q", "/dev/null"}, args...)...)
	} else {
		for i, arg := range args {
			args[i] = "'" + strings.ReplaceAll(arg, "'", "'\\''") + "'"
		}
		command = exec.CommandContext(ctx, script, "-q", "-c", strings.Join(args, " "), "/dev/null")
	}
	command.Env = append(os.Environ(), "TMT_TEST_ATTACH_FIXTURE="+config, "TERM=xterm-256color")
	input, err := command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	output := &attachFixtureOutput{painted: make(chan struct{})}
	command.Stdout, command.Stderr = output, output
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	finished := false
	defer func() {
		if !finished {
			cancel()
			_ = command.Wait()
		}
	}()
	peer, err := listener.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if err := peer.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	decoder := ptyprotocol.NewDecoder()
	read := func(want ptyprotocol.ClientMessageKind) ptyprotocol.ClientMessage {
		t.Helper()
		for {
			frame, ok, err := decoder.NextClient()
			if err != nil {
				t.Fatal(err)
			}
			if ok {
				if frame.Tag != want {
					t.Fatalf("received frame %+v, want %v", frame, want)
				}
				return frame
			}
			var buf [4096]byte
			n, err := peer.Read(buf[:])
			if n > 0 {
				if err := decoder.Push(buf[:n]); err != nil {
					t.Fatal(err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		}
	}
	send := func(frame ptyprotocol.ServerMessage) {
		t.Helper()
		if err := fullWrite(peer, frame.Encode()); err != nil {
			t.Fatal(err)
		}
	}
	if hello := read(ptyprotocol.ClientHello); hello.Version != ptyprotocol.Version {
		t.Fatalf("hello = %+v", hello)
	}
	size := ptyprotocol.Size{Cols: 80, Rows: 24}
	send(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerWelcome, Version: ptyprotocol.Version, Size: size})
	if inspect := read(ptyprotocol.ClientControl); inspect.Control.Tag != ptyprotocol.ControlInspect {
		t.Fatalf("inspect = %+v", inspect)
	}
	marker := binding.Marker(identity)
	markerBytes, err := json.Marshal(driverprotocol.Marker{Name: string(marker.Name), CanonicalName: marker.CanonicalName,
		IdentityID: string(marker.IdentityID), BindingID: string(marker.BindingID), ServerID: marker.ServerID, PanePID: marker.PanePID})
	if err != nil {
		t.Fatal(err)
	}
	send(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerControl, Control: &ptyprotocol.ControlReply{
		Tag: ptyprotocol.ReplyState, SupervisorPID: uint32(pid), PanePID: uint32(child.Process.Pid), Marker: new(string(markerBytes)),
	}})
	resize := read(ptyprotocol.ClientResize)
	if want := (ptyprotocol.Size{Cols: 1000, Rows: 24}); resize.Size != want {
		t.Fatalf("local size sent to member = %+v, want %+v", resize.Size, want)
	}
	read(ptyprotocol.ClientTakeSole)
	read(ptyprotocol.ClientSnapshot)
	send(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerSnapshotStart})
	send(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerSnapshotData, Data: []byte("verified-frame")})
	send(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerSnapshotEnd, Size: resize.Size})
	send(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerResized, Size: ptyprotocol.Size{Cols: 73, Rows: 19}})
	send(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerOutput, Data: []byte("peer-resize-received")})
	select {
	case <-output.painted:
	case <-ctx.Done():
		_ = command.Wait()
		finished = true
		t.Fatalf("attach did not paint private snapshot: %q", output.buffer.String())
	}
	if _, err := io.WriteString(input, "keys\x1cnot forwarded"); err != nil {
		t.Fatal(err)
	}
	if got := read(ptyprotocol.ClientInput); string(got.Data) != "keys" {
		t.Fatalf("relayed input = %q", got.Data)
	}
	read(ptyprotocol.ClientDetach)
	err = command.Wait()
	finished = true
	view := output.buffer.String()
	if err != nil || !strings.Contains(view, "verified-frame") || !strings.Contains(view, "attach-detached") {
		t.Fatalf("attach process = %v, output = %q", err, view)
	}
	if !strings.Contains(view, "\x1b[?2004l\x1b[?1004l") || !strings.Contains(view, "\x1b[9999;1H\r\nattach-detached") {
		t.Fatalf("attach did not reset modes and leave the cursor on a fresh line before returning: %q", view)
	}
	if notice, enter := strings.Index(view, "local-clamp"), strings.Index(view, string(enterScreen(24))); notice < 0 ||
		enter < notice || strings.Contains(view, "\x1b[8;19;73t") {
		t.Fatalf("notice did not precede the attached screen or peer resized the outer terminal: %q", view)
	}
}

func TestAttachReportsChangedLocalClamps(t *testing.T) {
	var notices []AttachResizeNotice
	dimensions := attachDimensions{notice: func(notice AttachResizeNotice) error {
		notices = append(notices, notice)
		return nil
	}}
	for _, step := range []struct {
		cols, rows int
		raw        bool
		want       ptyprotocol.Size
		notices    int
	}{
		{1001, 24, false, ptyprotocol.Size{Cols: 1000, Rows: 24}, 1},
		{1001, 24, true, ptyprotocol.Size{Cols: 1000, Rows: 24}, 1},
		{1002, 24, true, ptyprotocol.Size{Cols: 1000, Rows: 24}, 2},
		{92, 31, true, ptyprotocol.Size{Cols: 92, Rows: 31}, 2},
		{0, 0, true, ptyprotocol.Size{Cols: 1, Rows: 1}, 3},
	} {
		size, err := dimensions.observe(step.cols, step.rows, step.raw)
		if err != nil || size != step.want || len(notices) != step.notices {
			t.Fatalf("step %+v: size=%+v notices=%+v error=%v", step, size, notices, err)
		}
	}
	if notices[0].Raw || !notices[1].Raw || !notices[2].Raw ||
		notices[0].Size != notices[1].Size || notices[2].Size != (ptyprotocol.Size{Cols: 1, Rows: 1}) {
		t.Fatalf("resize notices = %+v", notices)
	}
}

func TestAttachScreenRestoresNativeModesAfterPartialEnter(t *testing.T) {
	const enter = "\x1b[r\x1b[3;1H\n\n\n\x1b[H"
	const displayModes = "\x1b[?1049l\x1b[0m\x1b[r\x1b[?6l\x1b[?7h\x1b[?25h\x1b[9999;1H\r\n"
	writeFailure := errors.New("fixture mode reset failed")
	for _, partial := range []bool{false, true} {
		var writes []string
		output := attachWriterFunc(func(data []byte) (int, error) {
			writes = append(writes, string(data))
			if partial && len(writes) == 1 {
				return len(data) - 1, nil
			}
			if partial && len(writes) == 2 {
				return 0, writeFailure
			}
			return len(data), nil
		})
		relayed := false
		_, err := withAttachScreen(output, 3, func() (AttachEnd, error) {
			relayed = true
			return AttachEnd{Kind: AttachDetached}, nil
		})
		if relayed == partial || (!partial && err != nil) ||
			(partial && (!errors.Is(err, io.ErrShortWrite) || !errors.Is(err, writeFailure))) {
			t.Fatalf("partial=%t: relayed=%t error=%v", partial, relayed, err)
		}
		if len(writes) != 3 || writes[0] != enter || writes[1] != resetInputModes || writes[2] != displayModes {
			t.Fatalf("partial=%t: unexpected restore sequence: %q", partial, writes)
		}
	}
}

type attachWriterFunc func([]byte) (int, error)

func (f attachWriterFunc) Write(data []byte) (int, error) { return f(data) }

type attachFixtureOutput struct {
	buffer  bytes.Buffer
	painted chan struct{}
	seen    bool
}

func (o *attachFixtureOutput) Write(data []byte) (int, error) {
	n, err := o.buffer.Write(data)
	if !o.seen && bytes.Contains(o.buffer.Bytes(), []byte("peer-resize-received")) {
		o.seen = true
		close(o.painted)
	}
	return n, err
}

func TestAttachFixtureHelper(t *testing.T) {
	config := os.Getenv("TMT_TEST_ATTACH_FIXTURE")
	if config == "" {
		return
	}
	if !strings.HasPrefix(filepath.Base(filepath.Dir(config)), "tmtgo-attach-") || filepath.Base(config) != "fixture.json" {
		t.Fatal("attach fixture requires its private test root")
	}
	raw, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	var fixture attachFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.Root.Dir != filepath.Dir(config) {
		t.Fatal("attach fixture root changed")
	}
	client, err := OpenTerminal(t.Context(), fixture.Root, fixture.Identity, fixture.Binding)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	setSize := exec.Command("/bin/stty", "rows", "24", "cols", "1001")
	setSize.Stdin = os.Stdin
	if err := setSize.Run(); err != nil {
		t.Fatal(err)
	}
	terminalModes := func() [3]string {
		t.Helper()
		command := exec.Command("/bin/stty", "-a")
		command.Stdin = os.Stdin
		text, err := command.Output()
		if err != nil {
			t.Fatal(err)
		}
		var modes [3]string
		for _, word := range strings.Fields(strings.ReplaceAll(string(text), ";", " ")) {
			switch strings.TrimPrefix(word, "-") {
			case "icanon":
				modes[0] = word
			case "echo":
				modes[1] = word
			case "isig":
				modes[2] = word
			}
		}
		if modes[0] == "" || modes[1] == "" || modes[2] == "" {
			t.Fatal("fixture could not observe the terminal mode")
		}
		return modes
	}
	before := terminalModes()
	end, err := client.AttachWithResizeNotice(t.Context(), os.Stdin, os.Stdout, true, func(notice AttachResizeNotice) error {
		if notice.Raw || notice.Size != (ptyprotocol.Size{Cols: 1000, Rows: 24}) {
			return errors.New("unexpected resize notice")
		}
		_, err := io.WriteString(os.Stdout, "local-clamp\n")
		return err
	})
	if err != nil || end.Kind != AttachDetached || end.ExitStatus() != 0 {
		t.Fatalf("attach = %+v, %v", end, err)
	}
	// Darwin can set the transient PENDIN bit on return to canonical input.
	// Compare the input modes changed by raw attachment.
	if after := terminalModes(); before != after {
		t.Fatalf("terminal modes before = %v, after = %v", before, after)
	}
	physicalSize := exec.Command("/bin/stty", "size")
	physicalSize.Stdin = os.Stdin
	if size, err := physicalSize.Output(); err != nil || strings.TrimSpace(string(size)) != "24 1001" {
		t.Fatalf("peer changed physical terminal size: %q, %v", size, err)
	}
	_, _ = io.WriteString(os.Stdout, "attach-detached\n")
}

func TestAttachPassesScreenSwitchesAndKeepsTheOuterHistory(t *testing.T) {
	for cut := range 24 {
		text := []byte("x\x1b[?1049;25hy\x1b[31mz\x1b[3J!\x1b[2J")
		var modes screenSwitches
		got := string(append(modes.filter(text[:cut]), modes.filter(text[cut:])...))
		if got != "x\x1b[?1049;25hy\x1b[31mz!\x1b[2J" || !modes.alternate || modes.left || modes.reset {
			t.Fatalf("cut %d: %q, %+v", cut, got, modes)
		}
		if modes.filter([]byte("\x1b[?1049l")); modes.alternate || !modes.left {
			t.Fatalf("cut %d: leaving was not seen: %+v", cut, modes)
		}
	}
	for sent, want := range map[string]string{
		"a\x1b[03Jb": "ab", "a\x1b[?3Jb": "ab", "a\x1b[?003Jb": "ab", "a\x1b[3;1Jb": "ab",
		"\x1b[J\x1b[0J\x1b[13J\x1b[30J\x1b[?2J\x1b[3K": "\x1b[J\x1b[0J\x1b[13J\x1b[30J\x1b[?2J\x1b[3K",
	} {
		var modes screenSwitches
		if got := string(modes.filter([]byte(sent))); got != want {
			t.Errorf("%q passed %q, want %q", sent, got, want)
		}
	}
	var modes screenSwitches
	if got := string(modes.filter([]byte("a\x1bcb"))); strings.Contains(got, "\x1bc") || !modes.reset {
		t.Fatalf("a full reset reached the outer terminal: %q, %+v", got, modes)
	}
	var screen attachScreen
	err := screen.frame(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerSnapshotData}, io.Discard, nil)
	if !errors.Is(err, errTerminalProtocol) {
		t.Fatalf("unframed snapshot: %v", err)
	}
}
