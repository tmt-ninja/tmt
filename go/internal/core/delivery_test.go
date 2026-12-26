package core

import "testing"

func TestDeliveryProjectionPrecedence(t *testing.T) {
	const now = 20_000
	age, oldest, limit := uint64(15_000), uint64(10_000), uint64(5_000)
	idle := DeliveryActivity{Phase: DigestPhaseIdle, SinceMs: age}
	working := DeliveryActivity{Phase: DigestPhaseWorking, SinceMs: age}
	waiting := DeliveryActivity{Phase: DigestPhaseWaiting, SinceMs: age}
	tests := []struct {
		name      string
		change    func(*DeliveryFacts)
		state     string
		reason    string
		canSend   bool
		countdown bool
	}{
		{"queued", func(*DeliveryFacts) {}, "sent", "waiting_for_delivery", true, false},
		{"claimed", func(f *DeliveryFacts) { f.Wake = WakeClaimed }, "sent", "waiting_for_delivery", false, false},
		{"unavailable", func(f *DeliveryFacts) { f.Wake = WakeUnavailable }, "not_sent", "unreachable", true, false},
		{"person beats held", func(f *DeliveryFacts) {
			f.RecipientPerson, f.Hold, f.Wake = true, DeliveryHoldUnconfirmed, WakeUncertain
		}, "delivered", "waiting_for_person", false, false},
		{"final beats person", func(f *DeliveryFacts) {
			f.RecipientPerson, f.Answer = true, DeliveryFinalAnswer
		}, "answered", "answered_by_reply", false, false},
		{"held during approval", func(f *DeliveryFacts) {
			f.Hold, f.Activity = DeliveryHoldOpen, &waiting
			f.OldestHeldAtMs, f.MaxHoldMs = &oldest, &limit
		}, "batched", "held_to_save_usage", false, true},
		{"unconfirmed hold", func(f *DeliveryFacts) { f.Hold = DeliveryHoldUnconfirmed }, "unconfirmed", "handed_over", false, false},
		{"approval without hold", func(f *DeliveryFacts) { f.Activity = &waiting }, "sent", "awaiting_approval", false, false},
		{"turn underway", func(f *DeliveryFacts) {
			f.Wake, f.Activity, f.TurnStartedMs = WakeSent, &working, &age
		}, "working", "agent_working", false, false},
		{"idle ended the recorded turn", func(f *DeliveryFacts) {
			f.Wake, f.Activity, f.TurnStartedMs = WakeSent, &idle, &age
		}, "unconfirmed", "turn_ended_without_reply", false, false},
		{"old working activity", func(f *DeliveryFacts) {
			old := DeliveryActivity{Phase: DigestPhaseWorking, SinceMs: 1}
			f.Wake, f.Activity = WakeSent, &old
		}, "delivered", "reached_the_agent", false, false},
		{"talk hold beats approval", func(f *DeliveryFacts) { f.TalkHeld, f.Activity = true, &waiting },
			"batched", "held_at_talk_limit", false, false},
		{"withdrawn while it waits", func(f *DeliveryFacts) {
			f.Attempt.Withdrawal, f.Hold, f.TalkHeld = &Withdrawal{}, DeliveryHoldOpen, true
		}, "not_sent", "withdrawn", false, false},
		{"withdrawn, could not be reached", func(f *DeliveryFacts) {
			f.Attempt.Withdrawal, f.Wake = &Withdrawal{}, WakeUnavailable
		}, "not_sent", "withdrawn", false, false},
		{"withdrawn after the agent took it", func(f *DeliveryFacts) {
			f.Attempt.Withdrawal, f.Wake = &Withdrawal{}, WakeSent
		}, "delivered", "reached_the_agent", false, false},
		{"captured fold", func(f *DeliveryFacts) { f.Answer = DeliveryFoldedAnswer },
			"answered", "answered_by_folded_turn", false, false},
		{"captured reply not recorded", func(f *DeliveryFacts) { f.Answer = DeliveryReplyNotRecorded },
			"unconfirmed", "reply_not_recorded", false, false},
		{"typed, an idle agent has time left", func(f *DeliveryFacts) {
			f.Wake, f.Activity, f.Typed = WakeSent, &idle, &DeliveryTyped{AtMs: 10_000}
		}, "delivered", "reached_the_agent", false, false},
		{"typed, another turn runs", func(f *DeliveryFacts) {
			f.Wake, f.Activity, f.Typed = WakeSent, &working, &DeliveryTyped{AtMs: 10_000}
		}, "delivered", "reached_the_agent", false, false},
		{"first-party start refusal", func(f *DeliveryFacts) {
			f.Wake, f.Activity, f.RecipientStartRefusal = WakeSent, &working, "previous_session_live"
			f.RecipientName = "two words"
		}, "delivered", "session_not_bound", false, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := DeliveryFacts{
				Attempt: RequestAttempt{Status: AttemptQueued, PreparedAtMs: 2, Route: RequestRoute{Kind: RequestRouteInbox}},
				Wake:    WakeNotAttempted,
			}
			test.change(&f)
			view := ProjectDelivery(f, now)
			if view.State != test.state || view.Reason != test.reason || view.CanSendNow != test.canSend || view.ReasonText == "" {
				t.Fatalf("delivery projection = %+v", view)
			}
			if test.countdown {
				if view.LatestMs == nil || *view.LatestMs != oldest+limit || view.RemainingMs == nil || *view.RemainingMs != 0 {
					t.Fatalf("saturating held countdown = %+v", view)
				}
			} else if view.LatestMs != nil || view.RemainingMs != nil {
				t.Fatalf("unexpected countdown = %+v", view)
			}
			if view.Reason == "reply_not_recorded" &&
				view.ReasonText != "no reply recorded: the agent's turn ended, but its final could not be kept as the reply" {
				t.Fatalf("capture refusal text = %q", view.ReasonText)
			}
			// The request waits, so its wording must not say nothing was sent.
			if view.Reason == "unreachable" && view.ReasonText != "queued, the agent could not be reached" {
				t.Fatalf("unreachable text = %q", view.ReasonText)
			}
			if view.Reason == "session_not_bound" &&
				view.ReasonText != "session not bound · the old session is still running; go to it with: tmt focus -- 'two words'" {
				t.Fatalf("start refusal recovery = %q", view.ReasonText)
			}
		})
	}
}

func TestTypedTextNeedsASignFromAnIdleAgent(t *testing.T) {
	const typed = 10_000
	for _, test := range []struct {
		name      string
		phase     DigestPhase
		since     uint64
		now       uint64
		command   bool
		state     string
		reason    string
		unbound   bool
		uncertain bool
	}{
		{name: "at the limit", phase: DigestPhaseIdle, since: 5_000, now: typed + DeliverySignWindowMs, state: "delivered", reason: "reached_the_agent"},
		{name: "past the limit", phase: DigestPhaseIdle, since: 5_000, now: typed + DeliverySignWindowMs + 1, state: "unconfirmed", reason: "no_sign_of_it"},
		{name: "a day later", phase: DigestPhaseIdle, since: 5_000, now: typed + RetentionDayMs + 1, state: "unconfirmed", reason: "no_answer_recorded"},
		{name: "a command", phase: DigestPhaseIdle, since: 5_000, now: typed + DeliverySignWindowMs + 1, command: true, state: "delivered", reason: "command_sent"},
		{name: "idle only now", phase: DigestPhaseIdle, since: 60_000, now: typed + DeliverySignWindowMs + 1, state: "delivered", reason: "reached_the_agent"},
		{name: "still at work", phase: DigestPhaseWorking, since: 11_000, now: 5_000_000, state: "delivered", reason: "reached_the_agent"},
		{name: "asks for approval", phase: DigestPhaseWaiting, since: 11_000, now: 5_000_000, state: "delivered", reason: "reached_the_agent"},
		{name: "the hand-over is uncertain", phase: DigestPhaseIdle, since: 5_000, now: 5_000_000, uncertain: true, state: "unconfirmed", reason: "handed_over"},
		{name: "its session is not bound", phase: DigestPhaseIdle, since: 5_000, now: 5_000_000, unbound: true, state: "delivered", reason: "session_not_bound"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := DeliveryFacts{Attempt: RequestAttempt{Status: AttemptQueued, PreparedAtMs: 9_000, Route: RequestRoute{Kind: RequestRouteInbox}},
				Wake: WakeSent, Activity: &DeliveryActivity{Phase: test.phase, SinceMs: test.since}, Typed: &DeliveryTyped{AtMs: typed, Command: test.command}}
			if test.uncertain {
				f.Wake = WakeUncertain
			}
			if test.unbound {
				f.RecipientStartRefusal = "previous_session_live"
			}
			if view := ProjectDelivery(f, test.now); view.State != test.state || view.Reason != test.reason || view.CanSendNow || len(view.ReasonText) > 256 {
				t.Errorf("%+v, want %s %s", view, test.state, test.reason)
			}
		})
	}
}

func TestProviderCommandIsNoPath(t *testing.T) {
	for text, want := range map[string]bool{
		"/compact": true, " /compact keep the plan\nand more": true, "/tmt:lead": true, "/code-review\nnow": true,
		"/Users/ben/notes.md": false, "/etc/hosts is wrong": false, "/usr": true, "/": false, "/ compact": false, "/1": false,
		"see /compact": false, "": false, "/tmp/x": false, "/Users": false,
	} {
		if got := ProviderCommand(text); got != want {
			t.Errorf("%q is a command: %t", text, got)
		}
	}
}

// A message that waits can be sent as long as its answer is accepted. After
// that no path delivers it, and it says so, unless it is on its way already.
func TestMessageThatIsTooLateToSend(t *testing.T) {
	const sent, end = 10_000, 10_000 + ResponseAcceptanceWindowMs
	for _, test := range []struct {
		name   string
		now    uint64
		change func(*DeliveryFacts)
		reason string
	}{
		{"just before the end", end - 1, func(*DeliveryFacts) {}, "waiting_for_delivery"},
		{"at the end", end, func(*DeliveryFacts) {}, "expired"},
		{"with a later expiry of its own", end, func(f *DeliveryFacts) { f.Attempt.ExpiresAtMs = end + 1 }, "waiting_for_delivery"},
		{"held", end, func(f *DeliveryFacts) { f.Hold = DeliveryHoldOpen }, "expired"},
		{"not reached", end, func(f *DeliveryFacts) { f.Wake = WakeUnavailable }, "expired"},
		{"on its way", end, func(f *DeliveryFacts) { f.Wake = WakeClaimed }, "waiting_for_delivery"},
		{"in a checklist on its way", end, func(f *DeliveryFacts) { f.Hold = DeliveryHoldClaimed }, "waiting_for_delivery"},
		{"delivered", end, func(f *DeliveryFacts) { f.Wake = WakeSent }, "reached_the_agent"},
		{"held at the talk limit, which has its own end", end, func(f *DeliveryFacts) { f.TalkHeld = true }, "held_at_talk_limit"},
		{"an announcement, which stays in the inbox", end, func(f *DeliveryFacts) { f.Attempt.Kind = RequestKindAnnouncement }, "waiting_for_delivery"},
	} {
		f := DeliveryFacts{Wake: WakeNotAttempted, Attempt: RequestAttempt{Kind: RequestKindRequest, Status: AttemptQueued,
			PreparedAtMs: sent, ExpiresAtMs: sent + RequestMinExpiryMs, Route: RequestRoute{Kind: RequestRouteInbox}}}
		test.change(&f)
		view := ProjectDelivery(f, test.now)
		if view.Reason != test.reason || test.reason == "expired" && (view.State != "not_sent" || view.CanSendNow) {
			t.Errorf("%s: %+v, want %s", test.name, view, test.reason)
		}
	}
}
