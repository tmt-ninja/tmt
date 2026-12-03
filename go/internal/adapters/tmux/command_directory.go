//go:build darwin || linux

package tmux

import (
	"context"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

var commandDirectoryFormat = strings.Join([]string{
	rawFields(ServerIDOption, "socket_path", "pid", "start_time", "pane_id"),
	"#{session_name}:#{window_index}.#{pane_index}",
	rawFields("pane_current_path", "pane_current_command", "pane_pid", "session_attached",
		"session_name", "window_index", AgentOption),
}, workspaceSessionSeparator)

// ObserveCommandDirectory reads the complete cwd from the verified pane row,
// without applying discovery's display truncation or initializing any marker.
func (c Client) ObserveCommandDirectory(ctx context.Context, identity core.Identity, binding core.Binding) (cwd, start string, err error) {
	server := binding.Server
	if server.Host != "tmux" || !validSocket(server.Socket) || !validPane(binding.PaneID) {
		return "", "", nil
	}
	// A separator in cwd can shift the raw fields. Reject it at the source
	// even when the shifted columns would happen to look like evidence.
	filter := "#{&&:" + formatEqual("pane_id", binding.PaneID) +
		",#{==:0,#{m:*" + workspaceSessionSeparator + "*,#{pane_current_path}}}}"
	text, err := c.run(ctx, server.Socket, evidenceMaxBytes, nil,
		"list-panes", "-a", "-f", filter, "-F", commandDirectoryFormat)
	if err != nil || !utf8.ValidString(text) || text == "" {
		return "", "", err
	}
	var columns [8]string
	for i, row := range nativeLines(text) {
		raw := strings.SplitN(row, workspaceSessionSeparator, 13)
		if len(raw) != 13 || raw[4] != binding.PaneID || raw[6] == "" {
			return "", "", nil
		}
		window, err := strconv.ParseUint(raw[11], 10, 53)
		if !decimal(raw[11]) || err != nil || !core.ValidJSSafeInteger(window) {
			return "", "", nil
		}
		// Linked appearances can have different session/window coordinates.
		// Every binding evidence field and the raw cwd must still agree.
		projected := [8]string{raw[1], raw[0], raw[2], raw[3], raw[4], raw[8], raw[12], raw[6]}
		if i > 0 && projected != columns {
			return "", "", nil
		}
		columns = projected
	}
	seenServer, pane, ok := parseBindingRow(columns[:7], server.Socket)
	if !ok || seenServer != server {
		return "", "", nil
	}
	observed, err := (runtime.Observer{Process: c.Process}).ObserveStarts(ctx, []int{int(pane.PID)})
	if err != nil {
		return "", "", err
	}
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	incarnation := observed[int(pane.PID)]
	if incarnation.Valid() {
		pane.Incarnation = &incarnation.Start
	}
	probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: seenServer, Panes: []core.PaneObservation{pane}}
	if evidence, _ := core.EvaluateBinding(identity, &binding, probe); evidence != core.BindingActive {
		return "", "", nil
	}
	return columns[7], incarnation.Start, nil
}
