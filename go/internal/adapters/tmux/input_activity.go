//go:build darwin || linux

package tmux

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const inputActivitySeparator = "__TMT_FIELD_4f1c__"
const inputActivityFormat = "#{pane_id}" + inputActivitySeparator + "#{client_activity}"

// InputActivity observes real client input only on a verified binding's
// recorded tmux server. A nil age is Unknown, including loss of evidence.
func (c Client) InputActivity(ctx context.Context, identity core.Identity, binding core.Binding) (*uint64, error) {
	if binding.Server.Host != "tmux" {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	pane := ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID}
	probe, err := c.ProbeBinding(ctx, pane)
	if err != nil {
		if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
			return nil, err
		}
		return nil, nil
	}
	if evidence, _ := core.EvaluateBinding(identity, &binding, probe); evidence != core.BindingActive {
		return nil, nil
	}

	return c.readInputActivity(ctx, pane)
}

// ReplyNoticeInputActivity preserves the native host-only observation for an
// unmanaged reply notice. Known process evidence uses the ordinary verifier.
func (c Client) ReplyNoticeInputActivity(ctx context.Context, identity core.Identity, binding core.Binding) (*uint64, error) {
	if !LegacyReplyNoticeBinding(binding) {
		return c.InputActivity(ctx, identity, binding)
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	active, err := c.ObserveLegacyReplyNotice(ctx, identity, binding)
	if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
		return nil, err
	}
	if err != nil || !active {
		return nil, nil
	}
	return c.readInputActivity(ctx, ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID})
}

func (c Client) readInputActivity(ctx context.Context, pane ports.PaneRef) (*uint64, error) {
	output, err := c.run(ctx, pane.Server, evidenceMaxBytes, nil, "list-clients", "-F", inputActivityFormat)
	if err != nil {
		if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
			return nil, err
		}
		return nil, nil
	}
	return parseInputActivity(output, pane.PaneID, time.Now()), nil
}

func parseInputActivity(output, pane string, now time.Time) *uint64 {
	if now.Unix() < 0 || now.UnixMilli() < 0 {
		return nil
	}
	var latest uint64
	for line := range strings.SplitAfterSeq(output, "\n") {
		if text, terminated := strings.CutSuffix(line, "\n"); terminated {
			line = strings.TrimSuffix(text, "\r")
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		current, raw, ok := strings.Cut(line, inputActivitySeparator)
		if !ok || !validPane(current) {
			return nil
		}
		if current != pane {
			continue
		}
		seconds, err := strconv.ParseUint(raw, 10, 64)
		if err != nil || !decimal(raw) || seconds == 0 || seconds > uint64(now.Unix()) {
			return nil
		}
		latest = max(latest, seconds)
	}
	if latest == 0 || latest > (math.MaxUint64-999)/1000 {
		return nil
	}
	// tmux rounds activity down to whole seconds. Use the last possible
	// millisecond so rounding cannot prematurely satisfy a quiet period.
	nowMs := uint64(now.UnixMilli())
	activityMs := latest*1000 + 999
	elapsed := nowMs - min(nowMs, activityMs)
	return &elapsed
}
