package tmux

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

var ErrWorkspaceRestoreChanged = errors.New("The tmux server or restore target changed while the workspace was being restored.")

// restoreStateChanged is native state_changed
// (tmux/workspace_restore.rs:1212-1217): tmux itself refused a fenced command,
// so the error names what no longer matched, the command's target or the
// server. It is still ErrWorkspaceRestoreChanged to errors.Is.
type restoreStateChanged struct{ target string }

func (e restoreStateChanged) Error() string {
	target := e.target
	if target == "" {
		target = "the server"
	}
	return "tmux no longer matched " + target + " while restoring, so the restore stopped before touching it. " +
		"Something else changed that session, window or pane; leave it alone and restore again"
}

func (restoreStateChanged) Is(target error) bool { return target == ErrWorkspaceRestoreChanged }

// restoreRefusal is one of native's own sentences for a check this adapter
// makes itself (tmux/workspace_restore.rs:1202-1228). Each is still
// ErrWorkspaceRestoreChanged to errors.Is; the general sentence stays for the
// checks native does not make.
type restoreRefusal struct{ text string }

func (e restoreRefusal) Error() string      { return e.text }
func (restoreRefusal) Is(target error) bool { return target == ErrWorkspaceRestoreChanged }

var (
	// native server_changed (:1202-1206)
	errRestoreServerChanged error = restoreRefusal{"The tmux server restarted or exited while the workspace was being restored, " +
		"so the restore stopped. Run the restore again once the server is up"}
	// native timed_out (:1207-1211)
	errRestoreTimedOut error = restoreRefusal{"The restore ran past its time limit and stopped part way. " +
		"Run the restore again; it finishes only what is missing"}
	// native pane_changed (:1223-1227)
	errRestorePaneChanged error = restoreRefusal{"The restored pane changed or its shell is no longer idle, " +
		"so no agent was started in it. Start the agent there yourself, or restore again"}
	// native workspace_start_pane (:140-144)
	errRestoreAgentCommand error = restoreRefusal{"The agent command to start is empty or holds a NUL byte, " +
		"so no agent was started in the restored pane"}
)

// restoreGoneOrLate is native gone_or_late (:389-395): a process that cannot
// be observed live says the restore ran out of time once its deadline has
// passed, and that the server changed otherwise.
func restoreGoneOrLate(ctx context.Context) error {
	// Only a passed deadline is the time limit; a context cancelled for
	// another reason is not (native has no cancellation here).
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return errRestoreTimedOut
	}
	return errRestoreServerChanged
}

// restoreUnexpected is native unexpected(what) (:1218-1222).
func restoreUnexpected(what string) error {
	return restoreRefusal{"tmux answered with something unexpected about " + what + ", so the restore stopped. " +
		"A different tmux version may be running; restore again, and report it if it repeats"}
}

// ErrWorkspaceSessionListUnexpected is native unexpected("the session list")
// (tmux/workspace_restore.rs:1218-1221): tmux's own answer could not be read,
// which is not a change of server or target.
var ErrWorkspaceSessionListUnexpected = errors.New("tmux answered with something unexpected about the session list, so the restore stopped. " +
	"A different tmux version may be running; restore again, and report it if it repeats")

const workspaceRestoredOption = flavor.OptionNamespace + "workspace-restored"

// workspacePaneOption names the saved pane a started pane stands for, so a
// later restore can find it.
const workspacePaneOption = flavor.OptionNamespace + "workspace-pane"
const restoreRefused = "__TMT_GO_RESTORE_REFUSED__"

var restoreCreatedFormat = fields("socket_path", "pid", "start_time", "session_id", "window_id", "pane_id", "pane_pid", "window_index")

// RestoredTarget pairs identifiers returned by a confirmed creation with the
// exact shell process supporting its ownership.
type RestoredTarget struct {
	Session, Window, Pane string
	Index                 uint64
	process               runtime.Incarnation
	fresh, bootstrap      bool
	// idle is a shell an earlier restore left, instead of one this one opened.
	idle bool
	// command is the start command the pane's process runs until it ends.
	command string
}

func (t RestoredTarget) same(other RestoredTarget) bool {
	return t.Session == other.Session && t.Window == other.Window && t.Pane == other.Pane && t.Index == other.Index &&
		t.process.Same(other.process) && t.fresh == other.fresh && t.bootstrap == other.bootstrap && t.idle == other.idle
}

type WorkspaceRestoreHost struct {
	client     Client
	socket     string
	observer   runtime.Observer
	server     runtime.Incarnation
	nativeTime string
	owned      map[string]RestoredTarget
	merged     map[string]bool
	marked     map[string]RestoredTarget
	// stale admits a dead socket inode for the first new-session only.
	stale bool
}

// BeginWorkspaceRestore observes only the explicit socket. A missing path
// grants permission only for the first new-session bootstrap.
func (c Client) BeginWorkspaceRestore(ctx context.Context, socket string) (*WorkspaceRestoreHost, error) {
	if !validSocket(socket) {
		return nil, errors.New("tmux workspace restore needs an explicit socket")
	}
	host := &WorkspaceRestoreHost{client: c, socket: socket, observer: runtime.Observer{Process: c.Process},
		owned: make(map[string]RestoredTarget), merged: make(map[string]bool), marked: make(map[string]RestoredTarget)}
	if _, err := os.Lstat(socket); errors.Is(err, os.ErrNotExist) {
		return host, nil
	} else if err != nil {
		return nil, err
	}
	// Native workspace_restore_layout (tmux/workspace_restore.rs:208-239) asks
	// tmux whatever the path is. A regular file is still refused and left
	// untouched: tmux fails to connect, which reports the ordinary tmux exit,
	// and staleRestoreSocket takes only a socket inode as stale.
	raw, err := c.run(ctx, socket, 1024, nil, "display-message", "-p", fields("socket_path", "pid", "start_time"))
	if err != nil {
		var exit *commandExit
		if !errors.As(err, &exit) {
			return nil, err
		}
		permission := socketPermissionDenied(exit.diagnostic)
		if !permission && staleRestoreSocket(ctx, socket) {
			host.stale = true
			return host, nil
		}
		return nil, &workspaceSocketExit{cause: exit, permission: permission}
	}
	// Native observe_server (:354-370).
	row, ok := decodeRow(strings.TrimSuffix(raw, "\n"), 3)
	if !ok {
		return nil, errRestoreServerChanged
	}
	if err := host.pinServer(ctx, row); err != nil {
		return nil, err
	}
	return host, nil
}

// Process is the live server's process; it is zero when none runs yet.
func (h *WorkspaceRestoreHost) Process() core.ProcessIncarnation {
	return core.ProcessIncarnation{PID: uint64(h.server.PID), StartIdentity: h.server.Start}
}

// Lost reports that no later session can be restored either: the server is
// gone or changed, or the time is up.
func (h *WorkspaceRestoreHost) Lost(ctx context.Context) bool {
	if ctx.Err() != nil || h.server.PID == 0 {
		return true
	}
	live, err := h.liveProcess(ctx, h.server.PID)
	return err != nil || !live.Same(h.server)
}

func (h *WorkspaceRestoreHost) pinServer(ctx context.Context, row []string) error {
	// Native's order (observe_server :361-369, created :457-461): the
	// socket, the pid as a number, the live process, the start time as a
	// number, then the fence.
	if row[0] != h.socket {
		return errRestoreServerChanged
	}
	pid, err := strconv.ParseUint(row[1], 10, 31)
	if err != nil || !decimal(row[1]) {
		return restoreUnexpected("a number")
	}
	observed, err := h.observer.Observe(ctx, int(pid))
	if pid == 0 || err != nil || observed.State != runtime.Alive || !observed.Incarnation.Valid() {
		return restoreGoneOrLate(ctx)
	}
	stamp, err := strconv.ParseUint(row[2], 10, 64)
	if err != nil || !decimal(row[2]) {
		return restoreUnexpected("a number")
	}
	// Go-only: native takes a zero start time.
	if stamp == 0 {
		return ErrWorkspaceRestoreChanged
	}
	if h.server.PID != 0 && (!h.server.Same(observed.Incarnation) || h.nativeTime != row[2]) {
		return errRestoreServerChanged
	}
	h.server, h.nativeTime = observed.Incarnation, row[2]
	return nil
}

func (h *WorkspaceRestoreHost) guarded(ctx context.Context, target *RestoredTarget, extra []string, args ...string) (string, error) {
	return h.guardAt(ctx, target, "", extra, args...)
}

func (h *WorkspaceRestoreHost) guardAt(ctx context.Context, target *RestoredTarget, at string, extra []string, args ...string) (string, error) {
	// Native guarded (:417-420).
	if h.server.PID == 0 {
		return "", errRestoreServerChanged
	}
	current, err := h.observer.Observe(ctx, h.server.PID)
	if err != nil || current.State != runtime.Alive || !current.Incarnation.Same(h.server) {
		return "", restoreGoneOrLate(ctx)
	}
	conditions := []string{formatEqual("pid", strconv.Itoa(h.server.PID)), formatEqual("start_time", h.nativeTime)}
	invocation := []string{"if-shell", "-F"}
	if target != nil {
		if !h.owned[target.Pane].same(*target) {
			return "", ErrWorkspaceRestoreChanged
		}
		live, err := h.observer.Observe(ctx, target.process.PID)
		if err != nil || live.State != runtime.Alive || !live.Incarnation.Same(target.process) {
			return "", ErrWorkspaceRestoreChanged
		}
		if target.fresh && args[0] != "new-window" && args[0] != "link-window" && args[0] != "set-option" {
			return "", ErrWorkspaceRestoreChanged
		}
		conditions = append(conditions, formatEqual("window_id", target.Window))
		if at == "" {
			at = target.Pane
			conditions = append(conditions, formatEqual("pane_id", target.Pane),
				formatEqual("pane_pid", strconv.Itoa(target.process.PID)))
		}
		invocation = append(invocation, "-t", at)
		if target.fresh && !h.merged[target.Session] {
			conditions = append(conditions, formatEqual("session_windows", "1"), formatEqual("window_panes", "1"),
				formatEqual(AgentOption, ""), formatEqual(flavor.OptionNamespace+"workspace-command", ""),
				formatEqual(workspaceRestoredOption, ""))
		}
	}
	conditions = append(conditions, extra...)
	invocation = append(invocation, andFormats(conditions[0], conditions[1:]...), restoreCommand(args), "display-message -p "+restoreRefused)
	body, err := h.client.run(ctx, h.socket, 1024*1024, nil, invocation...)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(body) == restoreRefused {
		return "", restoreStateChanged{target: at}
	}
	return body, nil
}

func restoreCommand(args []string) string {
	words := make([]string, len(args))
	for i, arg := range args {
		words[i] = tmuxCommandWord([]byte(arg))
	}
	return strings.Join(words, " ")
}

func (h *WorkspaceRestoreHost) created(ctx context.Context, body string) (RestoredTarget, error) {
	// Native created (:446-478), in its order: the row and its ids, the
	// server, the pane's process, the window index.
	row, ok := decodeRow(strings.TrimSuffix(body, "\n"), 8)
	if !ok || row[0] != h.socket || !workspaceTopologyID(row[3], '$') || !workspaceTopologyID(row[4], '@') || !validPane(row[5]) {
		return RestoredTarget{}, restoreUnexpected("the window it just created")
	}
	if err := h.pinServer(ctx, row[:3]); err != nil {
		return RestoredTarget{}, err
	}
	pid, err := strconv.ParseUint(row[6], 10, 31)
	if err != nil || !decimal(row[6]) {
		return RestoredTarget{}, restoreUnexpected("a number")
	}
	live, err := h.observer.Observe(ctx, int(pid))
	if pid == 0 || err != nil || live.State != runtime.Alive || !live.Incarnation.Valid() {
		return RestoredTarget{}, restoreGoneOrLate(ctx)
	}
	index, err := strconv.ParseUint(row[7], 10, 31)
	if err != nil || !decimal(row[7]) {
		return RestoredTarget{}, restoreUnexpected("a number")
	}
	target := RestoredTarget{Session: row[3], Window: row[4], Pane: row[5], Index: index, process: live.Incarnation}
	h.owned[target.Pane] = target
	return target, nil
}

func restoreFormatLiteral(value string) string {
	return strings.ReplaceAll(value, "#", "##")
}

// privateServerDirectory makes tmux's own directory or checks the one that is
// there, with tmux's rule for its default socket. /tmp is open to every user,
// so somebody else could have made it first and own the server's socket.
func privateServerDirectory(directory string) error {
	err := os.Mkdir(directory, 0o700)
	if err == nil || !errors.Is(err, os.ErrExist) {
		return err
	}
	info, err := os.Lstat(directory)
	if err != nil {
		return err
	}
	name := core.CommandWord(directory)
	why, next := "", "look at it with ls -ld "+name+"; only its owner or an administrator can remove it. "+
		"To bring the members back without tmux, run "+flavor.Binary+" workspace restore --host pty"
	switch {
	case !info.IsDir():
		why = "is not a real directory"
	case !sys.FileOwnedByEffectiveUser(info):
		why = "belongs to another user"
	case info.Mode().Perm()&0o007 != 0:
		why, next = "is open to other users", "run chmod 700 "+name+" and restore again"
	default:
		return nil
	}
	return fmt.Errorf("no tmux server was started and nothing was opened, because %s %s, and whoever controls it controls the server; %s", directory, why, next)
}

func (h *WorkspaceRestoreHost) CreateSession(ctx context.Context, name, title, cwd string, width, height uint64, bootstrap bool) (RestoredTarget, error) {
	args := []string{"new-session", "-d", "-P", "-F", restoreCreatedFormat, "-s", name, "-n", restoreFormatLiteral(title),
		"-x", strconv.FormatUint(width, 10), "-y", strconv.FormatUint(height, 10), "-c", restoreFormatLiteral(cwd)}
	if bootstrap {
		args = append(args, "/bin/sh", "-i")
	}
	var body string
	var err error
	starting := h.server.PID == 0
	if starting {
		if _, statErr := os.Lstat(h.socket); !errors.Is(statErr, os.ErrNotExist) && !h.stale {
			return RestoredTarget{}, ErrWorkspaceRestoreChanged
		}
		for i := range args {
			if strings.HasSuffix(args[i], ";") {
				args[i] = strings.TrimSuffix(args[i], ";") + "\\;"
			}
		}
		// A restart empties /tmp, and tmux makes its own directory only for the
		// default socket, not for one named by path.
		if directory := filepath.Dir(h.socket); filepath.Base(directory) == fmt.Sprintf("tmux-%d", os.Getuid()) {
			if err := privateServerDirectory(directory); err != nil {
				return RestoredTarget{}, err
			}
		}
		body, err = h.client.run(ctx, h.socket, 1024*1024, nil, args...)
	} else {
		body, err = h.guarded(ctx, nil, nil, args...)
	}
	if err != nil {
		return RestoredTarget{}, err
	}
	target, err := h.created(ctx, body)
	if err != nil {
		return target, err
	}
	if bootstrap {
		target.bootstrap = true
		h.owned[target.Pane] = target
	}
	if starting {
		var raw [16]byte
		rand.Read(raw[:])
		raw[6] = raw[6]&0x0f | 0x40
		raw[8] = raw[8]&0x3f | 0x80
		id := fmt.Sprintf("%x-%x-%x-%x-%x", raw[:4], raw[4:6], raw[6:8], raw[8:10], raw[10:])
		_, err = h.guarded(ctx, &target, []string{formatEqual("session_id", target.Session),
			"#{==:#{S:#{session_id}}," + target.Session + "}", formatEqual(ServerIDOption, "")},
			"set-option", "-s", "-o", ServerIDOption, id)
	}
	return target, err
}

func (h *WorkspaceRestoreHost) CreateWindow(ctx context.Context, anchor RestoredTarget, index uint64, name, cwd string, idle bool) (RestoredTarget, error) {
	if index > math.MaxInt32 {
		return RestoredTarget{}, ErrWorkspaceRestoreChanged
	}
	args := []string{"new-window", "-d", "-P", "-F", restoreCreatedFormat, "-t", fmt.Sprintf("%s:%d", anchor.Session, index),
		"-n", restoreFormatLiteral(name), "-c", restoreFormatLiteral(cwd)}
	if idle {
		args = append(args, "/bin/sh", "-i")
	}
	body, err := h.guarded(ctx, &anchor, []string{formatEqual("session_id", anchor.Session)}, args...)
	if err != nil {
		return RestoredTarget{}, err
	}
	window, err := h.created(ctx, body)
	if err != nil {
		return RestoredTarget{}, err
	}
	// Native session and merge (:600-602, :680-682).
	if window.Session != anchor.Session {
		return RestoredTarget{}, errRestoreServerChanged
	}
	// Go-only: native does not compare the index it asked for.
	if window.Index != index {
		return RestoredTarget{}, ErrWorkspaceRestoreChanged
	}
	if anchor.fresh {
		h.merged[anchor.Session] = true
	}
	return window, nil
}

func (h *WorkspaceRestoreHost) SplitWindow(ctx context.Context, anchor RestoredTarget, horizontal bool, extent uint16, cwd string, idle bool) (RestoredTarget, error) {
	axis := "-v"
	if horizontal {
		axis = "-h"
	}
	args := []string{"split-window", "-d", "-P", "-F", restoreCreatedFormat, axis, "-l",
		strconv.Itoa(int(extent)), "-t", anchor.Pane, "-c", restoreFormatLiteral(cwd)}
	if idle {
		args = append(args, "/bin/sh", "-i")
	}
	body, err := h.guarded(ctx, &anchor, nil, args...)
	if err != nil {
		return RestoredTarget{}, err
	}
	pane, err := h.created(ctx, body)
	if err != nil {
		return RestoredTarget{}, err
	}
	// Native lay_out (:924-926).
	if pane.Window != anchor.Window {
		return RestoredTarget{}, errRestoreServerChanged
	}
	// Go-only: native compares the window alone.
	if pane.Session != anchor.Session {
		return RestoredTarget{}, ErrWorkspaceRestoreChanged
	}
	return pane, nil
}

func (h *WorkspaceRestoreHost) MarkSession(ctx context.Context, anchor RestoredTarget, marker string) error {
	_, err := h.guarded(ctx, &anchor, []string{formatEqual("session_id", anchor.Session)},
		"set-option", "-t", anchor.Session, workspaceRestoredOption, marker)
	return err
}

func (h *WorkspaceRestoreHost) MoveWindow(ctx context.Context, target RestoredTarget, index uint64) error {
	_, err := h.guarded(ctx, &target, []string{formatEqual("session_id", target.Session)},
		"move-window", "-s", target.Window, "-t", fmt.Sprintf("%s:%d", target.Session, index))
	return err
}

func (h *WorkspaceRestoreHost) SetWindowSize(ctx context.Context, target RestoredTarget, width, height uint64) error {
	// Native sets the window's own size option to manual before resizing;
	// ReleaseWindowSize removes exactly that option again.
	if _, err := h.guarded(ctx, &target, nil, "set-option", "-w", "-t", target.Window, "window-size", "manual"); err != nil {
		return err
	}
	_, err := h.guarded(ctx, &target, nil, "resize-window", "-t", target.Window,
		"-x", strconv.FormatUint(width, 10), "-y", strconv.FormatUint(height, 10))
	return err
}

func (h *WorkspaceRestoreHost) SetBorderStatus(ctx context.Context, target RestoredTarget, status string) error {
	if status != "off" && status != "top" && status != "bottom" {
		return ErrWorkspaceRestoreChanged
	}
	_, err := h.guarded(ctx, &target, nil, "set-option", "-w", "-t", target.Window, "pane-border-status", status)
	return err
}

// ReleaseWindowSize is native release_window_size
// (tmux/workspace_restore.rs:983-998): one unset of the window's own option,
// asked at the created pane and fenced on the server alone (`&[]`), so a
// restore that failed because that pane changed still gives the window back
// to its clients. Decided (Ben, 2026-12-07, Colab question): per native. It
// carries no condition on the pane, the window or the option's value.
func (h *WorkspaceRestoreHost) ReleaseWindowSize(ctx context.Context, target RestoredTarget) error {
	if !h.owned[target.Pane].same(target) {
		return ErrWorkspaceRestoreChanged
	}
	_, refused, err := h.serverGuarded(ctx, target.Pane, nil, "set-option", "-wu", "-t", target.Window, "window-size")
	if err == nil && refused {
		return restoreStateChanged{target: target.Pane}
	}
	return err
}

func (h *WorkspaceRestoreHost) WindowLayout(ctx context.Context, target RestoredTarget) (string, error) {
	raw, err := h.guarded(ctx, &target, nil, "display-message", "-p", "-t", target.Window, "#{window_layout}")
	return strings.TrimSuffix(raw, "\n"), err
}

func (h *WorkspaceRestoreHost) SelectLayout(ctx context.Context, target RestoredTarget, layout string) error {
	_, err := h.guarded(ctx, &target, nil, "select-layout", "-t", target.Window, layout)
	return err
}

func (h *WorkspaceRestoreHost) SelectPane(ctx context.Context, target RestoredTarget, zoom bool) error {
	if _, err := h.guarded(ctx, &target, nil, "select-pane", "-t", target.Pane); err != nil {
		return err
	}
	if zoom {
		_, err := h.guarded(ctx, &target, nil, "resize-pane", "-Z", "-t", target.Pane)
		return err
	}
	return nil
}

func (h *WorkspaceRestoreHost) SelectWindow(ctx context.Context, anchor, window RestoredTarget, index uint64) error {
	if !h.owned[anchor.Pane].same(anchor) || anchor.fresh || window.fresh {
		return ErrWorkspaceRestoreChanged
	}
	at := fmt.Sprintf("%s:%d", anchor.Session, index)
	_, err := h.guardAt(ctx, &window, at, []string{formatEqual("session_id", anchor.Session),
		formatEqual("window_index", strconv.FormatUint(index, 10))}, "select-window", "-t", at)
	return err
}

func (h *WorkspaceRestoreHost) LinkWindow(ctx context.Context, anchor, source RestoredTarget, index uint64) error {
	if !h.owned[source.Pane].same(source) || source.fresh || anchor.fresh && index <= anchor.Index {
		return ErrWorkspaceRestoreChanged
	}
	_, err := h.guarded(ctx, &anchor, []string{formatEqual("session_id", anchor.Session)},
		"link-window", "-d", "-s", source.Window, "-t", fmt.Sprintf("%s:%d", anchor.Session, index))
	if err == nil && anchor.fresh {
		h.merged[anchor.Session] = true
	}
	return err
}

func (h *WorkspaceRestoreHost) PaneDirectory(ctx context.Context, target RestoredTarget) (string, error) {
	// Native verify_cwd reads the raw path and strips one trailing newline.
	body, err := h.guarded(ctx, &target, nil, "display-message", "-p", "-t", target.Pane, "#{pane_current_path}")
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(body, "\n"), nil
}

// StartRevival replaces only the exact foreground bootstrap shell owned by
// this restore, or the idle one IdlePane proved. The live server and pane
// coordinates are fenced in tmux. It returns the pane with its new process.
func (h *WorkspaceRestoreHost) StartRevival(ctx context.Context, target RestoredTarget, marker, cwd string, argv []string) (RestoredTarget, error) {
	if len(argv) < 2 || slices.ContainsFunc(argv, func(arg string) bool { return strings.ContainsRune(arg, 0) }) {
		return target, errRestoreAgentCommand
	}
	body, err := h.guarded(ctx, &target, nil, "display-message", "-p", "-t", target.Pane, fields("pane_tty", "default-shell"))
	if err != nil {
		return target, err
	}
	// Go reads both values in one call; a row that is not two fields has no
	// native counterpart.
	row, ok := decodeRow(strings.TrimSuffix(body, "\n"), 2)
	if !ok {
		return target, ErrWorkspaceRestoreChanged
	}
	// Native's order (:162-182): the terminal's foreground first, then the
	// default shell.
	if !sys.TerminalForeground(row[0], target.process.PID) {
		return target, errRestorePaneChanged
	}
	if !filepath.IsAbs(row[1]) || strings.ContainsRune(row[1], 0) {
		return target, restoreUnexpected("the default shell")
	}
	words := make([]string, 0, len(argv))
	for _, arg := range argv {
		words = append(words, restoreShellWord(arg))
	}
	command := strings.Join(words, " ") + "; exec " + restoreShellWord(row[1])
	shell := []string{formatEqual("pane_start_command", bootstrapCommand)}
	if target.idle {
		shell = []string{formatEqual(workspacePaneOption, marker)}
	}
	if _, err = h.guarded(ctx, &target, shell,
		"respawn-pane", "-k", "-t", target.Pane, "-c", restoreFormatLiteral(cwd), row[1], "-c", command); err != nil {
		return target, err
	}
	// The start is under way: a pane that is gone by now ended it.
	started := target
	started.command, started.process = command, runtime.Incarnation{}
	// Without the mark a later restore only names the command to run instead.
	_, _, _ = h.serverGuarded(ctx, target.Pane, nil, "set-option", "-p", "-t", target.Pane, workspacePaneOption, marker)
	body, refused, err := h.serverGuarded(ctx, target.Pane, nil, "display-message", "-p", "-t", target.Pane, "#{pane_pid}")
	if pid, bad := strconv.ParseUint(strings.TrimSpace(body), 10, 31); err == nil && !refused && bad == nil {
		started.process.PID = int(pid)
	}
	return started, nil
}

// Holds says that a binding is for this pane of this server. A new server
// hands out the pane IDs of the old one again, so the processes decide.
func (h *WorkspaceRestoreHost) Holds(target RestoredTarget, binding core.Binding) bool {
	return binding.Server.Host == "tmux" && binding.Server.PID == uint64(h.server.PID) &&
		binding.PaneID == target.Pane && binding.PanePID == uint64(target.process.PID)
}

// StartEnded reports that a started pane's command has ended: its process is
// gone, or has become the shell that follows the command.
func (h *WorkspaceRestoreHost) StartEnded(started RestoredTarget) bool {
	if started.process.PID == 0 {
		return true
	}
	argv, status := sys.ProcessArgv(started.process.PID)
	if status == sys.ArgsGone {
		return true
	}
	if status != sys.ArgsRead || slices.Contains(argv, started.command) {
		return false
	}
	// Between tmux's fork and the shell's exec the process still is tmux.
	server, status := sys.ProcessArgv(h.server.PID)
	return status == sys.ArgsRead && !slices.Equal(argv, server)
}

// IdlePane finds the pane an earlier restore started for the same saved pane
// and proves nobody uses it: its shell waits at the prompt with nothing below.
func (h *WorkspaceRestoreHost) IdlePane(ctx context.Context, marker string) (RestoredTarget, bool) {
	target, found := h.marked[marker]
	if !found {
		return target, false
	}
	live, err := h.liveProcess(ctx, target.process.PID)
	if err != nil || !live.Valid() {
		return target, false
	}
	target.process, target.idle = live, true
	h.owned[target.Pane] = target
	body, err := h.guarded(ctx, &target, []string{formatEqual(workspacePaneOption, marker)},
		"display-message", "-p", "-t", target.Pane, "#{pane_tty}")
	if err != nil || !sys.TerminalForeground(strings.TrimSpace(body), live.PID) {
		return target, false
	}
	busy, err := h.observer.HasChildren(ctx, live.PID)
	return target, err == nil && !busy
}

func restoreShellWord(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

type RestoreSessionEvidence struct {
	ID, Name, Marker string
	Fresh            *RestoredTarget
}

// RestoreSessions reads session markers and positively identifies an unbound
// lone pane. Existing windows never become eligible for layout mutations.
func (h *WorkspaceRestoreHost) RestoreSessions(ctx context.Context) ([]RestoreSessionEvidence, error) {
	if h.server.PID == 0 {
		return nil, nil
	}
	format := fields("pid", "start_time", "session_id", "session_name", "window_id", "window_index",
		"pane_id", "pane_pid", AgentOption, flavor.OptionNamespace+"workspace-command", workspaceRestoredOption, workspacePaneOption)
	raw, err := h.client.run(ctx, h.socket, 1024*1024, nil, "list-panes", "-a", "-F", format)
	if err != nil {
		return nil, err
	}
	type pending struct {
		name, marker string
		first        []string
		count        int
	}
	order := []string{}
	sessions := make(map[string]*pending)
	for line := range strings.SplitSeq(strings.TrimSuffix(raw, "\n"), "\n") {
		row, ok := decodeRow(line, 12)
		// A row that is not a row is tmux answering unexpectedly (native
		// inspect_live, :744-773). Native skips such a row and refuses only
		// when every row is shapeless; Go refuses at the first one, a
		// labelled divergence (PORTING CLI-34).
		if !ok || !workspaceTopologyID(row[2], '$') || !workspaceTopologyID(row[4], '@') || !validPane(row[6]) {
			return nil, ErrWorkspaceSessionListUnexpected
		}
		if row[0] != strconv.Itoa(h.server.PID) || row[1] != h.nativeTime {
			return nil, ErrWorkspaceRestoreChanged
		}
		// Native parses the window index of every admitted row as a decimal
		// u64 (:761-769, number :1264-1269), before any planning.
		if _, err := strconv.ParseUint(row[5], 10, 64); err != nil || !decimal(row[5]) {
			return nil, restoreUnexpected("a number")
		}
		session := sessions[row[2]]
		if session == nil {
			session = &pending{name: row[3], marker: row[10], first: row}
			sessions[row[2]] = session
			order = append(order, row[2])
		}
		// Native :771-773.
		if len(order) > 1024 {
			return nil, ErrWorkspaceSessionListUnexpected
		}
		// Go-only: native lets the last row of a session win.
		if session.name != row[3] || session.marker != row[10] {
			return nil, ErrWorkspaceRestoreChanged
		}
		session.count++
		// A pane whose pid cannot be read is not found again, nothing else.
		if pid, err := strconv.ParseUint(row[7], 10, 31); row[11] != "" && err == nil && pid != 0 {
			h.marked[row[11]] = RestoredTarget{Session: row[2], Window: row[4], Pane: row[6], process: runtime.Incarnation{PID: int(pid)}}
		}
	}
	result := make([]RestoreSessionEvidence, 0, len(order))
	for _, id := range order {
		session := sessions[id]
		row := session.first
		evidence := RestoreSessionEvidence{ID: id, Name: session.name, Marker: session.marker}
		if session.count == 1 && session.marker == "" && row[8] == "" && row[9] == "" {
			// The scan has shown it is a number; a fresh target's index
			// must also fit tmux's own bound (Go-only, same sentence).
			index, err := strconv.ParseUint(row[5], 10, 31)
			if err != nil {
				return nil, restoreUnexpected("a number")
			}
			// Go-only: native never reads this pane's pid.
			pid, err := strconv.ParseUint(row[7], 10, 31)
			if err != nil || pid == 0 {
				return nil, ErrWorkspaceRestoreChanged
			}
			state, err := h.observer.Observe(ctx, int(pid))
			if err == nil && state.State == runtime.Alive && state.Incarnation.Valid() {
				target := RestoredTarget{Session: id, Window: row[4], Pane: row[6],
					Index: index, process: state.Incarnation, fresh: true}
				h.owned[target.Pane] = target
				evidence.Fresh = &target
			}
		}
		result = append(result, evidence)
	}
	return result, nil
}

// bootstrapCommand is native workspace_restore.rs BOOTSTRAP_COMMAND.
const bootstrapCommand = "/bin/sh -i"

// RemoveBootstrap is native workspace_restore.rs remove_bootstrap: it kills the
// placeholder shell only when every proof of it still holds. Otherwise it keeps
// the pane and returns why; only a lost server or a failure to ask is an error.
// An empty reason means the pane was removed.
func (h *WorkspaceRestoreHost) RemoveBootstrap(ctx context.Context, target RestoredTarget) (string, error) {
	if !target.bootstrap {
		return "", ErrWorkspaceRestoreChanged
	}
	if live, err := h.liveProcess(ctx, target.process.PID); err != nil {
		return "", err
	} else if !live.Same(target.process) {
		return "its shell is no longer the one tmt started", nil
	}
	body, refused, err := h.serverGuarded(ctx, target.Pane, nil,
		"display-message", "-p", "-t", target.Pane,
		strings.Join([]string{"#{pane_id}", "#{pane_pid}", "#{pane_tty}", "#{pane_start_command}"}, workspaceSessionSeparator))
	if err != nil {
		return "", err
	}
	if refused {
		return "tmux no longer matches the placeholder", nil
	}
	row := strings.Split(strings.TrimSuffix(body, "\n"), workspaceSessionSeparator)
	// The shell's own name is no evidence: /bin/sh is dash on one system and bash on
	// another. Its pid and start, the start command, the terminal and the ids are.
	if len(row) != 4 || row[0] != target.Pane || !decimal(row[1]) {
		return "its shell, command or terminal changed", nil
	}
	pid, err := strconv.ParseUint(row[1], 10, 31)
	if err != nil {
		return "", err
	}
	if int(pid) != target.process.PID || row[3] != bootstrapCommand || !sys.TerminalForeground(row[2], target.process.PID) {
		return "its shell, command or terminal changed", nil
	}
	if live, err := h.liveProcess(ctx, target.process.PID); err != nil {
		return "", err
	} else if !live.Same(target.process) {
		return "its shell, command or terminal changed", nil
	}
	return h.killBootstrap(ctx, target)
}

// killBootstrap is native kill_bootstrap: the guarded kill-pane under every
// bootstrap check, or the checks that no longer hold, asked read-only.
func (h *WorkspaceRestoreHost) killBootstrap(ctx context.Context, target RestoredTarget) (string, error) {
	checks := bootstrapChecks(target)
	conditions := make([]string, len(checks))
	for i, check := range checks {
		conditions[i] = check.test
	}
	_, refused, err := h.serverGuarded(ctx, target.Pane, conditions, "kill-pane", "-t", target.Pane)
	if err != nil {
		return "", err
	}
	if !refused {
		delete(h.owned, target.Pane)
		return "", nil
	}
	var failed []string
	for _, check := range checks {
		answer, err := h.client.run(ctx, h.socket, 1024, nil, "display-message", "-p", "-t", target.Pane, check.test)
		if err != nil {
			// A pane that is gone by now needs no removal.
			delete(h.owned, target.Pane)
			return "", nil
		}
		if strings.TrimSpace(answer) != "1" {
			failed = append(failed, check.label)
		}
	}
	if len(failed) == 0 {
		return "tmux changed it while it was checked", nil
	}
	return strings.Join(failed, ", "), nil
}

type bootstrapCheck struct{ label, test string }

// bootstrapChecks is native bootstrap_checks: what must still hold of the
// placeholder shell before its pane is killed.
func bootstrapChecks(target RestoredTarget) []bootstrapCheck {
	return []bootstrapCheck{
		{"its pane id changed", "#{==:#{pane_id}," + target.Pane + "}"},
		{"its shell changed", "#{==:#{pane_pid}," + strconv.Itoa(target.process.PID) + "}"},
		{"its session changed", "#{==:#{session_id}," + target.Session + "}"},
		{"its window changed", "#{==:#{window_id}," + target.Window + "}"},
		{"its command changed", "#{==:#{pane_start_command}," + bootstrapCommand + "}"},
		{"its window has more than one pane", "#{==:#{window_panes},1}"},
		{"its window is linked into another session", "#{==:#{window_linked_sessions},1}"},
		{"its session has no other window", "#{>=:#{session_windows},2}"},
		{"a client is attached to its session", "#{==:#{session_attached},0}"},
		{"it was given an agent", "#{==:#{" + AgentOption + "},}"},
		{"it was given a workspace command", "#{==:#{" + flavor.OptionNamespace + "workspace-command},}"},
	}
}

// serverGuarded is native Restore::guarded: only the fenced server's pid and
// start time are conditions, plus extra; a refusal is told from a failure.
func (h *WorkspaceRestoreHost) serverGuarded(ctx context.Context, at string, extra []string, args ...string) (string, bool, error) {
	if h.server.PID == 0 {
		return "", false, errRestoreServerChanged
	}
	if live, err := h.liveProcess(ctx, h.server.PID); err != nil || !live.Same(h.server) {
		return "", false, restoreGoneOrLate(ctx)
	}
	conditions := append([]string{formatEqual("pid", strconv.Itoa(h.server.PID)), formatEqual("start_time", h.nativeTime)}, extra...)
	invocation := []string{"if-shell", "-F"}
	if at != "" {
		invocation = append(invocation, "-t", at)
	}
	invocation = append(invocation, andFormats(conditions[0], conditions[1:]...), restoreCommand(args), "display-message -p "+restoreRefused)
	body, err := h.client.run(ctx, h.socket, 1024*1024, nil, invocation...)
	if err != nil {
		return "", false, err
	}
	for _, line := range strings.Split(body, "\n") {
		if line == restoreRefused {
			return "", true, nil
		}
	}
	return body, false, nil
}

func (h *WorkspaceRestoreHost) liveProcess(ctx context.Context, pid int) (runtime.Incarnation, error) {
	observed, err := h.observer.Observe(ctx, pid)
	if err != nil {
		return runtime.Incarnation{}, err
	}
	if observed.State != runtime.Alive {
		return runtime.Incarnation{}, nil
	}
	return observed.Incarnation, nil
}

// workspaceSocketExit renders the native summary for a failed live restore
// inspection while retaining the tmux diagnostic in its cause.
type workspaceSocketExit struct {
	cause      *commandExit
	permission bool
}

func (e *workspaceSocketExit) Error() string {
	if !e.permission {
		text, _ := CommandDiagnostic(e.cause)
		return text
	}
	// Native TmuxFailure::SocketPermission keeps the cause's suffix under
	// its own sentence (tmux/mod.rs :101-117).
	message := "Could not access the tmux socket"
	if status := e.cause.status; status >= 1 && status <= 255 {
		return fmt.Sprintf("%s (tmux exit %d).", message, status)
	}
	return message + "."
}

func (e *workspaceSocketExit) Unwrap() error { return e.cause }

// Once a non-permission tmux exit is established, only a connection
// refusal on an existing socket admits the stale-socket branch.
func staleRestoreSocket(ctx context.Context, socket string) bool {
	info, statErr := os.Lstat(socket)
	if statErr != nil || info.Mode()&os.ModeSocket == 0 {
		return false
	}
	return staleSocket(ctx, socket)
}

// staleSocket is native stale_socket: only a kernel refusal proves that a
// remaining socket has no listener. It never removes the inode.
func staleSocket(ctx context.Context, path string) bool {
	if ctx.Err() != nil {
		return false
	}
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", path)
	if err == nil {
		_ = conn.Close()
		return false
	}
	return sys.SocketConnectionRefused(err) && ctx.Err() == nil
}

// socketPermissionDenied is native tmux/mod.rs socket_permission_denied: tmux's
// fixed connect prefix names the path, and the OS confirms the denial. Native
// also accepts faccessat(W_OK) denial; the adapter cannot call it without
// syscall, and connect reports EACCES or EPERM for the same denied socket.
func socketPermissionDenied(diagnostic string) bool {
	path, ok := socketConnectDiagnosticPath(diagnostic)
	if !ok {
		return false
	}
	info, err := os.Stat(path)
	if err != nil {
		return errors.Is(err, fs.ErrPermission)
	}
	if info.Mode()&os.ModeSocket == 0 {
		return false
	}
	conn, err := net.Dial("unix", path)
	if err == nil {
		_ = conn.Close()
		return false
	}
	return errors.Is(err, fs.ErrPermission)
}
