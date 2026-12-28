package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// HoldDirectNotice makes a checklist item, due now, of a result, a timeout or a
// no-reply message that would otherwise be typed into the recipient's pane, and
// of any message while somebody scrolls there. It
// holds for a current question or a Claude or Codex seat with working hooks.
// False changes nothing: the caller types the text.
func (s *RequestService) HoldDirectNotice(ctx context.Context, notice core.DirectNotice) (bool, error) {
	return s.holdDue(ctx, func(r records, now uint64, cal digestCalendar) (bool, error) {
		if notice.Hint != nil {
			return holdDirectHint(r, *notice.Hint, cal, now)
		}
		return holdDirectAnnouncement(r, notice, cal, now)
	})
}

// HoldReplyNoticeBatch does the same for a sealed batch, after its window and
// typing wait. Whether a seat can hold does not depend on the frame, so the
// batch is held whole or left whole for the caller to type.
func (s *RequestService) HoldReplyNoticeBatch(ctx context.Context, id core.ReplyNoticeBatchID, worker core.ProcessIncarnation) (bool, error) {
	return s.holdDue(ctx, func(r records, now uint64, cal digestCalendar) (bool, error) {
		batch, err := sendingReplyNoticeBatch(r, id, worker)
		if err != nil || batch == nil {
			return false, err
		}
		frames, err := unattemptedReplyNoticeFrames(r, id)
		if err != nil {
			return false, err
		}
		for _, frame := range frames {
			notice, err := readNotification(r, frame.RequestID)
			if err != nil || notice == nil || notice.Reply != core.WakeClaimed {
				return false, err
			}
			held, err := holdDueItem(r, batch.OriginatorID, frame.RequestID, core.DigestKindResult, core.DigestSourceResult, false, cal, now)
			if err != nil || !held {
				return false, err
			}
			if err := updateHintState(r, frame.RequestID, core.HintReply, core.WakeClaimed, core.WakeUnavailable); err != nil {
				return false, err
			}
		}
		if len(frames) == 0 {
			return false, nil
		}
		_, err = r.exec("DELETE FROM reply_notices WHERE batch_id=? AND attempted=0", id)
		return err == nil, err
	})
}

var errNotHeld = errors.New("notice not held")

// holdDue commits only a hold. Anything else leaves no trace.
func (s *RequestService) holdDue(ctx context.Context, apply func(records, uint64, digestCalendar) (bool, error)) (bool, error) {
	cal, err := s.store.loadDigestCalendar(ctx)
	if err != nil {
		return false, err
	}
	err = s.transact(ctx, false, func(r records, now uint64) error {
		held, err := apply(r, now, cal)
		if err == nil && !held {
			return errNotHeld
		}
		return err
	})
	if errors.Is(err, errNotHeld) {
		return false, nil
	}
	return err == nil, err
}

func holdDirectHint(r records, hint core.OriginatorHint, cal digestCalendar, now uint64) (bool, error) {
	attempt, err := matchingClaimedHint(r, hint)
	if err != nil || attempt == nil {
		return false, err
	}
	source, kind := core.DigestSourceTimeout, core.DigestKindFyi
	if hint.Kind == core.HintReply {
		source, kind = core.DigestSourceResult, core.DigestKindResult
		var queued bool
		if err := r.one("SELECT EXISTS(SELECT 1 FROM reply_notices WHERE request_id=?)", hint.RequestID).Scan(&queued); err != nil || queued {
			return false, err
		}
	}
	held, err := holdDueItem(r, hint.OriginatorID, hint.RequestID, kind, source, false, cal, now)
	if err != nil || !held {
		return false, err
	}
	return true, updateHintState(r, hint.RequestID, hint.Kind, core.WakeClaimed, core.WakeUnavailable)
}

func holdDirectAnnouncement(r records, notice core.DirectNotice, cal digestCalendar, now uint64) (bool, error) {
	attempt, err := r.Requests().FindByID(notice.RequestID)
	if err != nil || attempt == nil || attempt.Kind != core.RequestKindAnnouncement && !notice.PaneInMode || attempt.Status != core.AttemptQueued ||
		!matchesIdentity(attempt.Recipient, notice.RecipientID) {
		return false, err
	}
	policy, err := deliveryPolicy(r, notice.RequestID)
	if err != nil || !policy.automatic {
		return false, err
	}
	return holdDueItem(r, notice.RecipientID, notice.RequestID, core.DigestKind(policy.kind), core.DigestSourceIncoming, policy.urgent, cal, now)
}

func holdDueItem(r records, id core.IdentityID, request core.RequestID, kind core.DigestKind, source core.DigestSource, urgent bool, cal digestCalendar, now uint64) (bool, error) {
	var exists bool
	if err := r.one("SELECT EXISTS(SELECT 1 FROM focus_items WHERE identity_id=? AND request_id=? AND source=?)",
		id, request, source).Scan(&exists); err != nil || exists {
		return exists, err
	}
	identity, err := r.Identities().FindByID(id)
	if err != nil || identity == nil {
		return false, err
	}
	if person, err := digestIsUser(r, id); err != nil || person {
		return false, err
	}
	recipient, err := digestRecipientEvidence(r, id)
	if err != nil || (!recipient.hooksReported() && !recipient.memberQuestion()) {
		return false, err
	}
	policy, err := digestPolicy(r, id)
	if err != nil {
		return false, err
	}
	if !recipient.memberQuestion() && policy != nil && policy.UntilMs > now {
		// These modes would keep the item waiting, but its sender is exempt
		// from the Digest hold.
		resolved, err := resolveDigestReceiving(r, identity, cal, now)
		if err != nil || resolved.mode == core.OrchReceivingHold || resolved.mode == core.OrchReceivingUrgent && !urgent {
			return false, err
		}
	}
	if err := insertDigestItem(r, id, request, kind, source, digestArrival(recipient, now), now); err != nil {
		return false, err
	}
	err = markDigestDue(r, id, request, source)
	return err == nil, err
}

func markDigestDue(r records, id core.IdentityID, request core.RequestID, source core.DigestSource) error {
	_, err := r.exec(`INSERT INTO digest_counters(identity_id,due_through_sequence)
		SELECT identity_id,sequence FROM focus_items WHERE identity_id=?1 AND request_id=?2 AND source=?3
		ON CONFLICT(identity_id) DO UPDATE SET due_through_sequence=MAX(due_through_sequence,excluded.due_through_sequence)`,
		id, request, source)
	return err
}

// hooksReported is the evidence that this run's hooks work: only they report
// activity for the live session.
func (d digestRecipient) hooksReported() bool {
	return d.driver != nil && (*d.driver == core.DriverClaude || *d.driver == core.DriverCodex) &&
		d.binding != nil && d.binding.Session.PlainProgram == nil && d.activity() != nil
}

// Use the same activity evidence as idle delivery. A later hook or a
// different session or process ends the hold. Age alone cannot answer it.
func (d digestRecipient) memberQuestion() bool {
	if d.binding == nil || d.binding.Session.RuntimeState != "running" || d.binding.Session.PlainProgram != nil {
		return false
	}
	a := d.activity()
	return d.runnerWaiting || a != nil && core.DigestPhase(a.State) == core.DigestPhaseWaiting
}

// Only Core records a screen observation. Keep it out of user metadata
// and its entry limit. The value names a single binding and process.
const inputLineKey = "_member.input-line"

func (s *Storage) MemberQuestion(ctx context.Context, id core.IdentityID) (ports.MemberInput, error) {
	var input ports.MemberInput
	err := s.transact(ctx, true, func(r records) error {
		d, err := digestRecipientEvidence(r, id)
		if err != nil {
			return err
		}
		input.Question = d.memberQuestion()
		if d.driver != nil {
			input.Driver = *d.driver
		}
		b := d.binding
		if b != nil && b.Server.Host == "tmux" && input.Driver == "" && b.Session.LaunchOwner == nil &&
			b.Session.PlainProgram == nil && b.Session.Runtime == nil && b.Session.RuntimeState == "unknown" {
			input.Run = string(b.ID)
			input.NamedPane = true
		}
		if b == nil || b.Session.Runtime == nil || b.Session.PlainProgram != nil || b.Session.RuntimeState != "running" {
			return nil
		}
		// A new process can reuse both a pane and a conversation.
		input.Run = fmt.Sprintf("%s/%d/%s", b.ID, b.Session.Runtime.PID, b.Session.Runtime.StartIdentity)
		if input.Question || b.Session.LaunchOwner == nil || (input.Driver != core.DriverClaude && input.Driver != core.DriverCodex) {
			return nil
		}
		if b.Session.ProviderSessionID != nil {
			now, err := r.Bindings().ReadResume(id)
			if err != nil {
				return err
			}
			if now != nil && now.ReportedIn(b.ID) {
				return nil
			}
		}
		var seen bool
		if err := r.one("SELECT EXISTS(SELECT 1 FROM identity_metadata WHERE identity_id=? AND key=? AND value=?)", id, inputLineKey, input.Run).Scan(&seen); err != nil || seen {
			return err
		}
		input.RememberEmpty = func(ctx context.Context) error {
			return s.transact(ctx, false, func(w records) error {
				current, err := w.Bindings().FindByIdentity(id)
				if err != nil {
					return err
				}
				if current == nil || current.ID != b.ID || current.Session.RuntimeState != "running" ||
					current.Session.Runtime == nil || *current.Session.Runtime != *b.Session.Runtime {
					return errors.New("the member changed while reading its input line")
				}
				_, err = w.exec(`INSERT INTO identity_metadata(identity_id,key,value) VALUES(?,?,?)
                 ON CONFLICT(identity_id,key) DO UPDATE SET value=excluded.value`, id, inputLineKey, input.Run)
				return err
			})
		}
		return nil
	})
	return input, err
}

func queueQuestion(r records, id core.IdentityID, request core.RequestID, kind core.DigestKind, source core.DigestSource, now uint64) error {
	recipient, err := digestRecipientEvidence(r, id)
	if err != nil {
		return err
	}
	var exists bool
	if err := r.one("SELECT EXISTS(SELECT 1 FROM focus_items WHERE identity_id=? AND request_id=? AND source=?)", id, request, source).Scan(&exists); err != nil || exists {
		return err
	}
	if err := insertDigestItem(r, id, request, kind, source, digestArrival(recipient, now), now); err != nil {
		return err
	}
	return markDigestDue(r, id, request, source)
}
