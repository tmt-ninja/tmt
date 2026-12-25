package core

import (
	"math"
	"strings"
	"unicode"
)

const (
	DeliveryTurnWindowMs = 21_600_000
	DeliveryBindWindowMs = 600_000
	// DeliverySignWindowMs is how long an idle agent has to show that it took a
	// typed text. Too short a time makes a person send the same text twice.
	DeliverySignWindowMs = 60_000
)

type DeliveryHold uint8

const (
	DeliveryHoldNone DeliveryHold = iota
	DeliveryHoldOpen
	DeliveryHoldClaimed
	DeliveryHoldDelivered
	DeliveryHoldUnconfirmed
)

type DeliveryAnswer uint8

const (
	DeliveryNoAnswer DeliveryAnswer = iota
	DeliveryFinalAnswer
	DeliveryTurnAnswer
	DeliveryFoldedAnswer
	DeliveryTurnNoAnswer
	DeliveryNoTurnStarted
	DeliveryReplyNotRecorded
)

type DeliveryActivity struct {
	Phase   DigestPhase
	SinceMs uint64
}

// DeliveryFacts are observed within one storage snapshot.
type DeliveryFacts struct {
	Attempt               RequestAttempt
	Wake                  WakeState
	Hold                  DeliveryHold
	HeldAtMs              uint64
	OldestHeldAtMs        *uint64
	MaxHoldMs             *uint64
	RecipientPerson       bool
	RecipientName         string
	RecipientStartRefusal string
	RecipientRecovery     string
	Activity              *DeliveryActivity
	TurnStartedMs         *uint64
	TurnEnded             bool
	TalkHeld              bool
	Answer                DeliveryAnswer
	Typed                 *DeliveryTyped
}

// DeliveryTyped is a person's text in the terminal of an agent that reports each
// prompt it takes, and that has not reported this one.
type DeliveryTyped struct {
	AtMs    uint64
	Command bool
}

// ProviderCommand reports whether a text calls a command of the agent's own,
// such as /compact. A path is not a command.
func ProviderCommand(text string) bool {
	word, _, _ := strings.Cut(strings.TrimSpace(text), " ")
	word, _, _ = strings.Cut(word, "\n")
	name, slash := strings.CutPrefix(word, "/")
	return slash && name != "" && name[0] >= 'a' && name[0] <= 'z' && !strings.ContainsFunc(name, func(c rune) bool {
		return (c < 'a' || c > 'z') && (c < '0' || c > '9') && !strings.ContainsRune("-_:", c)
	})
}

func deliveryState(state, reason, text string) DeliveryView {
	return DeliveryView{State: state, Reason: reason, ReasonText: text}
}

type deliveryHandover uint8

const (
	handoverWaiting deliveryHandover = iota
	handoverInFlight
	handoverReached
	handoverUncertain
	handoverUnreachable
	handoverRefused
)

func (f DeliveryFacts) handover() deliveryHandover {
	if f.Attempt.Route.Kind == RequestRouteInbox {
		switch f.Wake {
		case WakeClaimed:
			return handoverInFlight
		case WakeSent:
			return handoverReached
		case WakeUnavailable:
			return handoverUnreachable
		case WakeUncertain:
			return handoverUncertain
		default:
			return handoverWaiting
		}
	}
	switch f.Attempt.Status {
	case AttemptSent:
		return handoverReached
	case AttemptUncertain:
		return handoverUncertain
	case AttemptDefinitelyFailed:
		return handoverRefused
	default:
		return handoverWaiting
	}
}

// ProjectDelivery gives X, inbox, job and send-now callers one delivery rule.
func ProjectDelivery(f DeliveryFacts, nowMs uint64) DeliveryView {
	switch f.Answer {
	case DeliveryFinalAnswer:
		return deliveryState("answered", "answered_by_reply", "answered")
	case DeliveryTurnAnswer:
		return deliveryState("answered", "answered_by_turn", "answered, the agent's turn ended with this reply")
	case DeliveryFoldedAnswer:
		return deliveryState("answered", "answered_by_folded_turn", "answered together with the earlier message: it was typed into the running turn")
	case DeliveryTurnNoAnswer:
		return deliveryState("unconfirmed", "turn_ended_without_answer", "no answer captured: the agent's turn ended without a final message")
	case DeliveryReplyNotRecorded:
		return deliveryState("unconfirmed", "reply_not_recorded", "no reply recorded: the agent's turn ended, but its final could not be kept as the reply")
	case DeliveryNoTurnStarted:
		return deliveryState("unconfirmed", "no_turn_started", "no answer captured: no turn started with this text, the agent may have taken it into a running turn")
	}

	attempt := f.Attempt
	if f.RecipientPerson && (attempt.Status == AttemptSent || attempt.Route.Kind == RequestRouteInbox && attempt.Status == AttemptQueued) {
		return deliveryState("delivered", "waiting_for_person", "waiting for the person")
	}
	handover := f.handover()
	unsent := (handover == handoverWaiting || handover == handoverUnreachable) &&
		(f.Hold == DeliveryHoldNone || f.Hold == DeliveryHoldOpen)
	if attempt.Withdrawal != nil && unsent {
		return deliveryState("not_sent", "withdrawn", "withdrawn before it was sent")
	}
	if f.TalkHeld {
		switch {
		case attempt.Status == AttemptDefinitelyFailed:
			return deliveryState("not_sent", "talk_hold_expired", "not sent, the talk-limit hold was not resumed in time")
		case handover == handoverWaiting:
			return deliveryState("batched", "held_at_talk_limit", "held at the talk limit, sends when a person or a lead resumes the pair")
		}
	}
	// Send now, the Digest and the inbox all end with the time for an answer.
	if unsent && attempt.Kind == RequestKindRequest && attempt.Route.Kind == RequestRouteInbox && !f.TalkHeld &&
		ResponseDeadlinePassed(nowMs, attempt.PreparedAtMs, attempt.ExpiresAtMs) {
		return deliveryState("not_sent", "expired", "not sent in time, and it will not be sent any more")
	}
	idle := f.Activity != nil && f.Activity.Phase == DigestPhaseIdle
	waiting := f.Activity != nil && f.Activity.Phase == DigestPhaseWaiting
	over := f.TurnEnded || f.TurnStartedMs != nil && (idle || elapsedDeliveryMs(nowMs, *f.TurnStartedMs) > DeliveryTurnWindowMs)
	switch {
	case handover == handoverUncertain || f.Hold == DeliveryHoldUnconfirmed:
		return deliveryState("unconfirmed", "handed_over", "handed to the agent, delivery unconfirmed, do not resend")
	case handover == handoverRefused:
		return deliveryState("not_sent", "refused", "not sent, nothing reached the agent")
	case handover == handoverUnreachable:
		view := deliveryState("not_sent", "unreachable", "queued, the agent could not be reached")
		view.CanSendNow = true
		return view
	case handover == handoverReached && f.Typed != nil && f.RecipientStartRefusal == "":
		return f.typedState(nowMs)
	case handover == handoverReached && over:
		return deliveryState("unconfirmed", "turn_ended_without_reply", "no reply yet: the agent's turn ended without one")
	case handover == handoverReached && !over && !idle && f.deliveryStarted(nowMs):
		return deliveryState("working", "agent_working", "the agent has started on it")
	case handover == handoverReached || f.Hold == DeliveryHoldDelivered:
		if f.RecipientStartRefusal != "" {
			return deliveryState("delivered", "session_not_bound", refusedDeliveryText(f))
		}
		return deliveryState("delivered", "reached_the_agent", "delivered")
	case handover == handoverInFlight || f.Hold == DeliveryHoldClaimed:
		return deliveryState("sent", "waiting_for_delivery", "waiting for delivery")
	case f.Hold == DeliveryHoldOpen:
		view := deliveryState("batched", "held_to_save_usage", "batched to save usage, sends when the agent finishes this turn")
		view.CanSendNow = !waiting
		if f.MaxHoldMs != nil {
			start := f.HeldAtMs
			if f.OldestHeldAtMs != nil {
				start = *f.OldestHeldAtMs
			}
			latest := start + min(*f.MaxHoldMs, math.MaxUint64-start)
			remaining := elapsedDeliveryMs(latest, nowMs)
			view.LatestMs, view.RemainingMs = &latest, &remaining
		}
		return view
	case waiting:
		return deliveryState("sent", "awaiting_approval", "waiting for the agent's approval prompt to clear")
	default:
		view := deliveryState("sent", "waiting_for_delivery", "waiting for delivery")
		view.CanSendNow = true
		return view
	}
}

// typedState says only what is known of a text without a turn of its own. The
// time counts while the agent is idle: one that works can still take it.
func (f DeliveryFacts) typedState(now uint64) DeliveryView {
	idle := f.Activity != nil && f.Activity.Phase == DigestPhaseIdle
	switch {
	case !idle || elapsedDeliveryMs(now, max(f.Typed.AtMs, f.Activity.SinceMs)) <= DeliverySignWindowMs:
		return deliveryState("delivered", "reached_the_agent", "delivered")
	case f.Typed.Command:
		return deliveryState("delivered", "command_sent", "sent, a command of the agent's own")
	case elapsedDeliveryMs(now, f.Typed.AtMs) > RetentionDayMs:
		// Its answer can be there, unmatched: nobody should send it again now.
		return deliveryState("unconfirmed", "no_answer_recorded", "no answer was recorded for it")
	default:
		return deliveryState("unconfirmed", "no_sign_of_it", "typed, but the agent shows no sign of it: look at its terminal, and send it again if it is not there")
	}
}

func (f DeliveryFacts) deliveryStarted(now uint64) bool {
	if f.Activity == nil || f.RecipientStartRefusal != "" {
		return false
	}
	since := f.Attempt.PreparedAtMs
	if f.Attempt.SettledAtMs != nil {
		since = *f.Attempt.SettledAtMs
	}
	if f.Activity.SinceMs < since {
		return false
	}
	start := f.Activity.SinceMs
	if f.TurnStartedMs != nil {
		start = *f.TurnStartedMs
	}
	return elapsedDeliveryMs(now, start) <= DeliveryTurnWindowMs
}

func elapsedDeliveryMs(now, since uint64) uint64 {
	return now - min(now, since)
}

func refusedDeliveryText(f DeliveryFacts) string {
	const prefix = "session not bound · "
	const fallback = "inspect the recipient's identity for the next step"
	if f.RecipientStartRefusal == "session_not_learned" {
		if f.RecipientRecovery == "" || len(prefix)+len(f.RecipientRecovery) > 256 ||
			strings.ContainsFunc(f.RecipientRecovery, unicode.IsControl) {
			return prefix + fallback
		}
		return prefix + f.RecipientRecovery
	}
	step, command := "exit the agent in its pane, then run:", "tmt resume"
	fallbackStep := "exit the agent in its pane, then run tmt resume there"
	if f.RecipientStartRefusal == "previous_session_live" {
		step, command = "the old session is still running; go to it with:", "tmt focus"
		fallbackStep = "the old session is still running in its bound pane"
	}
	if f.RecipientName != "" {
		command += " -- " + CommandWord(f.RecipientName)
	}
	text := prefix + step + " " + command
	if len(text) >= 256 || strings.ContainsAny(text, "\n\r\u0085\u2028\u2029") {
		return prefix + fallbackStep
	}
	return text
}
