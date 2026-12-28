package storage

import (
	"context"
	"crypto/rand"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var _ ports.AdvisoryWaker = (*RequestService)(nil)

func (s *RequestService) ClaimAdvisoryWake(ctx context.Context, request core.RequestID, recipient core.IdentityID) (core.AdvisoryWakeClaim, error) {
	if request == "" || recipient == "" {
		return core.AdvisoryWakeClaim{}, requestState()
	}
	cal, err := s.store.loadDigestCalendar(ctx)
	if err != nil {
		return core.AdvisoryWakeClaim{}, err
	}
	proof := core.AdvisoryWakeProof{RequestID: request, RecipientID: recipient}
	if _, err := rand.Read(proof.Generation[:]); err != nil {
		return core.AdvisoryWakeClaim{}, err
	}
	var result core.AdvisoryWakeClaim
	err = s.transact(ctx, false, func(r records, now uint64) error {
		var err error
		result, err = claimAdvisoryWake(r, proof, cal, now)
		return err
	})
	if err != nil {
		return core.AdvisoryWakeClaim{}, err
	}
	if result.Proof != nil {
		s.wakeLock.Lock()
		if s.advisoryWakes == nil {
			s.advisoryWakes = make(map[core.WakeClaimGeneration]core.AdvisoryWakeProof)
		}
		s.advisoryWakes[proof.Generation] = proof
		s.wakeLock.Unlock()
	}
	return result, nil
}

func claimAdvisoryWake(r records, proof core.AdvisoryWakeProof, cal digestCalendar, now uint64) (core.AdvisoryWakeClaim, error) {
	var claim core.AdvisoryWakeClaim
	attempt, err := r.Requests().FindByID(proof.RequestID)
	if err != nil {
		return claim, err
	}
	if attempt == nil || attempt.Route.Kind != core.RequestRouteInbox ||
		!matchesIdentity(attempt.Route.Recipient, proof.RecipientID) {
		return claim, requestState()
	}
	wake, err := readRequestWake(r, proof.RequestID)
	if err != nil {
		return claim, err
	}
	claim.State = wake.observed(now)
	if claim.State != core.WakeNotAttempted || attempt.Status != core.AttemptQueued {
		return claim, nil
	}
	policy, err := deliveryPolicy(r, proof.RequestID)
	if err != nil || !ordinaryInboxRequest(*attempt, policy) {
		return claim, err
	}
	until, err := holdReleasedWake(r, *attempt, policy, cal, now)
	if err != nil || until != nil {
		return claim, err
	}
	if err := claimWakeState(r, core.ReleasedWakeQuery{RequestID: proof.RequestID, RecipientID: proof.RecipientID}); err != nil {
		return claim, err
	}
	if err := recordWakeCapture(r, *attempt, "pending", now); err != nil {
		return claim, err
	}
	active, err := activeWakeRecipient(r, proof.RequestID, proof.RecipientID)
	if err != nil {
		return claim, err
	}
	if attempt.ResponseSubmittedAtMs != nil || attempt.Withdrawal != nil || !active {
		claim.State = core.WakeUnavailable
		return claim, settleAdvisoryWakeRows(r, proof, core.WakeUnavailable, now)
	}
	claim.State, claim.Proof = core.WakeClaimed, &proof
	return claim, nil
}

func (s *RequestService) ownsAdvisoryWake(proof core.AdvisoryWakeProof) bool {
	expected, exists := s.advisoryWakes[proof.Generation]
	return exists && expected == proof
}

func (s *RequestService) AdvisoryWakeEligible(ctx context.Context, proof core.AdvisoryWakeProof) (bool, error) {
	s.wakeLock.Lock()
	defer s.wakeLock.Unlock()
	if !s.ownsAdvisoryWake(proof) {
		return false, requestState()
	}
	var eligible bool
	err := s.transact(ctx, true, func(r records, now uint64) error {
		attempt, err := r.Requests().FindByID(proof.RequestID)
		if err != nil || attempt == nil {
			return err
		}
		if attempt.Kind != core.RequestKindRequest || attempt.Status != core.AttemptQueued ||
			attempt.Route.Kind != core.RequestRouteInbox || !matchesIdentity(attempt.Route.Recipient, proof.RecipientID) ||
			attempt.ResponseSubmittedAtMs != nil || attempt.Withdrawal != nil {
			return nil
		}
		wake, err := readRequestWake(r, proof.RequestID)
		if err != nil || !wake.ownsDeadline(nil) {
			return err
		}
		eligible, err = activeWakeRecipient(r, proof.RequestID, proof.RecipientID)
		return err
	})
	return err == nil && eligible, err
}

func (s *RequestService) SettleAdvisoryWake(ctx context.Context, proof core.AdvisoryWakeProof, state core.WakeState) error {
	held := state == core.WakeQuestion
	if held {
		state = core.WakeUnavailable
	}
	if !state.IsSettlement() {
		return requestState()
	}
	s.wakeLock.Lock()
	defer s.wakeLock.Unlock()
	if !s.ownsAdvisoryWake(proof) {
		return requestState()
	}
	// Losing the settlement or the invocation cannot grant another host wake.
	delete(s.advisoryWakes, proof.Generation)
	return s.transact(ctx, false, func(r records, now uint64) error {
		if err := settleAdvisoryWakeRows(r, proof, state, now); err != nil {
			return err
		}
		if held {
			policy, err := deliveryPolicy(r, proof.RequestID)
			if err != nil {
				return err
			}
			return queueQuestion(r, proof.RecipientID, proof.RequestID, core.DigestKind(policy.kind), core.DigestSourceIncoming, now)
		}
		return nil
	})
}

func settleAdvisoryWakeRows(r records, proof core.AdvisoryWakeProof, state core.WakeState, now uint64) error {
	if err := settleWakeState(r, proof.RequestID, proof.RecipientID, nil, state, now); err != nil {
		return err
	}
	// A notice carries no full request acceptance. Preserve the native
	// Working-turn capture evidence without acknowledging inbox attention.
	return settleWakeCapture(r, proof.RequestID, state, now)
}
