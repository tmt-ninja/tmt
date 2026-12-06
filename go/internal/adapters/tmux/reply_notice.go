//go:build darwin || linux

package tmux

import (
	"context"
	"slices"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// LegacyReplyNoticeBinding reports whether a notice can use host-only evidence.
// A recorded pane incarnation or managed runtime stays on the strict path.
func LegacyReplyNoticeBinding(binding core.Binding) bool {
	session := binding.Session
	return binding.Server.Host == "tmux" && binding.PaneIncarnation == nil &&
		session.RuntimeState == "unknown" && session.Runtime == nil &&
		session.LaunchOwner == nil && session.PlainProgram == nil
}

// ObserveLegacyReplyNotice re-proves an unmanaged notice target from tmux's
// exact recorded endpoint and marker without guessing a pane process start.
func (c Client) ObserveLegacyReplyNotice(ctx context.Context, identity core.Identity, binding core.Binding) (bool, error) {
	if !LegacyReplyNoticeBinding(binding) || !validSocket(binding.Server.Socket) || !validPane(binding.PaneID) {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	output, err := c.run(ctx, binding.Server.Socket, evidenceMaxBytes, nil,
		"list-panes", "-a", "-f", formatEqual("pane_id", binding.PaneID), "-F", rawEndpointFormat)
	if err != nil {
		return false, err
	}
	probe := decodeReplyNoticeEndpoint(output, binding)
	state, _ := core.EvaluateBinding(identity, &binding, probe)
	return state == core.BindingActive && ctx.Err() == nil, nil
}

func decodeReplyNoticeEndpoint(output string, binding core.Binding) core.EndpointProbe {
	if !utf8.ValidString(output) {
		return core.EndpointProbe{}
	}
	var selected [8]string
	for i, line := range nativeLines(output) {
		fields, ok := rawEndpointBindingFields(line)
		if !ok || fields[4] != binding.PaneID || i != 0 && !slices.Equal(fields[:7], selected[:7]) {
			return core.EndpointProbe{}
		}
		selected = fields
	}
	serverPID, serverErr := strconv.ParseUint(selected[2], 10, 31)
	panePID, paneErr := strconv.ParseUint(selected[5], 10, 31)
	if selected[0] != binding.Server.Socket || !serverID(selected[1]) || selected[3] == "" ||
		!decimal(selected[2]) || serverErr != nil || serverPID == 0 ||
		!decimal(selected[5]) || paneErr != nil || panePID == 0 {
		return core.EndpointProbe{}
	}
	return core.EndpointProbe{
		State: core.EndpointProbeLive,
		Server: core.ServerEvidence{
			Host: "tmux", Socket: selected[0], ID: selected[1], PID: serverPID, StartTime: selected[3],
		},
		Panes: []core.PaneObservation{{
			ID: selected[4], PID: panePID, Marker: bindingMarker(selected[6]), MarkerEmpty: selected[6] == "",
		}},
	}
}
