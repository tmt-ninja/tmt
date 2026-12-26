//go:build darwin || linux

package tmux

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// ErrShellInUse says that a pane's shell is gone, is another one, has a program
// or could not be read: nothing was started and the pane is as it was. After any
// other error the start may have happened.
var ErrShellInUse = errors.New("the shell of the pane is in use")

// shellIdleWithin is how long a shell whose program just ended may take to be
// back at its prompt; a prompt can run programs of its own.
const shellIdleWithin = 3 * time.Second

// StartInIdleShell runs argv in the pane of a member whose launcher has just
// ended there. The pane keeps its ID, place and folder. Its idle shell is
// replaced, never typed into, and a new one follows when argv ends. The proof
// is the one of a restored pane: this very shell has the terminal and nothing
// runs below it.
func (c Client) StartInIdleShell(ctx context.Context, binding core.Binding, argv []string) error {
	if binding.PaneIncarnation == nil || !validPane(binding.PaneID) {
		return ErrShellInUse
	}
	shell := runtime.Incarnation{PID: int(binding.PanePID), Start: *binding.PaneIncarnation}
	host, err := c.BeginWorkspaceRestore(ctx, binding.Server.Socket)
	if err != nil {
		return errors.Join(ErrShellInUse, err)
	}
	if !shell.Valid() || uint64(host.server.PID) != binding.Server.PID {
		return ErrShellInUse
	}
	body, err := host.run(ctx, "display-message", 64*1024, "display-message", "-p", "-t", binding.PaneID,
		fields("session_id", "window_id", "window_index", "pane_pid", "pane_id", workspacePaneOption))
	if err != nil {
		return errors.Join(ErrShellInUse, err)
	}
	row, ok := decodeRow(strings.TrimSuffix(body, "\n"), 6)
	if !ok || row[3] != strconv.Itoa(shell.PID) || row[4] != binding.PaneID {
		return ErrShellInUse
	}
	index, err := strconv.ParseUint(row[2], 10, 64)
	if err != nil {
		return ErrShellInUse
	}
	target, marker := RestoredTarget{Session: row[0], Window: row[1], Pane: row[4], Index: index, process: shell}, row[5]
	for until := time.Now().Add(shellIdleWithin); ; {
		live, err := host.liveProcess(ctx, shell.PID)
		if err != nil || !live.Same(shell) {
			return ErrShellInUse
		}
		idle, ready := host.idlePane(ctx, target, marker)
		argv, status := sys.ProcessArgv(shell.PID)
		if ready && status == sys.ArgsRead && atPrompt(argv) {
			target = idle
			break
		}
		if !time.Now().Before(until) || ctx.Err() != nil {
			return ErrShellInUse
		}
		time.Sleep(100 * time.Millisecond)
	}
	folder, err := host.PaneDirectory(ctx, target)
	if err != nil {
		return errors.Join(ErrShellInUse, err)
	}
	if _, err = host.StartRevival(ctx, target, marker, folder, argv); errors.Is(err, ErrWorkspaceRestoreChanged) {
		return errors.Join(ErrShellInUse, err)
	}
	return err
}

// KeepsShell says whether launcher runs in the shell of its member's pane with
// nothing beside it, so that StartInIdleShell can follow once it has ended.
func (c Client) KeepsShell(ctx context.Context, binding core.Binding, launcher core.ProcessIncarnation) bool {
	if binding.PanePID > math.MaxInt32 || launcher.PID > math.MaxInt32 || binding.PanePID == launcher.PID {
		return false
	}
	argv, status := sys.ProcessArgv(int(binding.PanePID))
	// A shell that StartInIdleShell or a restore opened runs its command first.
	if status != sys.ArgsRead || !atPrompt(argv) && !(len(argv) == 3 && argv[1] == "-c" && strings.Contains(argv[2], "; exec ")) {
		return false
	}
	busy, err := (runtime.Observer{Process: c.Process}).HasChildrenBeside(ctx, int(binding.PanePID), int(launcher.PID))
	return err == nil && !busy
}

// atPrompt: argv is a shell that reads what is typed, not one that runs a command
// or a script, which would go on or end by itself.
func atPrompt(argv []string) bool {
	return len(argv) > 0 && core.ShellCommand(filepath.Base(argv[0])) &&
		!slices.ContainsFunc(argv[1:], func(word string) bool { return !strings.HasPrefix(word, "-") || word == "-c" })
}
