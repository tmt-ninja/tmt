package rex

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const (
	testBlock = "block:01a2a1ef-461f-717a-a529-6e3922a27d77"
	testPane  = "rex_01a2a1ef461f717aa5296e3922a27d77"
)

// scripted answers every Rex command with one result and keeps what was asked.
type scripted struct {
	ports.Process
	result ports.Bounded
	asked  []ports.ProcessSpec
}

func (s *scripted) Run(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	s.asked = append(s.asked, spec)
	return s.result, nil
}

func scriptedDriver(t *testing.T, result ports.Bounded) (*driver, *scripted) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "rex"), nil, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("HOME", t.TempDir())
	runner := &scripted{result: result}
	return newDriver(runner, "0.0.0-test"), runner
}

func ask[T any](body T) driverprotocol.Request[T] {
	return driverprotocol.Request[T]{DeadlineMs: 2000, Body: body}
}

func TestPaneIDsNameExactlyOneBlock(t *testing.T) {
	if id, ok := paneID(testBlock); !ok || id != testPane {
		t.Fatalf("pane ID %q, %v", id, ok)
	}
	if block, ok := blockID(testPane); !ok || block != testBlock {
		t.Fatalf("block ID %q, %v", block, ok)
	}
	for _, block := range []string{
		"", "01a2a1ef-461f-717a-a529-6e3922a27d77", "session:01a2a1ef-461f-717a-a529-6e3922a27d77",
		"block:01A2a1ef-461f-717a-a529-6e3922a27d77", "block:01a2a1ef4-61f-717a-a529-6e3922a27d77",
	} {
		if id, ok := paneID(block); ok {
			t.Errorf("block %q became pane %q", block, id)
		}
	}
}

func TestLocalSocketRefusesOtherMachines(t *testing.T) {
	if socket, ok := localSocket("unix:///Users/a/Library/Application%20Support/rex/server.sock"); !ok ||
		socket != "/Users/a/Library/Application Support/rex/server.sock" || serverURL(socket) != "unix:///Users/a/Library/Application%20Support/rex/server.sock" {
		t.Fatalf("local socket %q, %v", socket, ok)
	}
	for _, server := range []string{"", "ssh://host", "http://127.0.0.1:80", "unix://host/s.sock", "unix:relative", "unix:///a%0Ab"} {
		if socket, ok := localSocket(server); ok {
			t.Errorf("%q became local socket %q", server, socket)
		}
	}
}

func TestInputKeepsTextOutOfTheProcessListAndTheCallersLocators(t *testing.T) {
	d, runner := scriptedDriver(t, ports.Bounded{Stdout: []byte(`{"ok":{}}`)})
	t.Setenv("REX_BLOCK", testBlock)
	t.Setenv("REX_SERVER", "unix:///other.sock")
	if err := d.Input(ask(driverprotocol.InputRequest{Socket: "/tmp/r.sock", PaneID: testPane, Text: "secret words"})); err != nil {
		t.Fatal(err)
	}
	if len(runner.asked) != 1 {
		t.Fatalf("Rex ran %d times; input is never repeated", len(runner.asked))
	}
	spec := runner.asked[0]
	if strings.Contains(strings.Join(spec.Args, " "), "secret") {
		t.Fatal("the message text is a command argument")
	}
	if !slices.Contains(spec.Args, "--autostart=false") || !slices.Contains(spec.Args, "unix:///tmp/r.sock") {
		t.Fatalf("arguments %q", spec.Args)
	}
	if slices.ContainsFunc(spec.Env, func(entry string) bool { return strings.HasPrefix(entry, "REX_") }) {
		t.Fatalf("environment %q", spec.Env)
	}
	var sent scriptRequest
	if err := json.Unmarshal(spec.Stdin, &sent); err != nil || sent.Text != "secret words" || sent.Enter || sent.Block != testBlock {
		t.Fatalf("request %+v, %v", sent, err)
	}
}

func TestInputFailuresSeparateNotSentFromUncertain(t *testing.T) {
	for answer, want := range map[string]driverprotocol.ErrorCode{
		`{"err":"not_found"}`:                     driverprotocol.ErrorNotFound,
		`{"err":"uncertain","cause":"not_found"}`: driverprotocol.ErrorFailed,
		`{"err":"conflict"}`:                      driverprotocol.ErrorFailed,
		`{}`:                                      driverprotocol.ErrorFailed,
		`{"ok":{},"err":"not_found"}`:             driverprotocol.ErrorFailed,
	} {
		d, _ := scriptedDriver(t, ports.Bounded{Stdout: []byte(answer)})
		err := d.Input(ask(driverprotocol.InputRequest{Socket: "/tmp/r.sock", PaneID: testPane, Text: "x", Enter: true}))
		if err == nil || err.Code != want {
			t.Errorf("answer %s became %v, want %s", answer, err, want)
		}
	}
}

func TestSnapshotReadsEndedAndUnreadablePanes(t *testing.T) {
	const row = `{"id":"` + testBlock + `","process":%s}`
	snapshot := func(process string) (driverprotocol.SnapshotResponse, *failure) {
		d, _ := scriptedDriver(t, ports.Bounded{Stdout: []byte(`{"ok":{"status":{"instance_id":"i"},"blocks":[` +
			strings.Replace(row, "%s", process, 1) + `]}}`)})
		return d.Snapshot(ask(driverprotocol.SnapshotRequest{Socket: "/tmp/r.sock"}))
	}
	got, err := snapshot(`{"child":{"pid":7,"name":"login"},"foreground":{"pid":9,"name":"zsh","cwd":"/src"},"last_exit":null}`)
	if err != nil || len(got.Panes) != 1 || got.Panes[0].PanePID != 7 || got.Panes[0].Command != "zsh" ||
		got.Panes[0].Cwd == nil || *got.Panes[0].Cwd != "/src" {
		t.Fatalf("live pane %+v, %v", got.Panes, err)
	}
	if got, err := snapshot(`{"last_exit":{"exit_code":0}}`); err != nil || len(got.Panes) != 0 {
		t.Fatalf("ended pane %+v, %v", got.Panes, err)
	}
	// Omitting the pane would prove it lost, which nothing here shows.
	if got, err := snapshot(`{"last_exit":null}`); err == nil {
		t.Fatalf("a pane without process evidence answered %+v", got.Panes)
	}
}

func TestMissingServer(t *testing.T) {
	socket := "/tmp/r.sock"
	for _, message := range []string{
		"Error: no Rex server is running at /tmp/r.sock, and autostart is disabled\n",
		"Error: rex server is not running\nconnecting to Rex server\n",
	} {
		d, _ := scriptedDriver(t, ports.Bounded{ExitCode: 1, Stderr: []byte(message)})
		if got, err := d.Server(ask(driverprotocol.ServerRequest{Socket: &socket})); err != nil || got.Server != nil {
			t.Errorf("server %+v, %v", got.Server, err)
		}
		if _, err := d.Snapshot(ask(driverprotocol.SnapshotRequest{Socket: socket})); err == nil || err.Code != driverprotocol.ErrorUnavailable {
			t.Errorf("snapshot %v", err)
		}
	}
	d, _ := scriptedDriver(t, ports.Bounded{ExitCode: 1, Stderr: []byte("Error: permission denied\n")})
	if _, err := d.Server(ask(driverprotocol.ServerRequest{Socket: &socket})); err == nil {
		t.Error("an unknown failure read as no server")
	}
}

func TestLastLines(t *testing.T) {
	for _, test := range []struct {
		text  string
		count int
		want  string
	}{{"a\nb\nc", 2, "b\nc"}, {"a\nb\nc\n", 2, "b\nc\n"}, {"a\nb", 5, "a\nb"}, {"", 3, ""}, {"a\n\n\n", 2, "\n\n"}} {
		if got := lastLines(test.text, test.count); got != test.want {
			t.Errorf("last %d of %q = %q, want %q", test.count, test.text, got, test.want)
		}
	}
}

func TestHostStatusReadsRexWithoutStartingIt(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "only.sock")
	var rows []map[string]string
	for i := range 257 {
		rows = append(rows, map[string]string{"session_id": fmt.Sprintf("session:s%d", i), "label": "work"})
	}
	raw, _ := json.Marshal(map[string]any{"ok": map[string]any{"version": "1", "sessions": rows}})
	d, proc := scriptedDriver(t, ports.Bounded{Stdout: raw})
	request := ask(driverprotocol.HostStatusRequest{Socket: &socket})
	status, err := d.HostStatus(request)
	if err != nil || !status.Running || !status.Installed || status.Version == nil || *status.Version != "1" ||
		!status.Truncated || len(status.Sessions) != 256 || status.Sessions[0].ID != "s0" ||
		status.Keys != nil || status.Check(nil) != nil {
		t.Fatalf("unexpected status: %v, %d sessions", err, len(status.Sessions))
	}
	if len(proc.asked) != 1 || !slices.Contains(proc.asked[0].Args, "--autostart=false") ||
		!slices.Contains(proc.asked[0].Args, serverURL(socket)) || !strings.Contains(string(proc.asked[0].Stdin), `"op":"overview"`) {
		t.Fatalf("unexpected calls: %d", len(proc.asked))
	}
	for _, bad := range []ports.Bounded{{ExitCode: 1, Stderr: []byte("deadline")}, {Stdout: []byte(`{"ok":{}}`)}} {
		proc.result = bad
		if _, err := d.HostStatus(request); err == nil {
			t.Fatal("missing answer became a status")
		}
	}
	proc.result = ports.Bounded{ExitCode: 1, Stderr: []byte("Error: no Rex server is running at " + socket)}
	if status, err := d.HostStatus(request); err != nil || !status.Installed || status.Running {
		t.Fatalf("absent server: %+v, %v", status, err)
	}
}
