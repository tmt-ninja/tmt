//go:build rexlive

// These tests drive a real Rex server that they start themselves, with its own
// socket, state, configuration and HOME. Run: go test -tags rexlive ./internal/adapters/rex
package rex

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/clitest"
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
	root, err := os.MkdirTemp("", "tmt-rex-")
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
	r.server.Env = append(clitest.HostGuardEnv(), "HOME="+r.home, "PATH=/usr/bin:/bin", "SHELL=/bin/sh", "TERM=xterm-256color", "TMPDIR="+r.home)
	if err := r.server.Start(); err != nil {
		r.t.Fatal(err)
	}
	server := r.server
	r.t.Cleanup(func() { r.stopServer(server) })
	r.wait("the server", func() bool { _, err := os.Stat(r.socket); return err == nil })
	// Before any other pane opens, one proves that it cannot reach the host.
	seen := filepath.Join(r.home, "pane-environment")
	_ = os.Remove(seen)
	r.rex("new", "guard", "--shell=none", "--json", "--", "/bin/sh", "-c", clitest.HostPaneReport(seen))
	r.wait("a pane to report its environment", func() bool { _, err := os.Stat(seen); return err == nil })
	if err := clitest.CheckHostPane(seen); err != nil {
		r.t.Fatal(err)
	}
	r.rex("kill", "guard")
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
	if stale, err := d.Caller(request(driverprotocol.CallerRequest{Env: map[string]string{"REX_BLOCK": block, "REX_SERVER": serverURL(gone)}})); err != nil || stale.Pane != nil {
		t.Fatalf("variables that outlived their server answered %+v, %v", stale.Pane, err)
	}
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

const testServerID = "11111111-1111-4111-8111-111111111111"

func marker(binding string, pid uint64) driverprotocol.Marker {
	return driverprotocol.Marker{Name: "Agent", CanonicalName: "agent", IdentityID: "22222222-2222-4222-8222-222222222222",
		BindingID: binding, ServerID: testServerID, PanePID: pid}
}

const (
	firstBinding  = "33333333-3333-4333-8333-333333333333"
	secondBinding = "44444444-4444-4444-8444-444444444444"
)

type livePanes struct {
	*driver
	r   *liveRex
	dir string
}

func (l livePanes) read(pane string) (driverprotocol.Pane, *failure) {
	l.r.t.Helper()
	got, err := l.Snapshot(driverprotocol.Request[driverprotocol.SnapshotRequest]{DeadlineMs: 2000, StateDir: l.dir,
		Body: driverprotocol.SnapshotRequest{Socket: l.r.socket, Panes: &[]string{pane}}})
	if err != nil {
		return driverprotocol.Pane{}, err
	}
	if len(got.Panes) != 1 {
		l.r.t.Fatalf("pane %s answered %+v", pane, got.Panes)
	}
	return got.Panes[0], nil
}

func (l livePanes) seen(pane string) driverprotocol.Pane {
	l.r.t.Helper()
	got, err := l.read(pane)
	if err != nil {
		l.r.t.Fatal(err)
	}
	return got
}

func (l livePanes) publish(pane, binding, expected string) *failure {
	l.r.t.Helper()
	pid := l.pid(pane)
	return l.Publish(driverprotocol.Request[driverprotocol.PublishRequest]{DeadlineMs: 2000, StateDir: l.dir,
		Body: driverprotocol.PublishRequest{Socket: l.r.socket, PaneID: pane, PanePID: pid, ExpectedBindingID: &expected, Marker: marker(binding, pid)}})
}

func (l livePanes) pid(pane string) uint64 {
	l.r.t.Helper()
	got, err := l.Snapshot(request(driverprotocol.SnapshotRequest{Socket: l.r.socket, Panes: &[]string{pane}}))
	if err != nil || len(got.Panes) != 1 {
		l.r.t.Fatalf("pane %s: %+v, %v", pane, got.Panes, err)
	}
	return got.Panes[0].PanePID
}

func (l livePanes) clear(pane, binding string) bool {
	l.r.t.Helper()
	got, err := l.Clear(driverprotocol.Request[driverprotocol.ClearRequest]{DeadlineMs: 2000, StateDir: l.dir,
		Body: driverprotocol.ClearRequest{Socket: l.r.socket, PaneID: pane, BindingID: binding}})
	if err != nil {
		l.r.t.Fatal(err)
	}
	return got.Cleared
}

func (r *liveRex) panes() livePanes {
	r.t.Helper()
	dir := filepath.Join(r.home, "driver-state")
	if err := os.Mkdir(dir, 0700); err != nil {
		r.t.Fatal(err)
	}
	return livePanes{driver: newDriver(process.Runner{}, "0.0.0-test"), r: r, dir: dir}
}

func TestLiveMarkersFollowTheExactPaneProcess(t *testing.T) {
	r := startRex(t)
	r.rex("new", "work", "--json")
	l, pane := r.panes(), r.pane("work", "/bin/cat")
	if got := l.seen(pane); got.Marker != nil || got.OpenedByTMT {
		t.Fatalf("a new pane reads %+v", got)
	}
	if err := l.publish(pane, firstBinding, ""); err != nil {
		t.Fatal(err)
	}
	if err := l.publish(pane, firstBinding, ""); err != nil {
		t.Fatalf("an equal retry: %v", err)
	}
	if err := l.publish(pane, secondBinding, ""); err == nil || err.Code != driverprotocol.ErrorRefused {
		t.Fatalf("a bound pane took another marker: %v", err)
	}
	if got := l.seen(pane); got.Marker == nil || *got.Marker != marker(firstBinding, got.PanePID) {
		t.Fatalf("marker %+v", got.Marker)
	}
	if err := l.publish(pane, secondBinding, firstBinding); err != nil {
		t.Fatalf("replacing the expected marker: %v", err)
	}
	if l.clear(pane, firstBinding) {
		t.Fatal("cleared a marker of another binding")
	}

	r.stopServer(r.server)
	if _, err := l.read(pane); err == nil || err.Code != driverprotocol.ErrorUnavailable {
		t.Fatalf("a stopped server: %v", err)
	}
	r.start()
	if got := l.seen(pane); got.Marker != nil {
		t.Fatalf("the restored pane kept the marker of an ended process: %+v", got)
	}
	if l.clear(pane, secondBinding) {
		t.Fatal("cleared a marker the restored pane does not carry")
	}
	if err := l.publish(pane, secondBinding, ""); err != nil {
		t.Fatal(err)
	}
	if rows, err := readMarks(l.dir); err != nil || len(rows) != 1 {
		t.Fatalf("rows after a restart %+v, %v; want only the live pane", rows, err)
	}
	if !l.clear(pane, secondBinding) || l.seen(pane).Marker != nil {
		t.Fatal("the marker was not cleared")
	}
}

func TestLiveDamagedFileKeepsEveryPaneUnknown(t *testing.T) {
	r := startRex(t)
	r.rex("new", "work", "--json")
	l := r.panes()
	one, two, three := r.pane("work", "/bin/cat"), r.pane("work", "/bin/cat"), r.pane("work", "/bin/cat")
	if err := l.publish(one, firstBinding, ""); err != nil {
		t.Fatal(err)
	}
	if err := l.publish(two, secondBinding, ""); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(l.dir, marksFile)
	good, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, good[:len(good)/2], 0600); err != nil {
		t.Fatal(err)
	}
	for _, pane := range []string{one, two, three} {
		if got, err := l.read(pane); err == nil || err.Code != driverprotocol.ErrorUnavailable {
			t.Errorf("pane %s answered %+v, %v", pane, got, err)
		}
	}
	refused := l.publish(three, "55555555-5555-4555-8555-555555555555", "")
	if refused == nil || refused.Code != driverprotocol.ErrorFailed || !strings.Contains(refused.Message, file) ||
		!strings.Contains(refused.Message, "delete it, exit the agents in Rex, then resume them") {
		t.Fatalf("publish over a damaged file: %v", refused)
	}
	if after, err := os.ReadFile(file); err != nil || !bytes.Equal(after, good[:len(good)/2]) {
		t.Fatalf("publish changed the damaged file (%v)", err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := l.publish(one, firstBinding, ""); err != nil || l.seen(one).Marker == nil {
		t.Fatalf("publish after the file was deleted: %v", err)
	}
}

func TestLiveOnePublisherWins(t *testing.T) {
	r := startRex(t)
	r.rex("new", "work", "--json")
	l, pane := r.panes(), r.pane("work", "/bin/cat")
	pid := l.pid(pane)
	const publishers = 6
	results := make(chan *failure, publishers)
	for i := range publishers {
		binding := strings.Replace(firstBinding, "3", string(rune('a'+i)), 1)
		go func() {
			empty := ""
			results <- newDriver(process.Runner{}, "0.0.0-test").Publish(driverprotocol.Request[driverprotocol.PublishRequest]{
				DeadlineMs: 5000, StateDir: l.dir, Body: driverprotocol.PublishRequest{Socket: r.socket, PaneID: pane, PanePID: pid,
					ExpectedBindingID: &empty, Marker: marker(binding, pid)}})
		}()
	}
	won := 0
	for range publishers {
		if err := <-results; err == nil {
			won++
		} else if err.Code != driverprotocol.ErrorRefused {
			t.Errorf("a losing publisher: %v", err)
		}
	}
	if won != 1 {
		t.Fatalf("%d publishers bound the pane", won)
	}
}

func TestLiveRunInRexSession(t *testing.T) {
	bin := t.TempDir()
	exe := filepath.Join(bin, "tmt")
	if err := clitest.LinkBuild(t.Context(), exe, "../../../cmd/tmt", "-tags=nativecompat"); err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	server := clitest.StartHostTmux(t, bin)
	path := os.Getenv("PATH")
	r := startRex(t)
	t.Setenv("PATH", filepath.Dir(r.command)+":"+path)
	// Both the template and the driver use the private server. Its panes
	// have a clean PATH, so give the driver the same private client there.
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'" }
	trace := filepath.Join(bin, "driver-ops")
	defer func() {
		if t.Failed() {
			ops, err := os.ReadFile(trace)
			t.Logf("private Rex driver operations on %s: %s (%v)", r.socket, strings.Join(strings.Fields(string(ops)), ", "), err)
		}
	}()
	driver := filepath.Join(bin, "tmt-driver-rex")
	for file, script := range map[string]string{
		filepath.Join(bin, "rex"): "client=" + quote(r.command) + "\nserver=" + quote(serverURL(r.socket)) + `
case " $* " in
  *" --server $server "*) exec "$client" "$@" ;;
  *" --server "*) exit 97 ;;
  *) exec "$client" --server "$server" "$@" ;;
esac`,
		driver: "printf '%s\\n' \"$3\" >> " + quote(trace) + "\nexport PATH=" + quote(bin+":/usr/bin:/bin") + "\nexport REX_SERVER=" + quote(serverURL(r.socket)) + "\nexec " + quote(exe) + " \"$@\"",
	} {
		if err := os.WriteFile(file, []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	env := append(clitest.HostGuardEnv(), "HOME="+r.home, "TMT_HOME="+state, "PATH="+bin+":/usr/bin:/bin")
	run := func(status int, args ...string) []byte {
		t.Helper()
		got, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{Path: exe, Args: args, Dir: r.home, Env: env,
			Timeout: 50 * time.Second, MaxOut: 64 << 10})
		if err != nil || got.ExitCode != status || got.Truncated {
			var opened struct{ Pane string }
			if json.Unmarshal(got.Stdout, &opened) == nil && opened.Pane != "" {
				screen, failure := newDriver(process.Runner{}, "0.0.0-test").Capture(request(driverprotocol.CaptureRequest{Socket: r.socket, PaneID: opened.Pane}))
				t.Logf("private pane: %q (%v)", screen.Text, failure)
			}
			t.Fatalf("%q: exit %d (%v): %s%s", args, got.ExitCode, err, got.Stdout, got.Stderr)
		}
		return got.Stdout
	}
	// Each launcher can still publish a snapshot after its child exits.
	// Close only our own panes and observe both processes before removing state.
	stop := func(name string) {
		t.Helper()
		record, err := os.ReadFile(filepath.Join(r.home, name+".pids"))
		var child, launcher int
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fmt.Sscan(string(record), &child, &launcher); err != nil {
			t.Fatal(err)
		}
		pids := []int{child, launcher}
		starts, ok := sys.ReadProcessStarts(t.Context(), pids)
		if !ok || len(starts) != 2 || starts[0].Parent != launcher || starts[1].State == 'X' || starts[1].State == 'Z' {
			t.Fatalf("missing live child and launcher for %s: %v", name, starts)
		}
		out := run(0, "stop", name, "--close", "--json")
		var stopped struct{ Outcome, Pane string }
		if json.Unmarshal(out, &stopped) != nil || stopped.Outcome != "stopped" || stopped.Pane != "closed" {
			t.Fatalf("stop %s: %s", name, out)
		}
		r.wait(name+" and its launcher to exit", func() bool {
			now, ok := sys.ReadProcessStarts(t.Context(), pids)
			if !ok || len(now) != len(starts) {
				return false
			}
			for i, observed := range now {
				if observed.State != 'X' && observed.SameStart(starts[i]) {
					return false
				}
			}
			return true
		})
	}
	// The program reports its own PID and parent before blocking on input. Verify them
	// through the OS independently of the store the CLI uses for stop.
	const program = `printf '%s %s\n' "$$" "$PPID" > "$1" && read -r line`
	args := []string{"run", "--json", "--host", "rex", "--session", "Team", "--save", "Worker",
		"/bin/sh", "-c", program, "fixture", filepath.Join(r.home, "Worker.pids")}
	if out := run(3, args...); !bytes.Contains(out, []byte("driver install rex")) {
		t.Fatalf("unapproved: %s", out)
	}
	run(0, "driver", "install", driver, "--yes", "--json")
	// Verify the installed driver's view after the guard session closes.
	// The actual start below is issued exactly once, even on a slow host.
	r.wait("the approved driver to see the private Rex server", func() bool {
		data := run(0, "discover", "--host", "rex", "--json")
		var seen struct {
			Sources []struct{ Host, Socket, Status string }
		}
		if err := json.Unmarshal(data, &seen); err != nil || len(seen.Sources) != 1 || seen.Sources[0].Host != "rex" {
			t.Fatalf("unexpected discovery: %s (%v)", data, err)
		}
		source := seen.Sources[0]
		if source.Status != "ok" {
			t.Logf("private driver not ready: %s", data)
			return false
		}
		if source.Socket != r.socket {
			t.Fatalf("unexpected Rex socket %q", source.Socket)
		}
		return true
	})
	out := run(0, args...)
	var report struct{ Member, Host, Session, Pane, Status string }
	if err := json.Unmarshal(out, &report); err != nil || report.Member != "Worker" || report.Host != "rex" ||
		report.Session != "Team" || report.Status != "started" {
		t.Fatalf("run: %s (%v)", out, err)
	}
	defer stop("Worker")
	live := r.panes()
	pane := live.seen(report.Pane)
	want, err := filepath.EvalSymlinks(r.home)
	if err != nil || pane.ID != report.Pane || pane.Cwd == nil || *pane.Cwd != want && *pane.Cwd != r.home {
		t.Fatalf("wrong pane or folder for %s: %+v, %v", out, pane, err)
	}

	// Run the same script from a terminal in each host. Only the fixture
	// setup selects a socket. The script itself just names the other host.
	cross := func(host, name string) string {
		t.Helper()
		file := filepath.Join(r.home, name+".json")
		script := `"$1" run --host "$2" --session Team --save --json "$3" /bin/sh -c "$5" fixture "$6" > "$4.tmp" 2>&1; mv "$4.tmp" "$4"`
		argv := []string{"/bin/sh", "-c", script, "launch", exe, host, name, file, program, filepath.Join(r.home, name+".pids")}
		if host == "rex" {
			params := append([]string{"new-window", "-d", "-t", "=t:"}, clitest.PaneEnvironment(t, env)...)
			server.Run(append(append(params, "--"), argv...)...)
		} else {
			launch := []string{"/usr/bin/env", "TMT_HOME=" + state, "PATH=" + bin + ":/usr/bin:/bin",
				"TMUX_TMPDIR=" + filepath.Dir(filepath.Dir(server.Socket))}
			r.pane("Team", append(launch, argv...)...)
		}
		r.wait(name+" launch", func() bool { _, err := os.Stat(file); return err == nil })
		data, err := os.ReadFile(file)
		if err != nil || json.Unmarshal(data, &report) != nil || report.Member != name ||
			report.Host != host || report.Session != "Team" || report.Status != "started" || report.Pane == "" {
			t.Fatalf("cross-host launch: %s (%v)", data, err)
		}
		return report.Pane
	}
	if id := cross("rex", "FromTmux"); id == pane.ID || live.seen(id).ID != id {
		t.Fatalf("missing second Rex pane %s", id)
	}
	defer stop("FromTmux")
	// Keep the session alive when its launched window closes.
	server.Run("rename-session", "-t", "=t", "Team")
	if id := cross("tmux", "FromRex"); strings.TrimSpace(server.Run("display-message", "-p", "-t", id, "#{session_name}:#{window_name}")) != "Team:FromRex" {
		t.Fatalf("wrong tmux pane %s", id)
	}
	stop("FromRex")
}

func TestLiveLaunchOpensAPaneThatCloses(t *testing.T) {
	r := startRex(t)
	l := r.panes()
	launch := func(session, command string) string {
		t.Helper()
		cmd := exec.Command("/bin/sh", "-c", launchScript, "tmt-launch", session, command)
		cmd.Dir = r.home
		cmd.Env = append(os.Environ(), "REX_SERVER="+serverURL(r.socket))
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("launch: %v: %s", err, stderr.String())
		}
		pane := strings.TrimSuffix(string(out), "\n")
		if _, ok := blockID(pane); !ok {
			t.Fatalf("launch printed %q", out)
		}
		return pane
	}
	note := filepath.Join(r.home, "it's here")
	one := launch("007", `pwd > "$HOME/it's here"; exec cat`)
	two := launch("007", "true")
	r.wait("the command's own file", func() bool { data, _ := os.ReadFile(note); return len(data) > 0 })
	want, err := filepath.EvalSymlinks(r.home)
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(note); strings.TrimSpace(string(data)) != want && strings.TrimSpace(string(data)) != r.home {
		t.Fatalf("the command ran in %q", data)
	}
	var sessions struct{ Sessions []struct{ Label string } }
	if err := json.Unmarshal(r.rex("do", "-e", `return rex.call("session.list", {})`, "--json"), &sessions); err != nil ||
		len(sessions.Sessions) != 1 || sessions.Sessions[0].Label != "007" {
		t.Fatalf("sessions %+v, %v", sessions, err)
	}
	r.wait("the shell that follows a command", func() bool { return !openedByTemplate(l.pid(two)) })
	if err := l.publish(one, firstBinding, ""); err != nil {
		t.Fatal(err)
	}
	if got := l.seen(one); !got.OpenedByTMT {
		t.Fatalf("a launched pane reads %+v", got)
	}
	if !l.clear(one, firstBinding) || !l.seen(one).OpenedByTMT {
		t.Fatal("clear forgot that tmt opened the pane")
	}
	shut := func(pane string, pid uint64) *failure {
		return l.Close(driverprotocol.Request[driverprotocol.CloseRequest]{DeadlineMs: 2000, StateDir: l.dir,
			Body: driverprotocol.CloseRequest{Socket: r.socket, PaneID: pane, PanePID: pid}})
	}
	pid := l.pid(one)
	if err := shut(one, pid+1); err == nil || err.Code != driverprotocol.ErrorNotFound {
		t.Fatalf("close of another process: %v", err)
	}
	if err := shut(one, pid); err != nil {
		t.Fatal(err)
	}
	if err := shut(two, l.pid(two)); err != nil {
		t.Fatalf("close of the session's last pane: %v", err)
	}
	got, refused := l.Snapshot(request(driverprotocol.SnapshotRequest{Socket: r.socket}))
	if refused != nil || len(got.Panes) != 0 {
		t.Fatalf("panes after close %+v, %v", got.Panes, refused)
	}
	if err := json.Unmarshal(r.rex("do", "-e", `return rex.call("session.list", {})`, "--json"), &sessions); err != nil || len(sessions.Sessions) != 1 {
		t.Fatalf("closing the last pane ended the session: %+v, %v", sessions, err)
	}
}

func TestLiveLayoutOutlivesARestart(t *testing.T) {
	r := startRex(t)
	r.rex("new", "work", "--shell=none", "--json", "--", "/bin/cat")
	for _, split := range [][2]string{{"right", "63"}, {"below", "40"}, {"right", "75"}} {
		r.rex("split", "-s", "work", "--split", split[0], "--ratio", split[1], "--shell=none", "--json", "--", "/bin/cat")
	}
	lone := r.pane("work", "/bin/cat")
	d := newDriver(process.Runner{}, "0.0.0-test")
	read := func() driverprotocol.LayoutResponse {
		t.Helper()
		got, err := d.Layout(request(driverprotocol.LayoutRequest{Socket: r.socket}))
		if err != nil {
			t.Fatal(err)
		}
		if err := got.Check(d.grammar); err != nil {
			t.Fatal(err)
		}
		return got
	}
	before := read()
	if len(before.Sessions) != 1 || len(before.Sessions[0].Windows) != 2 || before.Sessions[0].Name != "work" {
		t.Fatalf("layout %+v", before)
	}
	root := before.Sessions[0].Windows[0].Root
	inner := root.Second
	if root.Split != driverprotocol.LayoutColumns || root.Ratio != 0.37 || inner.Split != driverprotocol.LayoutRows || inner.Ratio != 0.6 ||
		inner.Second.Split != driverprotocol.LayoutColumns || inner.Second.Ratio != 0.25 || len(root.Panes()) != 4 {
		t.Fatalf("three nested splits became %+v", root)
	}
	if got := before.Sessions[0].Windows[1].Root.Pane; got != lone {
		t.Fatalf("the second window shows %q, want %q", got, lone)
	}

	r.stopServer(r.server)
	r.start()
	after := read()
	if after.ServerID == nil || *after.ServerID != *before.ServerID {
		t.Fatalf("the server ID changed over a restart: %v, %v", before.ServerID, after.ServerID)
	}
	want, _ := json.Marshal(before.Sessions)
	if got, _ := json.Marshal(after.Sessions); !bytes.Equal(got, want) {
		t.Fatalf("after the restart\n%s\nbefore it\n%s", got, want)
	}
}
