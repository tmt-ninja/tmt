//go:build darwin || linux

package tmux

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

var errCaller = errors.New("caller pane evidence is unavailable")

// ErrCallerUnobserved reports an exact selected server with a nonempty pane
// inventory and no pane on the caller's ancestry.
var ErrCallerUnobserved = errors.New("the selected tmux server has no pane on the caller's ancestry")

var callerFormat = fields("socket_path", "pid", "start_time", "pane_id", "pane_pid", "pane_dead", ServerIDOption, AgentOption)

type callerPane struct {
	socket, serverID, serverStart, pane, marker string
	serverPID, panePID                          uint64
	dead                                        bool
}

// RequiredCallerTimeout is native tmux/mod.rs REQUIRED_CALLER_TIMEOUT: the
// budget of the one command that checks supplied TMUX and TMUX_PANE for a
// command that cannot do without the caller's pane (#4260). A loaded
// machine, or a wrapper in front of tmux, can take longer than
// operationTimeout to answer; waiting is better than a wrong "no pane".
const RequiredCallerTimeout = 5 * time.Second

// ErrCallerBudget is native TmuxError::caller_budget: that command ran out
// of RequiredCallerTimeout, so the pane was neither found nor ruled out.
// Its text is native caller_budget_message("tmux", ...).
var ErrCallerBudget = errors.New("tmux did not answer within 5 s while checking the caller pane")

// DiscoverCaller verifies a complete claim directly. For partial evidence it
// admits one pane in the caller's ancestry on the single selected server.
// Neither path requires or initializes tmux metadata.
func (c Client) DiscoverCaller(ctx context.Context, socket string, serverPID uint64, paneID string, processID int) (PaneSnapshot, error) {
	snapshot, _, err := c.discoverCaller(ctx, socket, serverPID, paneID, processID, operationTimeout)
	return snapshot, err
}

// DiscoverRequiredCaller is native Tmux::caller_pane_required, for name,
// whoami, unbind and ls --here: a supplied TMUX and TMUX_PANE claim this
// very pane, so the command that checks them gets RequiredCallerTimeout, and
// running out of it is ErrCallerBudget, never absence. A cleanup failure
// keeps its own error; evidence that was read and does not match, and
// discovery without a complete claim, stay as DiscoverCaller reports them.
func (c Client) DiscoverRequiredCaller(ctx context.Context, socket string, serverPID uint64, paneID string, processID int) (PaneSnapshot, error) {
	budget := operationTimeout
	if socket != "" && paneID != "" {
		budget = RequiredCallerTimeout
	}
	snapshot, timedOut, err := c.discoverCaller(ctx, socket, serverPID, paneID, processID, budget)
	if timedOut && !errors.Is(err, process.ErrChildCleanupUnconfirmed) {
		return PaneSnapshot{}, ErrCallerBudget
	}
	return snapshot, err
}

// discoverCaller also reports whether the command checking a complete claim
// ran out of budget.
func (c Client) discoverCaller(ctx context.Context, socket string, serverPID uint64, paneID string, processID int, budget time.Duration) (PaneSnapshot, bool, error) {
	if paneID != "" && !validPane(paneID) || serverPID > math.MaxInt32 ||
		(socket == "") != (serverPID == 0) || socket != "" && (!validSocket(socket) || !utf8.ValidString(socket)) {
		return PaneSnapshot{}, false, errCaller
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	observer := runtime.Observer{Process: c.Process}
	var selected callerPane
	if socket != "" && paneID != "" {
		text, err := c.runCommandWithin(ctx, budget, 4096, nil, []string{"-u", "-S", socket},
			[]string{"display-message", "-p", "-t", paneID, callerFormat})
		if err != nil {
			// The command's budget ran out, not the caller's own context.
			return PaneSnapshot{}, errors.Is(err, context.DeadlineExceeded) && parent.Err() == nil, err
		}
		var ok bool
		selected, ok = parseCallerPane(strings.TrimSuffix(text, "\n"))
		if !ok || selected.socket != socket || selected.serverPID != serverPID || selected.pane != paneID || selected.dead {
			return PaneSnapshot{}, false, errCaller
		}
	} else {
		ancestry, err := observer.CallerAncestry(ctx, processID)
		if err != nil {
			return PaneSnapshot{}, false, err
		}
		text, err := c.runPaneRead(ctx, socket, 64*1024, "list-panes", "-a", "-F", callerFormat)
		if err != nil {
			return PaneSnapshot{}, false, err
		}
		selected, err = selectCallerPane(text, socket, serverPID, paneID, ancestry)
		if err == ErrCallerUnobserved && ctx.Err() != nil {
			return PaneSnapshot{}, false, ctx.Err()
		}
		if err != nil {
			return PaneSnapshot{}, false, err
		}
		if socket == "" && paneID == "" && nestedHost(ancestry, int(selected.panePID), processArgv) {
			return PaneSnapshot{}, false, errNestedHost
		}
	}

	if socket == "" {
		if err := invoke.CheckTmuxTestObservedSocket(selected.socket, os.Environ()); err != nil {
			return PaneSnapshot{}, false, err
		}
	}
	// The budget context also bounds this process read, but only the tmux
	// command above reports running out of it, as native's budget is for
	// that command alone.
	starts, err := observer.ObserveStarts(ctx, []int{int(selected.serverPID), int(selected.panePID)})
	if err != nil {
		return PaneSnapshot{}, false, err
	}
	serverStart, paneStart := starts[int(selected.serverPID)].Start, starts[int(selected.panePID)].Start
	if serverStart == "" || paneStart == "" || ctx.Err() != nil {
		return PaneSnapshot{}, false, errCaller
	}
	return PaneSnapshot{
		Pane:          ports.PaneRef{Server: selected.socket, PaneID: selected.pane},
		Server:        core.ServerEvidence{Host: "tmux", ID: selected.serverID, Socket: selected.socket, PID: selected.serverPID, StartTime: selected.serverStart},
		ServerProcess: core.ProcessIncarnation{PID: selected.serverPID, StartIdentity: serverStart},
		Process:       core.ProcessIncarnation{PID: selected.panePID, StartIdentity: paneStart},
		Marker:        bindingMarker(selected.marker),
	}, false, nil
}

// errNestedHost: the caller sits in a pane of another terminal host that was
// started from the tmux pane. That tmux pane is not the caller's.
var errNestedHost = errors.New("another terminal host runs between the caller and the tmux pane")

// terminalHosts give the programs in them a terminal of their own.
var terminalHosts = []string{"tmux", "rex", "herdr", "screen", "zellij", "script"}

// nestedHost walks from the caller up to the pane's own process, included.
func nestedHost(ancestry []int, panePID int, argv func(int) []string) bool {
	for _, pid := range ancestry {
		if terminalHost(argv(pid)) {
			return true
		}
		if pid == panePID {
			return false
		}
	}
	return false
}

func terminalHost(argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	// tmux rewrites its title to "tmux: server" on some systems.
	name, _, _ := strings.Cut(filepath.Base(argv[0]), ":")
	return slices.Contains(terminalHosts, name) || len(argv) > 1 && argv[1] == "__pty-serve"
}

func processArgv(pid int) []string {
	argv, _ := sys.ProcessArgv(pid)
	return argv
}

func selectCallerPane(text, socket string, serverPID uint64, paneID string, ancestry []int) (callerPane, error) {
	rows := make(map[string]callerPane)
	var selected, server callerPane
	var ancestryMatch bool
	for line := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
		if line == "" {
			continue
		}
		row, ok := parseCallerPane(line)
		if !ok {
			return callerPane{}, errCaller
		}
		if server.socket == "" {
			server = row
		}
		if row.socket != server.socket || row.serverPID != server.serverPID || row.serverStart != server.serverStart {
			return callerPane{}, errCaller
		}
		if previous, duplicate := rows[row.pane]; duplicate {
			if previous != row {
				return callerPane{}, errCaller
			}
			continue
		}
		rows[row.pane] = row
		onAncestry := slices.Contains(ancestry, int(row.panePID))
		ancestryMatch = ancestryMatch || onAncestry
		if row.dead || !onAncestry || paneID != "" && row.pane != paneID ||
			serverPID != 0 && row.serverPID != serverPID || socket != "" && row.socket != socket {
			continue
		}
		if selected.pane != "" {
			return callerPane{}, errCaller
		}
		selected = row
	}
	if selected.pane == "" {
		if socket != "" && serverPID != 0 && paneID == "" && !ancestryMatch &&
			server.socket == socket && server.serverPID == serverPID {
			return callerPane{}, ErrCallerUnobserved
		}
		return callerPane{}, errCaller
	}
	return selected, nil
}

func parseCallerPane(line string) (callerPane, bool) {
	values, ok := decodeRow(line, 8)
	if !ok || !utf8.ValidString(line) || !validSocket(values[0]) || !validPane(values[3]) ||
		!decimal(values[1]) || !decimal(values[2]) || !decimal(values[4]) ||
		(values[5] != "0" && values[5] != "1") {
		return callerPane{}, false
	}
	serverPID, serverErr := strconv.ParseUint(values[1], 10, 31)
	panePID, paneErr := strconv.ParseUint(values[4], 10, 31)
	start, startErr := strconv.ParseUint(values[2], 10, 64)
	if serverErr != nil || paneErr != nil || startErr != nil || serverPID == 0 || panePID == 0 || start == 0 {
		return callerPane{}, false
	}
	return callerPane{socket: values[0], serverPID: serverPID, serverStart: values[2], pane: values[3],
		panePID: panePID, dead: values[5] == "1", serverID: values[6], marker: values[7]}, true
}
