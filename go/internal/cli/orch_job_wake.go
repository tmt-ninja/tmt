package cli

import (
	"context"
	"reflect"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func (app application) jobAdvisoryWake(root home.Root, store ports.Store, waker ports.AdvisoryWaker, delay time.Duration) orchestration.JobWaker {
	app.store = store
	return func(ctx context.Context, item core.DispatchItem, wake core.OrchJobRunWake) core.WakeState {
		return withAdvisoryWakeClaim(ctx, waker, item, func(proof core.AdvisoryWakeProof) core.WakeState {
			return app.deliverJobAdvisoryWake(ctx, root, waker, item, proof, wake, delay)
		})
	}
}

func withAdvisoryWakeClaim(ctx context.Context, waker ports.AdvisoryWaker, item core.DispatchItem,
	deliver func(core.AdvisoryWakeProof) core.WakeState,
) (state core.WakeState) {
	claim, err := waker.ClaimAdvisoryWake(ctx, item.RequestID, item.RecipientID)
	if err != nil {
		return core.WakeClaimed
	}
	if claim.Proof == nil {
		return claim.State
	}
	proof := *claim.Proof
	defer func() {
		clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := waker.SettleAdvisoryWake(clean, proof, state); err != nil {
			state = core.WakeClaimed
		}
	}()
	if proof.RequestID != item.RequestID || proof.RecipientID != item.RecipientID {
		return core.WakeUnavailable
	}
	return deliver(proof)
}

func (app application) deliverJobAdvisoryWake(ctx context.Context, root home.Root, waker ports.AdvisoryWaker, item core.DispatchItem, proof core.AdvisoryWakeProof, wake core.OrchJobRunWake, delay time.Duration) core.WakeState {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second+delay)
	defer cancel()

	recipient, binding, err := app.sendNowRecipient(ctx, item.RecipientID)
	if err != nil || recipient == nil || binding == nil || binding.Server.Host != "tmux" {
		return core.WakeUnavailable
	}
	pane := ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID}
	driver, failure := app.liveDriver(ctx, *recipient, *binding, pane)
	if failure != nil {
		return core.WakeUnavailable
	}
	current, currentBinding, err := app.sendNowRecipient(ctx, item.RecipientID)
	if err != nil || current == nil || *current != *recipient || !reflect.DeepEqual(currentBinding, binding) {
		return core.WakeUnavailable
	}
	if eligible, err := waker.AdvisoryWakeEligible(ctx, proof); err != nil || !eligible || ctx.Err() != nil {
		return core.WakeUnavailable
	}

	notice := jobWakeNotice(item, wake)
	target := delivery.PasteTarget{Pane: pane, Binding: binding, Identity: *recipient}
	outcome, err := app.live.deliver(ctx, root, target,
		ports.DeliveryInput{Text: notice, BeforeSubmit: delay, Submit: driver.SubmitPlan(notice)})
	switch {
	case outcome == ports.DeliveryDelivered && err == nil:
		return core.WakeSent
	case outcome == ports.DeliveryNotStarted:
		return core.WakeUnavailable
	default:
		return core.WakeUncertain
	}
}

func jobWakeNotice(item core.DispatchItem, wake core.OrchJobRunWake) string {
	id := string(item.RequestID)
	sender := jobWakeLabel(wake.SenderName, id, 64)
	preview := jobWakeLabel(wake.Message, id, 48)
	return "▚ ◆ " + sender + " · " + preview + " · " + flavor.Binary + " x show " + id +
		" --incoming --identity " + string(item.RecipientID) + " --json"
}

func jobWakeLabel(value, id string, limit int) string {
	var out strings.Builder
	for _, r := range value {
		if limit == 0 {
			out.WriteRune('…')
			break
		}
		limit--
		if unicode.IsControl(r) || r == '\u061c' || r == '\u200e' || r == '\u200f' ||
			r >= '\u2028' && r <= '\u202e' || r >= '\u2066' && r <= '\u2069' {
			r = ' '
		}
		out.WriteRune(r)
	}
	return strings.ReplaceAll(out.String(), id, "…")
}
