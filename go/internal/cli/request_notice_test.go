package cli

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type immediateNoticeFixture struct {
	ports.RequestService
	ports.RequestNoticeService
	ports.ReplyNoticeBatchStore
	admit  func() core.ReplyNoticeAdmission
	settle func(core.WakeState)
}

func (f immediateNoticeFixture) DivertClaimedHint(context.Context, core.OriginatorHint) (core.ReplyNoticeAdmission, error) {
	return f.admit(), nil
}

func (immediateNoticeFixture) ReadNoticeContext(context.Context, core.RequestID, bool) (*core.NoticeContext, error) {
	return nil, nil
}

func (f immediateNoticeFixture) SettleHint(_ context.Context, _ core.OriginatorHint, state core.WakeState) error {
	f.settle(state)
	return nil
}

// Native delivery::notify rechecks Digest before input. A possible channel
// handoff must settle uncertain with no host fallback.
func TestNoticeFinalDigestFoldAndChannelOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name      string
		outcome   channel.SendOutcome
		held      bool
		want      core.WakeState
		wantSteps []string
	}{
		{"late Digest hold", channel.SendUnsupported, true, core.WakeUnavailable, []string{"admit", "admit"}},
		{"denial", channel.SendDenied, false, core.WakeUnavailable, []string{"admit", "admit", "channel", "settle"}},
		{"unacknowledged", channel.SendUnacknowledged, false, core.WakeUncertain, []string{"admit", "admit", "channel", "settle"}},
		{"unsupported", channel.SendUnsupported, false, core.WakeSent, []string{"admit", "admit", "channel", "paste", "settle"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			identities, originator, _ := requestIdentitiesFixture()
			binding := core.Binding{IdentityID: originator.ID, ID: "binding", PaneID: "%2",
				Server:  core.ServerEvidence{Host: "tmux", Socket: "/private/tmp/notice-fixture"},
				Session: core.BindingSessionState{RuntimeState: "unknown"},
			}
			hint := core.OriginatorHint{
				RequestID: "req_11111111-0000-4000-8000-000000000000", OriginatorID: originator.ID,
				Kind: core.HintTimeout, TimeoutMs: 1000,
			}
			wantText := "▚ … recipient · no reply yet · 1s · " + flavor.Binary + " result " + string(hint.RequestID)
			var steps []string
			app := application{
				store: callerTestStore{tx: callerTestTx{
					identityTxFake: identityTxFake{records: identities.records}, bindings: callerBindingRepo{row: binding},
				}},
				requests: immediateNoticeFixture{
					admit: func() core.ReplyNoticeAdmission {
						steps = append(steps, "admit")
						if len(steps) == 2 && tc.held {
							return core.ReplyNoticeHeld
						}
						return core.ReplyNoticeAdmitted
					},
					settle: func(state core.WakeState) {
						steps = append(steps, "settle")
						if state != tc.want {
							t.Fatalf("settled %q, want %q", state, tc.want)
						}
					},
				},
				live: liveTalkHost{
					codexSend: func(_ context.Context, _ home.Root, target delivery.PasteTarget, text string) channel.SendResult {
						steps = append(steps, "channel")
						if target.Binding == nil || target.Binding.ID != binding.ID || text != wantText {
							t.Fatalf("unexpected channel notice %q to %+v", text, target)
						}
						return channel.SendResult{Outcome: tc.outcome}
					},
					deliver: func(_ context.Context, _ home.Root, target delivery.PasteTarget, input ports.DeliveryInput) (talkPaste, error) {
						steps = append(steps, "paste")
						if target.Pane.PaneID != binding.PaneID || input.Text != wantText ||
							strings.Contains(input.Text, "tmt-reply") || input.BeforeSubmit != 500*time.Millisecond {
							t.Fatalf("unexpected guarded input %+v", input)
						}
						return talkPaste{Outcome: ports.DeliveryDelivered}, nil
					},
				},
			}
			if outcome := app.notifyClaimedHint(t.Context(), home.Root{}, &hint, nil); outcome != string(tc.want) ||
				!slices.Equal(steps, tc.wantSteps) {
				t.Fatalf("outcome %q, steps %v, want %q and %v", outcome, steps, tc.want, tc.wantSteps)
			}
		})
	}
}

func TestOnlyGeneratedNoticeLogNamesQualifyForPruning(t *testing.T) {
	const reply = "64d94ad6-3665-4315-b6a6-7553b05c83b0"
	const observer = "req_4322708e-2007-4010-bac4-3c0aeeba5851"
	for _, test := range []struct {
		name     string
		observer bool
		want     bool
	}{
		{reply + ".log", false, true},
		{reply, false, false},
		{reply + ".log.bak", false, false},
		{"../64d94ad6-3665-4315-b6a6-7553b05c83b.log", false, false},
		{"notes.log", false, false},
		{observer + ".log", true, true},
		{"4322708e-2007-4010-bac4-3c0aeeba5851.log", true, false},
		{observer, true, false},
		{"req_../../4322708e-2007-4010-bac4-3c0aeeb.log", true, false},
		{"req_short.log", true, false},
		{"ABCDEF0100-ABCDEF0100-ABCDEF0100-ABC.log", false, true},
	} {
		if got := generatedNoticeLogName(test.name, test.observer); got != test.want {
			t.Errorf("generatedNoticeLogName(%q, %v) = %v, want %v", test.name, test.observer, got, test.want)
		}
	}
}
