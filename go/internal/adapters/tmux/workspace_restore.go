package tmux

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

var ErrWorkspaceRestoreChanged = errors.New("The tmux server or restore target changed while the workspace was being restored.")

const workspaceRestoredOption = flavor.OptionNamespace + "workspace-restored"
const restoreRefused = "__TMT_GO_RESTORE_REFUSED__"

var restoreCreatedFormat = fields("socket_path", "pid", "start_time", "session_id", "window_id", "pane_id", "pane_pid", "window_index")

// RestoredTarget pairs identifiers returned by a confirmed creation with the
// exact shell process supporting its ownership.
type RestoredTarget struct {
	Session, Window, Pane string
	Index                 uint64
	process               runtime.Incarnation
	fresh, bootstrap      bool
}

type WorkspaceRestoreHost struct {
	client     Client
	socket     string
	observer   runtime.Observer
	server     runtime.Incarnation
	nativeTime string
	owned      map[string]RestoredTarget
	merged     map[string]bool
}

// BeginWorkspaceRestore observes only the explicit socket. A missing path
// grants permission only for the first new-session bootstrap.
func (c Client) BeginWorkspaceRestore(ctx context.Context, socket string) (*WorkspaceRestoreHost, error) {
	if !validSocket(socket) {
		return nil, errors.New("tmux workspace restore needs an explicit socket")
	}
	host := &WorkspaceRestoreHost{client: c, socket: socket, observer: runtime.Observer{Process: c.Process},
		owned: make(map[string]RestoredTarget), merged: make(map[string]bool)}
	info, err := os.Lstat(socket)
	if errors.Is(err, os.ErrNotExist) {
		return host, nil
	}
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSocket == 0 {
		return nil, errors.New("workspace restore socket is not a Unix socket")
	}
	raw, err := c.run(ctx, socket, 1024, nil, "display-message", "-p", fields("socket_path", "pid", "start_time"))
	if err != nil {
		return nil, err
	}
	row, ok := decodeRow(strings.TrimSuffix(raw, "\n"), 3)
	if !ok || host.pinServer(ctx, row) != nil {
		return nil, ErrWorkspaceRestoreChanged
	}
	return host, nil
}

func (h *WorkspaceRestoreHost) pinServer(ctx context.Context, row []string) error {
	pid, err := strconv.ParseUint(row[1], 10, 31)
	stamp, stampErr := strconv.ParseUint(row[2], 10, 64)
	if row[0] != h.socket || err != nil || stampErr != nil || pid == 0 || stamp == 0 ||
		!decimal(row[1]) || !decimal(row[2]) {
		return ErrWorkspaceRestoreChanged
	}
	observed, err := h.observer.Observe(ctx, int(pid))
	if err != nil || observed.State != runtime.Alive || !observed.Incarnation.Valid() {
		return ErrWorkspaceRestoreChanged
	}
	if h.server.PID != 0 && (h.server != observed.Incarnation || h.nativeTime != row[2]) {
		return ErrWorkspaceRestoreChanged
	}
	h.server, h.nativeTime = observed.Incarnation, row[2]
	return nil
}

func (h *WorkspaceRestoreHost) guarded(ctx context.Context, target *RestoredTarget, extra []string, args ...string) (string, error) {
	return h.guardAt(ctx, target, "", extra, args...)
}

func (h *WorkspaceRestoreHost) guardAt(ctx context.Context, target *RestoredTarget, at string, extra []string, args ...string) (string, error) {
	if h.server.PID == 0 {
		return "", ErrWorkspaceRestoreChanged
	}
	current, err := h.observer.Observe(ctx, h.server.PID)
	if err != nil || current.State != runtime.Alive || current.Incarnation != h.server {
		return "", ErrWorkspaceRestoreChanged
	}
	conditions := []string{formatEqual("pid", strconv.Itoa(h.server.PID)), formatEqual("start_time", h.nativeTime)}
	invocation := []string{"if-shell", "-F"}
	if target != nil {
		if h.owned[target.Pane] != *target {
			return "", ErrWorkspaceRestoreChanged
		}
		live, err := h.observer.Observe(ctx, target.process.PID)
		if err != nil || live.State != runtime.Alive || live.Incarnation != target.process {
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
		return "", ErrWorkspaceRestoreChanged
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
	row, ok := decodeRow(strings.TrimSuffix(body, "\n"), 8)
	if !ok || !workspaceTopologyID(row[3], '$') || !workspaceTopologyID(row[4], '@') || !validPane(row[5]) ||
		h.pinServer(ctx, row[:3]) != nil {
		return RestoredTarget{}, ErrWorkspaceRestoreChanged
	}
	pid, err := strconv.ParseUint(row[6], 10, 31)
	index, indexErr := strconv.ParseUint(row[7], 10, 31)
	if err != nil || indexErr != nil || !decimal(row[6]) || !decimal(row[7]) || pid == 0 {
		return RestoredTarget{}, ErrWorkspaceRestoreChanged
	}
	live, err := h.observer.Observe(ctx, int(pid))
	if err != nil || live.State != runtime.Alive || !live.Incarnation.Valid() {
		return RestoredTarget{}, ErrWorkspaceRestoreChanged
	}
	target := RestoredTarget{Session: row[3], Window: row[4], Pane: row[5], Index: index, process: live.Incarnation}
	h.owned[target.Pane] = target
	return target, nil
}

func restoreFormatLiteral(value string) string {
	return strings.ReplaceAll(value, "#", "##")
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
		if _, statErr := os.Lstat(h.socket); !errors.Is(statErr, os.ErrNotExist) {
			return RestoredTarget{}, ErrWorkspaceRestoreChanged
		}
		for i := range args {
			if strings.HasSuffix(args[i], ";") {
				args[i] = strings.TrimSuffix(args[i], ";") + "\\;"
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
	if err != nil || window.Session != anchor.Session || window.Index != index {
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
	if err != nil || pane.Window != anchor.Window || pane.Session != anchor.Session {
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

func (h *WorkspaceRestoreHost) ReleaseWindowSize(ctx context.Context, target RestoredTarget) error {
	_, err := h.guarded(ctx, &target, []string{formatEqual("window-size", "manual")},
		"set-option", "-wu", "-t", target.Window, "window-size")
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
	if h.owned[anchor.Pane] != anchor || anchor.fresh || window.fresh {
		return ErrWorkspaceRestoreChanged
	}
	at := fmt.Sprintf("%s:%d", anchor.Session, index)
	_, err := h.guardAt(ctx, &window, at, []string{formatEqual("session_id", anchor.Session),
		formatEqual("window_index", strconv.FormatUint(index, 10))}, "select-window", "-t", at)
	return err
}

func (h *WorkspaceRestoreHost) LinkWindow(ctx context.Context, anchor, source RestoredTarget, index uint64) error {
	if h.owned[source.Pane] != source || source.fresh || anchor.fresh && index <= anchor.Index {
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
	body, err := h.guarded(ctx, &target, nil, "display-message", "-p", "-t", target.Pane, fields("pane_current_path"))
	if err != nil {
		return "", err
	}
	row, ok := decodeRow(strings.TrimSuffix(body, "\n"), 1)
	if !ok {
		return "", ErrWorkspaceRestoreChanged
	}
	return row[0], nil
}

// StartRevival replaces only the exact foreground bootstrap shell owned by
// this restore. The live server and pane coordinates are fenced in tmux.
func (h *WorkspaceRestoreHost) StartRevival(ctx context.Context, target RestoredTarget, cwd string, argv []string) error {
	if len(argv) < 2 || slices.ContainsFunc(argv, func(arg string) bool { return strings.ContainsRune(arg, 0) }) {
		return ErrWorkspaceRestoreChanged
	}
	body, err := h.guarded(ctx, &target, nil, "display-message", "-p", "-t", target.Pane, fields("pane_tty", "default-shell"))
	if err != nil {
		return err
	}
	row, ok := decodeRow(strings.TrimSuffix(body, "\n"), 2)
	if !ok || !filepath.IsAbs(row[1]) || strings.ContainsRune(row[1], 0) || !sys.TerminalForeground(row[0], target.process.PID) {
		return ErrWorkspaceRestoreChanged
	}
	words := make([]string, 0, len(argv))
	for _, arg := range argv {
		words = append(words, restoreShellWord(arg))
	}
	command := strings.Join(words, " ") + "; exec " + restoreShellWord(row[1])
	_, err = h.guarded(ctx, &target, []string{formatEqual("pane_start_command", "/bin/sh -i")},
		"respawn-pane", "-k", "-t", target.Pane, "-c", restoreFormatLiteral(cwd), row[1], "-c", command)
	return err
}

func restoreShellWord(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

type RestoreSessionEvidence struct {
	Name, Marker string
	Fresh        *RestoredTarget
}

// RestoreSessions reads session markers and positively identifies an unbound
// lone pane. Existing windows never become eligible for layout mutations.
func (h *WorkspaceRestoreHost) RestoreSessions(ctx context.Context) ([]RestoreSessionEvidence, error) {
	if h.server.PID == 0 {
		return nil, nil
	}
	format := fields("pid", "start_time", "session_id", "session_name", "window_id", "window_index",
		"pane_id", "pane_pid", AgentOption, flavor.OptionNamespace+"workspace-command", workspaceRestoredOption)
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
		row, ok := decodeRow(line, 11)
		if !ok || row[0] != strconv.Itoa(h.server.PID) || row[1] != h.nativeTime ||
			!workspaceTopologyID(row[2], '$') || !workspaceTopologyID(row[4], '@') || !validPane(row[6]) {
			return nil, ErrWorkspaceRestoreChanged
		}
		session := sessions[row[2]]
		if session == nil {
			session = &pending{name: row[3], marker: row[10], first: row}
			sessions[row[2]] = session
			order = append(order, row[2])
		}
		if session.name != row[3] || session.marker != row[10] || len(order) > 1024 {
			return nil, ErrWorkspaceRestoreChanged
		}
		session.count++
	}
	result := make([]RestoreSessionEvidence, 0, len(order))
	for _, id := range order {
		session := sessions[id]
		row := session.first
		evidence := RestoreSessionEvidence{Name: session.name, Marker: session.marker}
		if session.count == 1 && session.marker == "" && row[8] == "" && row[9] == "" {
			pid, err := strconv.ParseUint(row[7], 10, 31)
			index, indexErr := strconv.ParseUint(row[5], 10, 31)
			if err != nil || indexErr != nil || pid == 0 {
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

// RemoveBootstrap may close only the exact placeholder spawned by this
// invocation, after a linked or created window gives its session another home.
func (h *WorkspaceRestoreHost) RemoveBootstrap(ctx context.Context, target RestoredTarget) error {
	if !target.bootstrap {
		return ErrWorkspaceRestoreChanged
	}
	_, err := h.guarded(ctx, &target, []string{
		formatEqual("session_id", target.Session), formatEqual("window_panes", "1"),
		"#{>:#{session_windows},1}", formatEqual(AgentOption, ""),
		formatEqual(flavor.OptionNamespace+"workspace-command", ""),
	}, "kill-pane", "-t", target.Pane)
	if err == nil {
		delete(h.owned, target.Pane)
	}
	return err
}
