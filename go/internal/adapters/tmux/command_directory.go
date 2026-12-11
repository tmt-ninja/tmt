//go:build darwin || linux

package tmux

import (
	"context"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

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
		"list-panes", "-a", "-f", filter, "-F", rawEndpointFormat)
	if err != nil || !utf8.ValidString(text) || text == "" {
		return "", "", err
	}
	var columns [8]string
	for i, row := range nativeLines(text) {
		projected, ok := rawEndpointBindingFields(row)
		if !ok || projected[4] != binding.PaneID || projected[7] == "" {
			return "", "", nil
		}
		// Linked appearances can have different session/window coordinates.
		// Every binding evidence field and the raw cwd must still agree.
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
