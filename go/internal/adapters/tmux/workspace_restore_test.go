package tmux

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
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
	first, err := restore.CreateSession(t.Context(), "restore-fixture", "owned", root, 80, 24, false, "unfinished 7/$1", "7/%1")
	if err != nil {
		t.Fatal(err)
	}
	if err := restore.PrepareWindow(t.Context(), first, "off", 80, 24); err != nil {
		t.Fatal(err)
	}
	if _, err := restore.SplitWindow(t.Context(), first, true, 40, root, false, "7/%3"); err != nil {
		t.Fatal(err)
	}
	if err := restore.MarkSession(t.Context(), first, "8/$0"); err != nil {
		t.Fatal(err)
	}
	marks := socket.Run("list-panes", "-t", first.Window, "-F", "#{"+workspacePaneOption+"}")
	if strings.TrimSpace(marks) != "7/%1\n7/%3" {
		t.Fatalf("panes are marked %q as they open", marks)
	}
	if len(process.traces) != 5 || process.traces[0][3] != "display-message" {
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
	if len(process.traces) != 6 || process.traces[5][3] != "if-shell" {
		t.Fatal("replaced server was not tested inside the queued command")
	}
	if marker := strings.TrimSpace(socket.Run("show-options", "-qv", "-t", "=replacement", workspaceRestoredOption)); marker != "" {
		t.Fatalf("replacement server acquired marker %q", marker)
	}
	if marker := strings.TrimSpace(socket.Run("show-options", "-qv", "-t", "=matching-id", workspaceRestoredOption)); marker != "" {
		t.Fatalf("replacement pane with the same ID acquired marker %q", marker)
	}
	if err := restore.MarkSession(t.Context(), first, "wrong"); !errors.Is(err, ErrWorkspaceRestoreChanged) ||
		len(process.traces) != 6 {
		t.Fatalf("already replaced server reached a write: %v", err)
	}
}

// Native release_window_size (tmux/workspace_restore.rs:983-998) unsets the
// window's own `window-size` with one command asked at the created pane and
// fenced on the server alone (`&[]`; guarded :411-444; tests.rs:610-619
// release_command), scoped to the one window this restore created. Decided
// (Ben, 2026-12-07, Colab question): per native, so Go sends exactly those
// words. A release of an override that is already gone unsets again and
// changes nothing; the global option is never touched.
func TestWorkspaceRestoreReleasesOnlyTheWindowsOwnManualSize(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("SHELL", "/bin/sh")
	socket := tmuxtest.Start(t)
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	process := &traceWorkspaceRestore{path: path}
	restore, err := Client{Path: path, Process: process}.BeginWorkspaceRestore(t.Context(), socket.Socket)
	if err != nil {
		t.Fatal(err)
	}
	first, err := restore.CreateSession(t.Context(), "release-fixture", "owned", root, 80, 24, false, "unfinished 7/$1", "7/%1")
	if err != nil {
		t.Fatal(err)
	}
	size := func() string {
		return strings.TrimSpace(socket.Run("show-options", "-wqv", "-t", first.Window, "window-size"))
	}
	global := strings.TrimSpace(socket.Run("show-options", "-gwqv", "window-size"))
	if err := restore.PrepareWindow(t.Context(), first, "off", 80, 24); err != nil {
		t.Fatal(err)
	}
	if got := size(); got != "manual" {
		t.Fatalf("held window-size = %q, want manual", got)
	}
	if err := restore.ReleaseWindowSize(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	want := []string{"if-shell", "-F", "-t", first.Pane,
		andFormats(formatEqual("pid", strconv.Itoa(restore.server.PID)), formatEqual("start_time", restore.nativeTime)),
		restoreCommand([]string{"set-option", "-wu", "-t", first.Window, "window-size"}), "display-message -p " + restoreRefused}
	release := process.traces[len(process.traces)-1]
	if len(release) < len(want) || !slices.Equal(release[len(release)-len(want):], want) {
		t.Fatalf("release command = %q, want it to end %q", release, want)
	}
	if got := size(); got != "" {
		t.Fatalf("released window-size = %q, want the window to follow its clients again", got)
	}
	if got := strings.TrimSpace(socket.Run("show-options", "-gwqv", "window-size")); got != global {
		t.Fatalf("global window-size changed from %q to %q", global, got)
	}
	writes := len(process.traces)
	if err := restore.ReleaseWindowSize(t.Context(), first); err != nil || len(process.traces) != writes+1 {
		t.Fatalf("release of an override that is gone: %v after %d writes", err, len(process.traces)-writes)
	}
	if got := size(); got != "" {
		t.Fatalf("second release left window-size = %q", got)
	}
	if got := strings.TrimSpace(socket.Run("show-options", "-gwqv", "window-size")); got != global {
		t.Fatalf("global window-size changed from %q to %q", global, got)
	}
}

// Native tmux/workspace_restore/tests.rs
// commandless_user_window_guard_has_one_literal_final_cwd_word (:512): every
// word of a guarded command, saved names and directories included, reaches
// tmux as one double-quoted word of octal bytes, so a quote, `$`, `;`, `#` or
// newline in saved data is never syntax. The expected text is native's own.
func TestWorkspaceRestoreCommandQuotesEverySavedWordAsLiteralBytes(t *testing.T) {
	got := restoreCommand([]string{"new-window", "-d", "-t", "$2:0", "-n", "literal;$name", "-c", "/tmp/'$cwd\n;"})
	want := `"\156\145\167\055\167\151\156\144\157\167" "\055\144" "\055\164" "\044\062\072\060" "\055\156" "\154\151\164\145\162\141\154\073\044\156\141\155\145" "\055\143" "\057\164\155\160\057\047\044\143\167\144\012\073"`
	if got != want {
		t.Fatalf("command = %s, want %s", got, want)
	}
	// tests.rs:4 nested_command_quotes_literal_bytes_without_expanding_saved_data.
	encoded := restoreCommand([]string{"'\"$HOME;#(touch /tmp/no)\n\\日本"})
	for _, syntax := range []string{"$HOME", "#(", "\n", ";", "'"} {
		if strings.Contains(encoded, syntax) {
			t.Fatalf("encoded word %s still carries %q", encoded, syntax)
		}
	}
	if got := restoreFormatLiteral("#(test)#{pid}"); got != "##(test)##{pid}" {
		t.Fatalf("format literal = %q", got)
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
	target, err := restore.CreateSession(t.Context(), "bootstrapped", "seed", root, 80, 24, false, "unfinished 7/$1", "7/%1")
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

func TestWorkspaceRestoreStartsAServerOnlyInADirectoryOfThisUser(t *testing.T) {
	root := t.TempDir()
	closed, open := filepath.Join(root, "closed"), filepath.Join(root, "open")
	for path, mode := range map[string]os.FileMode{closed: 0o700, open: 0o707} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	link, file := filepath.Join(root, "link"), filepath.Join(root, "file")
	if err := os.Symlink(closed, link); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct{ path, want string }{
		{filepath.Join(root, "missing"), ""}, {closed, ""},
		{open, "open is open to other users"}, {link, "link is not a real directory"}, {file, "file is not a real directory"},
	} {
		err := privateServerDirectory(row.path)
		if (err == nil) != (row.want == "") || err != nil && !strings.Contains(err.Error(), row.want) {
			t.Errorf("%s: %v, want %q", row.path, err, row.want)
		}
	}
	if info, err := os.Lstat(filepath.Join(root, "missing")); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("made directory = %v, %v", info, err)
	}
	// Only root can give a directory away; the root directory has another owner.
	if os.Geteuid() != 0 {
		if err := privateServerDirectory("/"); err == nil || !strings.Contains(err.Error(), "/ belongs to another user") {
			t.Errorf("another user's directory: %v", err)
		}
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
	target, err := restore.CreateSession(t.Context(), "selection-fixture", "owned", root, 80, 24, false, "unfinished 7/$1", "7/%1")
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

// Native tmux/workspace_restore/tests.rs:65
// revival_never_starts_an_unowned_or_replaced_pane_process, for the replaced
// shell on a private server.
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
	pane, err := restore.CreateSession(t.Context(), "fence-fixture", "owned", dir, 80, 24, true, "unfinished 7/$1", "7/%1")
	if err != nil {
		t.Fatal(err)
	}
	server.Run("respawn-pane", "-k", "-t", pane.Pane, "/bin/sh", "-i")
	replaced := strings.TrimSpace(server.Run("display-message", "-p", "-t", pane.Pane, "#{pane_pid}"))
	if replaced == strconv.Itoa(pane.process.PID) {
		t.Fatal("fixture did not replace the shell")
	}
	if _, err := restore.StartRevival(t.Context(), pane, "fixture/%1", dir, []string{"/bin/echo", "never launched"}); !errors.Is(err, ErrWorkspaceRestoreChanged) {
		t.Fatalf("replaced shell accepted: %v", err)
	}
	if got := strings.TrimSpace(server.Run("display-message", "-p", "-t", pane.Pane, "#{pane_pid}")); got != replaced {
		t.Fatalf("restore replaced an unrelated shell: %s changed to %s", replaced, got)
	}
}

// Native tmux/workspace_restore/tests.rs:92
// only_selected_created_panes_keep_revival_shell_ownership, as a Go row on a
// private server (native scripts tmux). Native keeps the created shell as
// owned only for the panes named as revival targets. Go has no per-pane owned
// shell: a revival target is created as an idle `/bin/sh -i`, and StartRevival
// is fenced on that start command, so the same fact reads: of two panes this
// restore created, the revival starts in the one created as a target and is
// refused in the other, whose process is unchanged.
func TestWorkspaceRevivalStartsOnlyInThePaneCreatedAsARevivalTarget(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("SHELL", "/bin/sh")
	server := tmuxtest.Start(t)
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	trace := &traceWorkspaceRestore{path: path}
	restore, err := Client{Path: path, Process: trace}.BeginWorkspaceRestore(t.Context(), server.Socket)
	if err != nil {
		t.Fatal(err)
	}
	first, err := restore.CreateSession(t.Context(), "revival-fixture", "owned", root, 80, 24, false, "unfinished 7/$1", "7/%1")
	if err != nil {
		t.Fatal(err)
	}
	selected, err := restore.SplitWindow(t.Context(), first, true, 40, root, true, "7/%3")
	if err != nil {
		t.Fatal(err)
	}
	other, err := restore.SplitWindow(t.Context(), first, false, 10, root, false, "7/%3")
	if err != nil {
		t.Fatal(err)
	}
	pane := func(target RestoredTarget, format string) string {
		return strings.TrimSpace(server.Run("display-message", "-p", "-t", target.Pane, format))
	}
	// Both shells are their terminal's foreground before either attempt, so
	// the refusal below is the start-command fence and not an early shell.
	for _, target := range []RestoredTarget{selected, other} {
		tty := pane(target, "#{pane_tty}")
		for deadline := time.Now().Add(5 * time.Second); !sys.TerminalForeground(tty, target.process.PID); {
			if time.Now().After(deadline) {
				t.Fatalf("created shell %d never became the foreground of %s", target.process.PID, tty)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	started, refused := filepath.Join(root, "started"), filepath.Join(root, "refused")
	otherPID := pane(other, "#{pane_pid}")
	if otherPID != strconv.Itoa(other.process.PID) {
		t.Fatalf("pane %s runs %s, created as %d", other.Pane, otherPID, other.process.PID)
	}
	if _, err := restore.StartRevival(t.Context(), other, "fixture/%1", root, []string{"/usr/bin/touch", refused}); !errors.Is(err, ErrWorkspaceRestoreChanged) {
		t.Fatalf("revival in a pane that is not a revival target: %v", err)
	}
	asked := strings.Join(trace.traces[len(trace.traces)-1], " ")
	if !strings.Contains(asked, formatEqual("pane_start_command", "/bin/sh -i")) || !strings.Contains(asked, restoreCommand([]string{"respawn-pane"})) {
		t.Fatalf("the refusal was not the start-command fence: %s", asked)
	}
	if _, err := restore.StartRevival(t.Context(), selected, "fixture/%1", root, []string{"/usr/bin/touch", started}); err != nil {
		t.Fatalf("revival in the pane created as a revival target: %v", err)
	}
	for deadline := time.Now().Add(5 * time.Second); ; {
		if _, err := os.Stat(started); err == nil {
			break
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatalf("the revival never ran in %s: %s", selected.Pane, server.Run("capture-pane", "-p", "-t", selected.Pane))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := pane(selected, "#{pane_pid}"); got == strconv.Itoa(selected.process.PID) {
		t.Fatalf("the revival target still runs its created shell %s", got)
	}
	if _, err := os.Stat(refused); !os.IsNotExist(err) {
		t.Fatalf("the refused revival ran: %v", err)
	}
	if got := pane(other, "#{pane_pid}"); got != otherPID {
		t.Fatalf("the pane that is not a revival target changed from %s to %s", otherPID, got)
	}
}

// Native tmux/workspace_restore/tests.rs:47
// revival_shell_command_preserves_posix_arguments_and_executes_return_command:
// the words StartRevival hands the pane's shell are run by a real /bin/sh and
// reach the program byte for byte, then the return command runs. The
// composition is StartRevival's own (words, `; exec`, the shell word).
func TestWorkspaceRevivalShellWordsReachTheProgramAsLiteralBytes(t *testing.T) {
	const literal = "'\"$()#{pid};\n\\literal"
	words := make([]string, 0, 3)
	for _, arg := range []string{"printf", "%s", literal} {
		words = append(words, restoreShellWord(arg))
	}
	command := strings.Join(words, " ") + "; exec " + restoreShellWord("/bin/echo")
	ran, err := process.Runner{}.Run(t.Context(), ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", command},
		Env: []string{"PATH=/usr/bin:/bin"}, Timeout: 5 * time.Second, MaxOut: 4096})
	if err != nil || ran.ExitCode != 0 || string(ran.Stdout) != literal+"\n" || len(ran.Stderr) != 0 {
		t.Fatalf("shell ran %q: %v, exit %d, stdout %q, stderr %q", command, err, ran.ExitCode, ran.Stdout, ran.Stderr)
	}
	if got := restoreShellWord("/path/to/user's shell"); got != `'/path/to/user'\''s shell'` {
		t.Fatalf("quoted shell path = %s", got)
	}
}

// sessionListProcess is a scripted ports.Process for one answer: it runs every
// tmux call for real and rewrites only the stdout of `list-panes -a`.
type sessionListProcess struct {
	process.Runner
	path    string
	rewrite func(real string) string
}

func (p sessionListProcess) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	result, err := p.Runner.Run(ctx, spec)
	if err == nil && spec.Path == p.path && slices.Contains(spec.Args, "list-panes") && slices.Contains(spec.Args, "-a") {
		result.Stdout = []byte(p.rewrite(string(result.Stdout)))
	}
	return result, err
}

// Native tmux/workspace_restore/tests.rs:822
// a_shapeless_session_list_is_refused_with_its_cause: when tmux's session
// list cannot be read, the restore stops and says so in native's sentence
// (unexpected("the session list"), tmux/workspace_restore.rs:771-773,
// :1218-1221), not that the server or target changed.
//
// Divergence for the final gap review (Ben decides): one malformed row among
// valid ones. Native skips a row without its fields and refuses only when
// every row is shapeless (:744-752, :771), because a session name with a line
// break reaches it as fragments; Go refuses at the first such row, with the
// same sentence. Go does not need the skip: its field encoding escapes a line
// break into the row (evidence.go fields), so that name is one valid row,
// which the third case shows on the decoded answer. (tmux 3.3 and later no
// longer keep a raw line break in a session name, so the case rewrites the
// answer instead of naming a real session that way.)
func TestWorkspaceRestoreSessionListThatCannotBeReadIsRefusedWithItsCause(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("SHELL", "/bin/sh")
	server := tmuxtest.Start(t)
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	const unexpected = "tmux answered with something unexpected about the session list, so the restore stopped. " +
		"A different tmux version may be running; restore again, and report it if it repeats"
	sessions := func() string {
		return server.Run("list-sessions", "-F", "#{session_id} #{session_name} #{session_windows}")
	}
	before := sessions()
	for _, test := range []struct {
		name    string
		rewrite func(string) string
		refused bool
	}{
		{"every row shapeless", func(string) string { return "not\x1ffields\n" }, true},
		{"one malformed row among valid ones", func(real string) string { return real + "not\tfields\n" }, true},
		{"a session name with a line break", func(real string) string {
			first, rest, _ := strings.Cut(real, "\n")
			fields := strings.Split(first, "\t")
			if len(fields) != 12 {
				t.Fatalf("real session list row = %q", first)
			}
			// The escaped form tmux's own substitution in fields() produces.
			fields[3] = "line\\nbreak"
			return strings.Join(fields, "\t") + "\n" + rest
		}, false},
	} {
		client := Client{Path: path, Process: sessionListProcess{path: path, rewrite: test.rewrite}}
		restore, err := client.BeginWorkspaceRestore(t.Context(), server.Socket)
		if err != nil {
			t.Fatalf("%s: %v", test.name, err)
		}
		found, err := restore.RestoreSessions(t.Context())
		if test.refused {
			if err == nil || err.Error() != unexpected {
				t.Fatalf("%s: refusal = %v, want %q", test.name, err, unexpected)
			}
		} else if err != nil || len(found) == 0 || found[0].Name != "line\nbreak" {
			t.Fatalf("%s: sessions = %+v, %v", test.name, found, err)
		}
		if after := sessions(); after != before {
			t.Fatalf("%s: reading the session list changed the server from %q to %q", test.name, before, after)
		}
	}
}

// Native tmux/workspace_restore/tests.rs:379
// directory_readback_refuses_silent_tmux_fallback_and_preserves_literal_newlines,
// its newline half on a private server: a pane started in a directory whose
// name holds a line break and a `;` reads back as that exact directory. (The
// fallback refusal is TestSettleDirectoryRereadsAnyMismatchUntilTheSettleBound
// and the e2e settle pair.)
func TestWorkspaceRestorePaneDirectoryKeepsALiteralNewline(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("SHELL", "/bin/sh")
	dir := root + "/recorded\nnewline;"
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	socket := tmuxtest.Start(t)
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	restore, err := Client{Path: path, Process: process.Runner{}}.BeginWorkspaceRestore(t.Context(), socket.Socket)
	if err != nil {
		t.Fatal(err)
	}
	first, err := restore.CreateSession(t.Context(), "newline-fixture", "owned", dir, 80, 24, false, "unfinished 7/$1", "7/%1")
	if err != nil {
		t.Fatal(err)
	}
	// tmux returns before the pane's chdir (#7162): read again until the pane
	// reports the directory or a bounded wait ends.
	resolved, _ := filepath.EvalSymlinks(dir)
	var got string
	for limit := time.Now().Add(5 * time.Second); ; {
		got, err = restore.PaneDirectory(t.Context(), first)
		if err != nil {
			t.Fatal(err)
		}
		if got == dir || got == resolved || time.Now().After(limit) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got != dir && got != resolved {
		t.Fatalf("pane directory = %q, want %q", got, dir)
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
	first, err := restore.CreateSession(t.Context(), "restore-fixture", "owned", dir, 80, 24, false, "unfinished 7/$1", "7/%1")
	if err != nil {
		t.Fatal(err)
	}
	// tmux returns before the pane's chdir (#7162): read again, as native
	// settle_cwd does, until the pane reports dir or a bounded wait ends.
	resolved, _ := filepath.EvalSymlinks(dir)
	var got string
	for limit := time.Now().Add(5 * time.Second); ; {
		got, err = restore.PaneDirectory(t.Context(), first)
		if err != nil {
			t.Fatal(err)
		}
		if got == dir || got == resolved || time.Now().After(limit) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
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
