//go:build darwin || linux

package tmux

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const (
	retiredOptionNamespace = "@tmux-team."
	retiredAgentOption     = retiredOptionNamespace + "agent"
	retiredBadgeOption     = retiredOptionNamespace + "badge"
	retiredBorderOption    = retiredOptionNamespace + "border"
	retiredOptionLimit     = 8192
	optionRenamePaneBudget = 3 * time.Second
)

// OptionRename is the read-only evidence for one exact retired pane marker.
type OptionRename struct {
	server        core.ServerEvidence
	pane          ports.PaneRef
	paneProcess   runtime.Incarnation
	serverProcess runtime.Incarnation
	raw           string
	badge, border *string
}

// PrepareOptionRename observes a retired marker only on the exact recorded
// tmux endpoint. A missing marker returns no proof and needs no recovery.
func (c Client) PrepareOptionRename(ctx context.Context, identity core.Identity, binding core.Binding) (*OptionRename, error) {
	server := binding.Server
	if server.Host != "tmux" || !validSocket(server.Socket) || !validPane(binding.PaneID) || binding.IdentityID != identity.ID {
		return nil, errors.New("invalid tmux binding for option rename")
	}
	ctx, cancel := context.WithTimeout(ctx, optionRenamePaneBudget)
	defer cancel()
	pane := ports.PaneRef{Server: server.Socket, PaneID: binding.PaneID}
	raw, err := c.readRetiredPaneOption(ctx, pane, retiredAgentOption)
	if err != nil || raw == nil || *raw == "" {
		return nil, err
	}
	expected := binding.Marker(identity)
	if marker := bindingMarker(*raw); marker == nil || *marker != expected {
		return nil, errors.New("retired marker does not match the stored binding")
	}
	if err := c.verifyRetiredOptionEndpoint(ctx, pane, server, binding.PanePID, expected); err != nil {
		return nil, err
	}
	starts, err := (runtime.Observer{Process: c.Process}).ObserveStarts(ctx, []int{int(server.PID), int(binding.PanePID)})
	if err != nil {
		return nil, err
	}
	serverProcess, paneProcess := starts[int(server.PID)], starts[int(binding.PanePID)]
	if !serverProcess.Valid() {
		return nil, errors.New("server incarnation unavailable during option rename")
	}
	if binding.PaneIncarnation == nil || !paneProcess.Valid() || paneProcess.Start != *binding.PaneIncarnation {
		return nil, errors.New("pane incarnation unavailable or changed during option rename")
	}
	badge, err := c.readRetiredPaneOption(ctx, pane, retiredBadgeOption)
	if err != nil {
		return nil, err
	}
	border, err := c.readRetiredPaneOption(ctx, pane, retiredBorderOption)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &OptionRename{
		server: server, pane: pane, paneProcess: paneProcess, serverProcess: serverProcess,
		raw: *raw, badge: badge, border: border,
	}, nil
}

func (c Client) verifyRetiredOptionEndpoint(ctx context.Context, pane ports.PaneRef, server core.ServerEvidence,
	pid uint64, marker core.BindingMarker,
) error {
	format := strings.ReplaceAll(rawEndpointFormat, OptionNamespace, retiredOptionNamespace)
	text, err := c.run(ctx, pane.Server, evidenceMaxBytes, nil, "display-message", "-p", "-t", pane.PaneID, format)
	if err != nil {
		return err
	}
	rows := slices.DeleteFunc(nativeLines(text), func(row string) bool { return strings.TrimSpace(row) == "" })
	if !utf8.ValidString(text) || len(rows) != 1 {
		return errors.New("invalid retired option endpoint evidence")
	}
	fields, ok := rawEndpointBindingFields(rows[0])
	if !ok {
		return errors.New("invalid retired option endpoint evidence")
	}
	seen, observed, ok := parseBindingRow(fields[:7], pane.Server)
	if !ok || seen != server || observed.ID != pane.PaneID || observed.PID != pid ||
		observed.Marker == nil || *observed.Marker != marker {
		return errors.New("retired option endpoint evidence changed")
	}
	return nil
}

func (c Client) readRetiredPaneOption(ctx context.Context, pane ports.PaneRef, name string) (*string, error) {
	value, err := c.readBadgeOption(ctx, pane, "-p", name)
	if err != nil || value == nil {
		return value, err
	}
	if len(*value) > retiredOptionLimit || !utf8.ValidString(*value) {
		return nil, errors.New("malformed option rename value")
	}
	return value, nil
}
