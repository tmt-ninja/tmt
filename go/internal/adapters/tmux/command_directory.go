//go:build darwin || linux

package tmux

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

var commandDirectoryFormat = bindingFormat + "\t" + fields("pane_current_path")

// ObserveCommandDirectory reads the complete cwd from the verified pane row,
// without applying discovery's display truncation or initializing any marker.
func (c Client) ObserveCommandDirectory(ctx context.Context, identity core.Identity, binding core.Binding) (cwd, start string, err error) {
	server := binding.Server
	if server.Host != "tmux" || !validSocket(server.Socket) || !validPane(binding.PaneID) {
		return "", "", nil
	}
	filter := formatEqual("pane_id", binding.PaneID)
	text, err := c.run(ctx, server.Socket, evidenceMaxBytes, nil,
		"list-panes", "-a", "-f", filter, "-F", commandDirectoryFormat)
	if err != nil || !utf8.ValidString(text) || text == "" {
		return "", "", err
	}
	var exactRow string
	for row := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
		if row == "" || exactRow != "" && row != exactRow {
			return "", "", nil
		}
		exactRow = row
	}
	columns, ok := decodeRow(exactRow, 8)
	if !ok || columns[4] != binding.PaneID {
		return "", "", nil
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
