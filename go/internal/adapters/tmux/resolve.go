package tmux

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// ErrPaneNotFound means the lookup completed without a valid pane on the
// selected socket. Execution errors remain distinct.
var ErrPaneNotFound = errors.New("tmux pane target did not resolve")

// ResolvePane converts a native tmux target to the stable pane ID reported by
// the selected socket. An empty socket requests the native default for this
// read; a supplied socket is never replaced after failure.
func (c Client) ResolvePane(ctx context.Context, socket, target string) (ports.PaneRef, error) {
	target = core.TargetText(target)
	if !core.IsPaneTarget(target) || (!validPane(target) && !strings.ContainsRune(target, '.')) ||
		strings.IndexFunc(target, unicode.IsControl) >= 0 {
		return ports.PaneRef{}, ErrPaneNotFound
	}
	output, err := c.runPaneRead(ctx, socket, 1024, "display-message", "-p", "-t", target,
		fields("socket_path", "pane_id"))
	if err != nil {
		return ports.PaneRef{}, err
	}
	row, ok := decodeRow(strings.TrimSuffix(output, "\n"), 2)
	if !ok || !validSocket(row[0]) || !utf8.ValidString(row[0]) || socket != "" && row[0] != socket || !validPane(row[1]) || (validPane(target) && target != row[1]) {
		return ports.PaneRef{}, ErrPaneNotFound
	}
	if socket == "" {
		if err := invoke.CheckTmuxTestObservedSocket(row[0], os.Environ()); err != nil {
			return ports.PaneRef{}, err
		}
	}
	return ports.PaneRef{Server: row[0], PaneID: row[1]}, nil
}

// PaneLookupSocketPermissionDenied confirms the socket in a completed
// display-message connect diagnostic. An explicit lookup must name its
// selected socket. For a default lookup, tmux supplies the socket path.
func PaneLookupSocketPermissionDenied(ctx context.Context, socket string, err error) bool {
	return paneLookupSocketDenied(socket, err, func(path string) bool {
		if socket == "" && invoke.CheckTmuxTestObservedSocket(path, os.Environ()) != nil {
			return false
		}
		return confirmSocketPermissionDenied(ctx, path)
	})
}

// Confirm only paths already matched to an explicit socket diagnostic.
func confirmSocketPermissionDenied(ctx context.Context, path string) bool {
	var dialer net.Dialer
	return confirmSocketPermissionDeniedWithDial(ctx, path, dialer.DialContext)
}

func confirmSocketPermissionDeniedWithDial(ctx context.Context, path string,
	dial func(context.Context, string, string) (net.Conn, error),
) bool {
	if ctx.Err() != nil {
		return false
	}
	info, err := os.Stat(path)
	if err != nil {
		return errors.Is(err, fs.ErrPermission)
	}
	if info.Mode()&os.ModeSocket == 0 {
		return false
	}
	if errors.Is(sys.CheckWriteAccess(path), fs.ErrPermission) {
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	conn, err := dial(ctx, "unix", path)
	if err == nil {
		_ = conn.Close()
		return false
	}
	return errors.Is(err, fs.ErrPermission)
}

func paneLookupSocketDenied(socket string, err error, confirm func(string) bool) bool {
	var exit *commandExit
	if !errors.As(err, &exit) || exit.op != "display-message" || exit.status <= 0 {
		return false
	}
	path, ok := socketConnectDiagnosticPath(exit.diagnostic)
	return ok && validSocket(path) && utf8.ValidString(path) && (socket == "" || path == socket) && confirm(path)
}

func socketConnectDiagnosticPath(diagnostic string) (string, bool) {
	rest, ok := strings.CutPrefix(diagnostic, "error connecting to ")
	if !ok {
		return "", false
	}
	separator := strings.LastIndex(rest, " (")
	if separator < 0 {
		return "", false
	}
	return rest[:separator], true
}
