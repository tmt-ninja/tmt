//go:build rexlive

// These tests drive a real Rex server that they start themselves, with its own
// socket, state, configuration and HOME. Run: go test -tags rexlive ./internal/adapters/rex
package rex

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
)

type liveRex struct {
	t            *testing.T
	home, socket string
	command      string
	server       *exec.Cmd
}

func startRex(t *testing.T) *liveRex {
	t.Helper()
	path, ok := command()
	if !ok {
		t.Fatal("the rex command is needed for live tests")
	}
	// A socket path is short, so the root is not t.TempDir.
	root, err := os.MkdirTemp("/tmp", "tmt-rex-")
	if err != nil {
		t.Fatal(err)
	}
	r := &liveRex{t: t, home: root, socket: filepath.Join(root, "s.sock"), command: path}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	if inherited, _ := localSocket(os.Getenv("REX_SERVER")); inherited == r.socket {
		t.Fatal("refusing the inherited Rex server")
	}
	for _, name := range []string{"REX_SERVER", "REX_BLOCK", "REX_SESSION", "REX_CLIENT", "REX_CONFIG"} {
		t.Setenv(name, "")
		_ = os.Unsetenv(name)
	}
	t.Setenv("PATH", filepath.Dir(path)+":/usr/bin:/bin")
	t.Setenv("HOME", root)
	if err := os.WriteFile(filepath.Join(root, "init.lua"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	r.start()
	return r
}

func (r *liveRex) start() {
	r.t.Helper()
	r.server = exec.Command(r.command, "server", "run", "--listen", serverURL(r.socket),
		"--state-dir", filepath.Join(r.home, "state"), "--config", filepath.Join(r.home, "init.lua"))
	r.server.Env = []string{"HOME=" + r.home, "PATH=/usr/bin:/bin", "SHELL=/bin/sh", "TERM=xterm-256color", "TMPDIR=" + r.home}
	if err := r.server.Start(); err != nil {
		r.t.Fatal(err)
	}
	server := r.server
	r.t.Cleanup(func() { r.stopServer(server) })
	r.wait("the server", func() bool { _, err := os.Stat(r.socket); return err == nil })
}

func (r *liveRex) stopServer(server *exec.Cmd) {
	if server.ProcessState != nil {
		return
	}
	_ = server.Process.Signal(os.Interrupt)
	done := make(chan struct{})
	go func() { _ = server.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		_ = server.Process.Kill()
		<-done
		r.t.Error("the private Rex server did not stop by itself")
	}
}

func (r *liveRex) wait(what string, ready func() bool) {
	r.t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ready() {
			return
		}
	}
	r.t.Fatalf("timed out waiting for %s", what)
}

func (r *liveRex) rex(args ...string) []byte {
	r.t.Helper()
	cmd := exec.Command(r.command, append([]string{"--autostart=false", "--server", serverURL(r.socket)}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		r.t.Fatalf("rex %q: %v: %s", args, err, stderr.String())
	}
	return out
}

func (r *liveRex) pane(session string, argv ...string) string {
	r.t.Helper()
	var made struct {
		Blocks []string `json:"block_ids"`
	}
	out := r.rex(append([]string{"run", "-s", session, "--focus=false", "--shell=none", "--json", "--"}, argv...)...)
	if json.Unmarshal(out, &made) != nil || len(made.Blocks) != 1 {
		r.t.Fatalf("unexpected pane answer %s", out)
	}
	id, ok := paneID(made.Blocks[0])
	if !ok {
		r.t.Fatalf("unexpected block ID %q", made.Blocks[0])
	}
	return id
}

func request[T any](body T) driverprotocol.Request[T] {
	return driverprotocol.Request[T]{DeadlineMs: 2000, Body: body}
}

func TestLiveConformance(t *testing.T) {
	r := startRex(t)
	r.rex("new", "work", "--json")
	findings := driverprotocol.Check(func(args []string, body []byte) driverprotocol.DriverOutput {
		var out bytes.Buffer
		began := time.Now()
		Serve(args, bytes.NewReader(body), &out, "0.0.0-test")
		return driverprotocol.DriverOutput{Stdout: out.Bytes(), Elapsed: time.Since(began)}
	}, driverprotocol.Fixture{Socket: r.socket})
	for _, finding := range findings {
		t.Errorf("%s: %s", finding.Check, finding.Detail)
	}
}

func TestLiveInputAndCapture(t *testing.T) {
	r := startRex(t)
	r.rex("new", "work", "--json")
	d := newDriver(process.Runner{}, "0.0.0-test")
	pane := r.pane("work", "/bin/cat")
	screen := func() string {
		got, err := d.Capture(request(driverprotocol.CaptureRequest{Socket: r.socket, PaneID: pane}))
		if err != nil {
			t.Fatal(err)
		}
		return got.Text
	}
	if err := d.Input(request(driverprotocol.InputRequest{Socket: r.socket, PaneID: pane, Text: "-n 'a' $HOME é"})); err != nil {
		t.Fatal(err)
	}
	r.wait("the pasted text", func() bool { return strings.Contains(screen(), "-n 'a' $HOME é") })
	if n := strings.Count(screen(), "$HOME"); n != 1 {
		t.Fatalf("text shows %d times before Enter; it must not be submitted: %q", n, screen())
	}
	if err := d.Input(request(driverprotocol.InputRequest{Socket: r.socket, PaneID: pane, Enter: true})); err != nil {
		t.Fatal(err)
	}
	r.wait("cat to repeat the line", func() bool { return strings.Count(screen(), "$HOME") == 2 })
}

func TestLiveCaptureOfLongScrollback(t *testing.T) {
	r := startRex(t)
	r.rex("new", "work", "--json")
	d := newDriver(process.Runner{}, "0.0.0-test")
	pane := r.pane("work", "/bin/sh", "-c", `i=0; while [ $i -lt 60000 ]; do echo "line $i é"; i=$((i+1)); done; exec cat`)
	var text string
	r.wait("the last line", func() bool {
		got, err := d.Capture(request(driverprotocol.CaptureRequest{Socket: r.socket, PaneID: pane, Lines: 100}))
		text = got.Text
		return err == nil && strings.Contains(text, "line 59999 é")
	})
	if lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n"); len(lines) != 100 || lines[0] != "line 59900 é" {
		t.Fatalf("tail holds %d lines from %q", len(lines), lines[0])
	}
}

func TestLiveSnapshotServerAndMissingServer(t *testing.T) {
	r := startRex(t)
	r.rex("new", "work", "--json")
	d := newDriver(process.Runner{}, "0.0.0-test")
	pane := r.pane("work", "/bin/cat")
	server, err := d.Server(request(driverprotocol.ServerRequest{Socket: &r.socket}))
	if err != nil || server.Server == nil || server.Server.PID != uint64(r.server.Process.Pid) {
		t.Fatalf("server %+v, %v; want pid %d", server.Server, err, r.server.Process.Pid)
	}
	all, err := d.Snapshot(request(driverprotocol.SnapshotRequest{Socket: r.socket}))
	if err != nil || len(all.Panes) != 2 {
		t.Fatalf("all panes %+v, %v", all.Panes, err)
	}
	one, err := d.Snapshot(request(driverprotocol.SnapshotRequest{Socket: r.socket, Panes: &[]string{pane}}))
	if err != nil || len(one.Panes) != 1 || one.Panes[0].ID != pane || one.Panes[0].Command != "cat" {
		t.Fatalf("scoped panes %+v, %v", one.Panes, err)
	}
	block, _ := blockID(pane)
	caller, err := d.Caller(request(driverprotocol.CallerRequest{Env: map[string]string{"REX_BLOCK": block, "REX_SERVER": serverURL(r.socket)}}))
	if err != nil || caller.Pane == nil || caller.Pane.ShellPID != one.Panes[0].PanePID {
		t.Fatalf("caller %+v, %v", caller.Pane, err)
	}
	gone := filepath.Join(r.home, "none.sock")
	none, err := d.Server(request(driverprotocol.ServerRequest{Socket: &gone}))
	if err != nil || none.Server != nil {
		t.Fatalf("a missing server answered %+v, %v", none.Server, err)
	}
	if _, err := d.Snapshot(request(driverprotocol.SnapshotRequest{Socket: gone})); err == nil || err.Code != driverprotocol.ErrorUnavailable {
		t.Fatalf("a missing server's snapshot: %v", err)
	}
}

func TestLiveFocusStaysInTheCallersSession(t *testing.T) {
	r := startRex(t)
	r.rex("new", "work", "--json")
	r.rex("new", "other", "--json")
	d := newDriver(process.Runner{}, "0.0.0-test")
	here, there, away := r.pane("work", "/bin/cat"), r.pane("work", "/bin/cat"), r.pane("other", "/bin/cat")
	block, _ := blockID(here)
	t.Setenv("REX_SERVER", serverURL(r.socket))
	t.Setenv("REX_BLOCK", block)
	focus := func(pane string) (driverprotocol.FocusResponse, *failure) {
		return d.Focus(request(driverprotocol.FocusRequest{Socket: r.socket, PaneID: pane}))
	}
	if _, err := focus(here); err != nil {
		t.Fatal(err)
	}
	if got, err := focus(there); err != nil || got.Previous == nil || *got.Previous != here {
		t.Fatalf("focus answered %+v, %v; want previous %s", got, err, here)
	}
	if _, err := focus(away); err == nil || err.Code != driverprotocol.ErrorFailed || !strings.Contains(err.Message, "another Rex session") {
		t.Fatalf("focus in another session: %v", err)
	}
}
