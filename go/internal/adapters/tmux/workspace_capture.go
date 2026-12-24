package tmux

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const workspaceCommandOption = flavor.OptionNamespace + "workspace-command"

var errWorkspaceTopology = errors.New("tmux workspace topology is incomplete or ambiguous")

// workspaceTopologyFormat is native tmux/workspace.rs capture: the raw
// formats joined by the field separator. Values are not escaped, so a value
// holding a newline or the separator breaks its row and refuses the capture.
var workspaceTopologyFormat = rawFields(
	ServerIDOption, "socket_path", "pid", "start_time",
	"session_id", "session_name", "window_id", "window_index", "window_active",
	"window_name", "window_layout", "window_visible_layout", "window_width", "window_height",
	"pane_id", "pane_index", "pane_active", "pane_left", "pane_top", "pane_width", "pane_height",
	"pane_current_path", "pane_pid", AgentOption, workspaceCommandOption, "pane_tty", workspacePaneOption,
)

func rawFields(names ...string) string {
	formats := make([]string, len(names))
	for i, name := range names {
		formats[i] = "#{" + name + "}"
	}
	return strings.Join(formats, workspaceSessionSeparator)
}

// nativeLines is Rust str::lines: split on newline, drop one trailing empty
// line and strip a carriage return before each newline.
func nativeLines(text string) []string {
	lines := strings.Split(text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	for i, line := range lines {
		lines[i] = strings.TrimSuffix(line, "\r")
	}
	return lines
}

type WorkspaceTopology struct {
	Server core.ServerEvidence
	Rows   []WorkspaceTopologyRow
}

// WorkspaceTopologyRow reports a window link and one historical pane in it.
// The caller can compare repeated rows for windows linked by several sessions.
type WorkspaceTopologyRow struct {
	SessionID, SessionName         string
	WindowID, WindowName           string
	Layout, VisibleLayout          string
	WindowIndex                    uint64
	WindowActive                   bool
	WindowWidth, WindowHeight      uint64
	Pane                           core.PaneObservation
	PaneIndex                      uint64
	PaneActive                     bool
	Left, Top, Width, Height       uint64
	CWD, BindingJSON, Command, TTY string
	// StandsFor is the saved pane that a restore opened this one for.
	StandsFor string
}

// WorkspaceTopology observes topology on one exact socket with no server writes.
// Process incarnations and any storage annotation are separate observations.
func (c Client) WorkspaceTopology(ctx context.Context, socket string) (WorkspaceTopology, error) {
	text, err := c.run(ctx, socket, 1024*1024, nil, "list-panes", "-a", "-F", workspaceTopologyFormat)
	if err != nil {
		return WorkspaceTopology{}, err
	}
	topology, err := parseWorkspaceTopology(text, socket)
	if err != nil {
		return WorkspaceTopology{}, err
	}
	topology.Rows, err = sessionsOnly(ctx, c, socket, topology.Rows, func(row *WorkspaceTopologyRow) (*string, string) {
		return &row.SessionName, row.WindowID
	})
	if err != nil {
		return WorkspaceTopology{}, err
	}
	return topology, nil
}

// WorkspacePaneTTY reads the terminal of one explicit pane.
func (c Client) WorkspacePaneTTY(ctx context.Context, pane ports.PaneRef) (string, error) {
	if !validPane(pane.PaneID) {
		return "", errWorkspaceTopology
	}
	text, err := c.run(ctx, pane.Server, 4096, nil, "display-message", "-p", "-t", pane.PaneID, "#{pane_tty}")
	if err != nil {
		return "", err
	}
	tty := strings.TrimSuffix(text, "\n")
	if !strings.HasPrefix(tty, "/dev/") || strings.ContainsAny(tty, "\r\n\x00") {
		return "", errWorkspaceTopology
	}
	return tty, nil
}

// SetWorkspaceCommand publishes an advisory marker on the explicit pane.
func (c Client) SetWorkspaceCommand(ctx context.Context, pane ports.PaneRef, marker string) error {
	if !validPane(pane.PaneID) || !validWorkspaceCommandMarker(marker) {
		return errWorkspaceTopology
	}
	_, err := c.run(ctx, pane.Server, 4096, nil, "set-option", "-p", "-t", pane.PaneID, workspaceCommandOption, marker)
	return err
}

// ClearWorkspaceCommand compares and clears only the marker this exec wrote.
func (c Client) ClearWorkspaceCommand(ctx context.Context, pane ports.PaneRef, expected string) error {
	if !validPane(pane.PaneID) || !validWorkspaceCommandMarker(expected) {
		return errWorkspaceTopology
	}
	condition := formatEqual(workspaceCommandOption, expected)
	clear := "set-option -pu -t " + pane.PaneID + " " + workspaceCommandOption
	_, err := c.run(ctx, pane.Server, 4096, nil, "if-shell", "-F", "-t", pane.PaneID, condition, clear)
	return err
}

func validWorkspaceCommandMarker(value string) bool {
	return len(value) > 0 && len(value) <= 48*1024 && !strings.ContainsFunc(value, func(r rune) bool {
		return !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_')
	})
}

func parseWorkspaceTopology(text, socket string) (WorkspaceTopology, error) {
	var result WorkspaceTopology
	if !utf8.ValidString(text) || text == "" {
		return result, errWorkspaceTopology
	}
	var server []string
	for _, line := range nativeLines(text) {
		row := strings.Split(line, workspaceSessionSeparator)
		if len(row) != 27 {
			return WorkspaceTopology{}, errWorkspaceTopology
		}
		if server == nil {
			pid, err := strconv.ParseUint(row[2], 10, 31)
			clock, clockErr := strconv.ParseUint(row[3], 10, 64)
			if row[1] != socket || (row[0] != "" && !serverID(row[0])) ||
				!decimal(row[2]) || !decimal(row[3]) || err != nil || clockErr != nil || pid == 0 || clock == 0 {
				return WorkspaceTopology{}, errWorkspaceTopology
			}
			server = row[:4]
			result.Server = core.ServerEvidence{Host: "tmux", ID: row[0], Socket: socket, PID: pid, StartTime: row[3]}
		} else {
			for i, value := range server {
				if row[i] != value {
					return WorkspaceTopology{}, errWorkspaceTopology
				}
			}
		}
		parsed, err := parseWorkspaceTopologyRow(row)
		if err != nil {
			return WorkspaceTopology{}, err
		}
		result.Rows = append(result.Rows, parsed)
	}
	return result, nil
}

func parseWorkspaceTopologyRow(row []string) (WorkspaceTopologyRow, error) {
	if !workspaceTopologyID(row[4], '$') || !workspaceTopologyID(row[6], '@') || !validPane(row[14]) ||
		!workspaceTopologyFlag(row[8]) || !workspaceTopologyFlag(row[16]) {
		return WorkspaceTopologyRow{}, errWorkspaceTopology
	}
	var number [9]uint64
	for i, field := range [...]int{7, 12, 13, 15, 17, 18, 19, 20, 22} {
		value, err := strconv.ParseUint(row[field], 10, 64)
		if err != nil || !decimal(row[field]) || !core.ValidJSSafeInteger(value) {
			return WorkspaceTopologyRow{}, errWorkspaceTopology
		}
		number[i] = value
	}
	if number[8] == 0 || number[8] > 1<<31-1 {
		return WorkspaceTopologyRow{}, errWorkspaceTopology
	}
	return WorkspaceTopologyRow{
		SessionID: row[4], SessionName: row[5], WindowID: row[6], WindowName: row[9],
		Layout: row[10], VisibleLayout: row[11], WindowIndex: number[0], WindowActive: row[8] == "1",
		WindowWidth: number[1], WindowHeight: number[2],
		Pane:      core.PaneObservation{ID: row[14], PID: number[8], Marker: bindingMarker(row[23])},
		PaneIndex: number[3], PaneActive: row[16] == "1",
		Left: number[4], Top: number[5], Width: number[6], Height: number[7],
		CWD: row[21], BindingJSON: row[23], Command: row[24], TTY: row[25], StandsFor: row[26],
	}, nil
}

func workspaceTopologyID(value string, prefix byte) bool {
	return len(value) > 1 && value[0] == prefix && decimal(value[1:])
}

func workspaceTopologyFlag(value string) bool {
	return value == "0" || value == "1"
}
