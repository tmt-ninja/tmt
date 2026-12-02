package tmux

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

type traceWorkspaceRestore struct {
	process.Runner
	path   string
	traces [][]string
	before func()
}

func (r *traceWorkspaceRestore) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	if spec.Path == r.path {
		r.traces = append(r.traces, append([]string(nil), spec.Args...))
		if r.before != nil {
			before := r.before
			r.before = nil
			before()
		}
	}
	return r.Runner.Run(ctx, spec)
}

func TestWorkspaceRestoreEveryWriteCarriesSameQueueServerFence(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("SHELL", "/bin/sh")
	socket := tmuxtest.Start(t)
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	process := &traceWorkspaceRestore{path: path}
	client := Client{Path: path, Process: process}
	restore, err := client.BeginWorkspaceRestore(t.Context(), socket.Socket)
	if err != nil {
		t.Fatal(err)
	}
	first, err := restore.CreateSession(t.Context(), "restore-fixture", "owned", root, 80, 24, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := restore.SetWindowSize(t.Context(), first, 80, 24); err != nil {
		t.Fatal(err)
	}
	if err := restore.SetBorderStatus(t.Context(), first, "off"); err != nil {
		t.Fatal(err)
	}
	if _, err := restore.SplitWindow(t.Context(), first, true, 40, root, false); err != nil {
		t.Fatal(err)
	}
	if err := restore.MarkSession(t.Context(), first, "8/$0"); err != nil {
		t.Fatal(err)
	}
	if len(process.traces) != 7 || process.traces[0][3] != "display-message" {
		t.Fatalf("unexpected restore trace: %q", process.traces)
	}
	pid, stamp := formatEqual("pid", strconv.Itoa(restore.server.PID)), formatEqual("start_time", restore.nativeTime)
	for _, args := range process.traces[1:] {
		if args[1] != "-S" || args[2] != socket.Socket || args[3] != "if-shell" || args[4] != "-F" ||
			!strings.Contains(strings.Join(args[5:], " "), pid) || !strings.Contains(strings.Join(args[5:], " "), stamp) {
			t.Fatalf("restore write escaped same-command host fence: %q", args)
		}
	}
	// Replace the listener after native observation but before the queued
	// write. The replacement deliberately has a pane with the same native ID.
	process.before = func() {
		socket.Run("kill-server")
		if err := os.Remove(socket.Socket); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		socket.Run("-f", "/dev/null", "new-session", "-d", "-s", "replacement")
		socket.Run("new-session", "-d", "-s", "matching-id")
	}
	if err := restore.MarkSession(t.Context(), first, "wrong"); !errors.Is(err, ErrWorkspaceRestoreChanged) {
		t.Fatalf("old restore could target replacement: %v", err)
	}
	if len(process.traces) != 8 || process.traces[7][3] != "if-shell" {
		t.Fatal("replaced server was not tested inside the queued command")
	}
	if marker := strings.TrimSpace(socket.Run("show-options", "-qv", "-t", "=replacement", workspaceRestoredOption)); marker != "" {
		t.Fatalf("replacement server acquired marker %q", marker)
	}
	if marker := strings.TrimSpace(socket.Run("show-options", "-qv", "-t", "=matching-id", workspaceRestoredOption)); marker != "" {
		t.Fatalf("replacement pane with the same ID acquired marker %q", marker)
	}
	if err := restore.MarkSession(t.Context(), first, "wrong"); !errors.Is(err, ErrWorkspaceRestoreChanged) ||
		len(process.traces) != 8 {
		t.Fatalf("already replaced server reached a write: %v", err)
	}
}

func TestWorkspaceRestoreBootstrapsOnlyAbsentPrivateSocket(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("SHELL", "/bin/sh")
	server := tmuxtest.Start(t)
	server.Run("kill-server")
	if err := os.Remove(server.Socket); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	process := &traceWorkspaceRestore{path: path}
	client := Client{Path: path, Process: process}
	restore, err := client.BeginWorkspaceRestore(t.Context(), server.Socket)
	if err != nil {
		t.Fatal(err)
	}
	target, err := restore.CreateSession(t.Context(), "bootstrapped", "seed", root, 80, 24, false)
	if err != nil || target.Pane == "" {
		t.Fatalf("bootstrap = %+v, %v", target, err)
	}
	if len(process.traces) != 2 || process.traces[0][3] != "new-session" || process.traces[1][3] != "if-shell" {
		t.Fatalf("bootstrap admitted wrong writes: %q", process.traces)
	}
	if value := strings.TrimSpace(server.Run("show-options", "-sqv", ServerIDOption)); !serverID(value) {
		t.Fatalf("new server has no canonical marker: %q", value)
	}
}

func TestWorkspaceRestoreRefusesAReplacementWindowAtTheSavedIndex(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("SHELL", "/bin/sh")
	server := tmuxtest.Start(t)
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	client := Client{Path: path, Process: process.Runner{}}
	restore, err := client.BeginWorkspaceRestore(t.Context(), server.Socket)
	if err != nil {
		t.Fatal(err)
	}
	target, err := restore.CreateSession(t.Context(), "selection-fixture", "owned", root, 80, 24, false)
	if err != nil {
		t.Fatal(err)
	}
	originalIndex := target.Session + ":" + strconv.FormatUint(target.Index, 10)
	server.Run("move-window", "-s", target.Window, "-t", target.Session+":"+strconv.FormatUint(target.Index+2, 10))
	server.Run("new-window", "-d", "-t", originalIndex, "-n", "replacement")
	if err := restore.SelectWindow(t.Context(), target, target, target.Index); !errors.Is(err, ErrWorkspaceRestoreChanged) {
		t.Fatalf("selected replaced window index: %v", err)
	}
	if got := strings.TrimSpace(server.Run("display-message", "-p", "-t", target.Session+":", "#{window_id}")); got != target.Window {
		t.Fatalf("replacement window was selected in place of exact owned %s: %s", target.Window, got)
	}
}

func TestWorkspaceRevivalRefusesReplacedBootstrap(t *testing.T) {
	dir := t.TempDir()
	server := tmuxtest.Start(t)
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	client := Client{Path: path, Process: process.Runner{}}
	restore, err := client.BeginWorkspaceRestore(t.Context(), server.Socket)
	if err != nil {
		t.Fatal(err)
	}
	pane, err := restore.CreateSession(t.Context(), "fence-fixture", "owned", dir, 80, 24, true)
	if err != nil {
		t.Fatal(err)
	}
	server.Run("respawn-pane", "-k", "-t", pane.Pane, "/bin/sh", "-i")
	replaced := strings.TrimSpace(server.Run("display-message", "-p", "-t", pane.Pane, "#{pane_pid}"))
	if replaced == strconv.Itoa(pane.process.PID) {
		t.Fatal("fixture did not replace the shell")
	}
	if err := restore.StartRevival(t.Context(), pane, dir, []string{"/bin/echo", "never launched"}); !errors.Is(err, ErrWorkspaceRestoreChanged) {
		t.Fatalf("replaced shell accepted: %v", err)
	}
	if got := strings.TrimSpace(server.Run("display-message", "-p", "-t", pane.Pane, "#{pane_pid}")); got != replaced {
		t.Fatalf("restore replaced an unrelated shell: %s changed to %s", replaced, got)
	}
}

// Native verify_cwd reads the raw #{pane_current_path} and strips one trailing
// newline. A newline-free path with a space and a tab round-trips unchanged.
func TestWorkspaceRestorePaneDirectoryReadsTheRawPath(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("SHELL", "/bin/sh")
	dir := root + "/saved dir\twith tab"
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	socket := tmuxtest.Start(t)
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	trace := &traceWorkspaceRestore{path: path}
	restore, err := Client{Path: path, Process: trace}.BeginWorkspaceRestore(t.Context(), socket.Socket)
	if err != nil {
		t.Fatal(err)
	}
	first, err := restore.CreateSession(t.Context(), "restore-fixture", "owned", dir, 80, 24, false)
	if err != nil {
		t.Fatal(err)
	}
	// tmux returns before the pane's chdir (#7162): while the read still
	// reports the server's own cwd, read again within a bounded wait.
	serverCwd, ok := restore.ServerDirectory(t.Context())
	if !ok {
		t.Fatal("server cwd unavailable")
	}
	var got string
	for limit := time.Now().Add(5 * time.Second); ; {
		got, err = restore.PaneDirectory(t.Context(), first)
		if err != nil {
			t.Fatal(err)
		}
		if got != serverCwd || time.Now().After(limit) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	resolved, _ := filepath.EvalSymlinks(dir)
	if got != dir && got != resolved {
		t.Fatalf("pane directory = %q, want %q", got, dir)
	}
	octal := func(value string) string {
		var out strings.Builder
		for _, b := range []byte(value) {
			fmt.Fprintf(&out, "\\%03o", b)
		}
		return `"` + out.String() + `"`
	}
	last := trace.traces[len(trace.traces)-1]
	// The guarded command's last word is the whole format, octal-escaped.
	if !strings.HasSuffix(last[len(last)-2], " "+octal("#{pane_current_path}")) {
		t.Fatalf("cwd read is not the raw native format: %q", last)
	}
}
