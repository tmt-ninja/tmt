//go:build darwin || linux

package tmux

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const (
	BadgeOption      = OptionNamespace + "badge"
	badgeBorderOwner = OptionNamespace + "border"
	badgeBorder      = "pane-border-format"
	badgeBorderPart  = "#{?" + BadgeOption + ", [#{" + BadgeOption + "}],}"
)

// RefreshBindingBadge shows or hides the badge only on the verified bound pane.
func (c Client) RefreshBindingBadge(ctx context.Context, binding core.Binding, identity core.Identity, enabled, hint bool) (bool, error) {
	return c.updateBindingBadge(ctx, binding, identity, badgeUpdate{enabled: enabled, hint: hint})
}

// ClearBindingBadge cleans up after an ended binding, when its marker may already
// have been cleared. A replacement marker and user-owned border remain untouched.
func (c Client) ClearBindingBadge(ctx context.Context, binding core.Binding, identity core.Identity) error {
	_, err := c.updateBindingBadge(ctx, binding, identity, badgeUpdate{ended: true})
	return err
}

type badgeUpdate struct {
	enabled, ended, hint bool
}

func (c Client) updateBindingBadge(ctx context.Context, binding core.Binding, identity core.Identity, update badgeUpdate) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	document, raw, err := c.bindingDocument(ctx, binding, identity)
	if err != nil || document == nil || !update.ended && bindingMarker(raw) == nil {
		return false, badgeCleanupError(err)
	}
	pane := ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID}
	condition := bindingCondition(binding, raw)
	// Native binding.rs refresh_pane_cosmetics: one plain set-option for the
	// badge after the marker check, so a refused write stops the border too.
	args := []string{"set-option", "-p", "-t", pane.PaneID, BadgeOption}
	if update.enabled {
		args = append(args, bindingBadgeLabel(string(identity.Name), binding.Session.RuntimeState))
	} else {
		args = []string{"set-option", "-p", "-u", "-t", pane.PaneID, BadgeOption}
	}
	if _, err := c.run(ctx, pane.Server, 1024, nil, args...); err != nil {
		return false, badgeCleanupError(err)
	}
	if err := c.updateBadgeBorder(ctx, pane, condition, update.enabled); err != nil {
		return false, badgeCleanupError(err)
	}
	if !update.enabled || !update.hint {
		return false, nil
	}
	status, err := c.readBadgeOption(ctx, pane, "-wA", "pane-border-status")
	return err == nil && status != nil && *status == "off", badgeCleanupError(err)
}

func badgeCleanupError(err error) error {
	if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
		return err
	}
	// A cosmetic timeout or unavailable endpoint does not undo the binding.
	return nil
}

func (c Client) updateBadgeBorder(ctx context.Context, pane ports.PaneRef, condition string, enabled bool) error {
	target := " -t " + pane.PaneID + " "
	local, err := c.readBadgeOption(ctx, pane, "-p", badgeBorder)
	if err != nil {
		return err
	}
	if !enabled {
		owner, err := c.readBadgeOption(ctx, pane, "-p", badgeBorderOwner)
		if err != nil || owner == nil || local == nil || *owner != *local || !strings.HasPrefix(*owner, badgeBorderPart) {
			return err
		}
		exact := andFormats(condition, formatEqual(badgeBorder, *local), formatEqual(badgeBorderOwner, *owner))
		_, err = c.writeBadgeOptions(ctx, pane, exact, "set-option -p -u"+target+badgeBorder+
			" ; set-option -p -u"+target+badgeBorderOwner)
		return err
	}
	// Any explicit pane border, including an empty override, belongs to its owner.
	if local != nil {
		return nil
	}
	inherited, err := c.readBadgeOption(ctx, pane, "-pA", badgeBorder)
	if err != nil || inherited == nil || strings.Contains(*inherited, BadgeOption) {
		return err
	}
	// Native border.rs set_border_option: -o refuses a local override made
	// since the read; ownership is published only after the format write.
	format := badgeBorderPart + *inherited
	if _, err := c.run(ctx, pane.Server, 1024, nil, "set-option", "-p", "-o", "-t", pane.PaneID, badgeBorder, format); err != nil {
		return err
	}
	_, err = c.run(ctx, pane.Server, 1024, nil, "set-option", "-p", "-t", pane.PaneID, badgeBorderOwner, format)
	return err
}

func (c Client) readBadgeOption(ctx context.Context, pane ports.PaneRef, scope, option string) (*string, error) {
	out, err := c.run(ctx, pane.Server, bindingOptionLimit, nil, "show-options", scope, "-qv", "-t", pane.PaneID, option)
	if err != nil || out == "" {
		return nil, err
	}
	value, ok := strings.CutSuffix(out, "\n")
	if !ok {
		return nil, errors.New("malformed pane option output")
	}
	return &value, nil
}

func (c Client) writeBadgeOptions(ctx context.Context, pane ports.PaneRef, condition, command string) (bool, error) {
	const refused = "TMT_GO_BADGE_REFUSED"
	out, err := c.run(ctx, pane.Server, 1024, nil, "if-shell", "-F", "-t", pane.PaneID,
		condition, command, "display-message -p "+refused)
	return err == nil && strings.TrimSpace(out) != refused, err
}

func bindingBadgeLabel(name, runtimeState string) string {
	var label strings.Builder
	count := 0
	for _, ch := range name {
		if count == 48 {
			label.WriteRune('…')
			break
		}
		switch {
		case ch == '#':
			label.WriteRune('＃')
		case unicode.IsControl(ch):
			label.WriteByte(' ')
		default:
			label.WriteRune(ch)
		}
		count++
	}
	label.WriteString(" (tmt)")
	switch runtimeState {
	case "running":
		return "#[push-default]#[fg=green]●#[default]#[pop-default] " + label.String()
	case "ended":
		return "#[push-default]#[dim]○ " + label.String() + "#[default]#[pop-default]"
	default:
		return label.String()
	}
}
