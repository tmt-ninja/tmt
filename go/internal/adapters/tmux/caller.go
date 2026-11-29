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

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var errCaller = errors.New("caller pane evidence is unavailable")
var callerFormat = fields("socket_path", "pid", "start_time", "pane_id", "pane_pid", "pane_dead", ServerIDOption, AgentOption)

type callerPane struct {
	socket, serverID, serverStart, pane, marker string
	serverPID, panePID                          uint64
	dead                                        bool
}

// DiscoverCaller verifies a complete claim directly. For partial evidence it
// admits one pane in the caller's ancestry on the single selected server.
// Neither path requires or initializes tmux metadata.
func (c Client) DiscoverCaller(ctx context.Context, socket string, serverPID uint64, paneID string, processID int) (PaneSnapshot, error) {
	if paneID != "" && !validPane(paneID) || serverPID > math.MaxInt32 ||
		(socket == "") != (serverPID == 0) || socket != "" && (!validSocket(socket) || !utf8.ValidString(socket)) {
		return PaneSnapshot{}, errCaller
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	observer := runtime.Observer{Process: c.Process}
	var selected callerPane
	if socket != "" && paneID != "" {
		text, err := c.run(ctx, socket, 4096, nil, "display-message", "-p", "-t", paneID, callerFormat)
		if err != nil {
			return PaneSnapshot{}, err
		}
		var ok bool
		selected, ok = parseCallerPane(strings.TrimSuffix(text, "\n"))
		if !ok || selected.socket != socket || selected.serverPID != serverPID || selected.pane != paneID || selected.dead {
			return PaneSnapshot{}, errCaller
		}
	} else {
		ancestry, err := observer.CallerAncestry(ctx, processID)
		if err != nil {
			return PaneSnapshot{}, err
		}
		defaultSocket := socket == ""
		if defaultSocket {
			base := os.Getenv("TMUX_TMPDIR")
			if base == "" {
				base = "/tmp"
			}
			socket = filepath.Join(base, "tmux-"+strconv.Itoa(os.Getuid()), "default")
		}
		text, err := c.run(ctx, socket, 64*1024, nil, "list-panes", "-a", "-F", callerFormat)
		if err != nil {
			return PaneSnapshot{}, err
		}
		selected, err = selectCallerPane(text, socket, serverPID, paneID, ancestry, defaultSocket)
		if err != nil {
			return PaneSnapshot{}, err
		}
	}

	starts, err := observer.ObserveStarts(ctx, []int{int(selected.serverPID), int(selected.panePID)})
	if err != nil {
		return PaneSnapshot{}, err
	}
	serverStart, paneStart := starts[int(selected.serverPID)].Start, starts[int(selected.panePID)].Start
	if serverStart == "" || paneStart == "" || ctx.Err() != nil {
		return PaneSnapshot{}, errCaller
	}
	return PaneSnapshot{
		Pane:          ports.PaneRef{Server: selected.socket, PaneID: selected.pane},
		Server:        core.ServerEvidence{Host: "tmux", ID: selected.serverID, Socket: selected.socket, PID: selected.serverPID, StartTime: selected.serverStart},
		ServerProcess: core.ProcessIncarnation{PID: selected.serverPID, StartIdentity: serverStart},
		Process:       core.ProcessIncarnation{PID: selected.panePID, StartIdentity: paneStart},
		Marker:        bindingMarker(selected.marker),
	}, nil
}

func selectCallerPane(text, socket string, serverPID uint64, paneID string, ancestry []int, useDefault bool) (callerPane, error) {
	rows := make(map[string]callerPane)
	var selected callerPane
	for line := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
		if line == "" {
			continue
		}
		row, ok := parseCallerPane(line)
		if !ok {
			return callerPane{}, errCaller
		}
		if previous, duplicate := rows[row.pane]; duplicate {
			if previous != row {
				return callerPane{}, errCaller
			}
			continue
		}
		rows[row.pane] = row
		if row.dead || !slices.Contains(ancestry, int(row.panePID)) || paneID != "" && row.pane != paneID ||
			serverPID != 0 && row.serverPID != serverPID || !callerSocketMatches(socket, row.socket, useDefault) {
			continue
		}
		if selected.pane != "" {
			return callerPane{}, errCaller
		}
		selected = row
	}
	if selected.pane == "" {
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

func callerSocketMatches(expected, actual string, useDefault bool) bool {
	if expected == actual {
		return true
	}
	if !useDefault {
		return false
	}
	// macOS can report /private/tmp for the default socket reached via
	// /tmp. Resolve only aliases of the selected default.
	a, errA := filepath.EvalSymlinks(expected)
	b, errB := filepath.EvalSymlinks(actual)
	return errA == nil && errB == nil && a == b
}
