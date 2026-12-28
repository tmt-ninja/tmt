package cli

import (
	"context"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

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
		} else if state == core.WakeQuestion {
			state = core.WakeUnavailable
		}
	}()
	if proof.RequestID != item.RequestID || proof.RecipientID != item.RecipientID {
		return core.WakeUnavailable
	}
	return deliver(proof)
}

func jobWakeNotice(item core.DispatchItem, wake core.DirectDispatchWake) string {
	id := string(item.RequestID)
	sender := output.MemberLabel(jobWakeLabel(wake.SenderName, id, 64))
	const limit = 48
	preview := output.HeaderField(jobWakeLabel(wake.Message, id, limit))
	if output.RemotePrefix(wake.RemoteDevice) != "" {
		// Measure before escaping, retaining the preview's character budget.
		const start = "[remote: "
		label := wake.RemoteDevice
		room := limit - len(start)
		preview = start + output.DeviceLabel(jobWakeLabel(label, id, room))
		if n := utf8.RuneCountInString(label); n <= room {
			preview += output.HeaderField(jobWakeLabel("] "+wake.Message, id, room-n))
		}
	}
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
	return output.EscapeFrameText(strings.ReplaceAll(out.String(), id, "…"))
}
