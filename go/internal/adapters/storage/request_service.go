package storage

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"sync"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// RequestService applies durable exchange rules. The caller performs host
// effects between transactions and supplies the invocation clock.
type RequestService struct {
	store *Storage
	clock ports.Clock

	wakeLock      sync.Mutex
	wakes         map[core.WakeClaimGeneration]releasedWakeIntent
	advisoryWakes map[core.WakeClaimGeneration]core.AdvisoryWakeProof
}

func NewRequestService(store *Storage, clock ports.Clock) *RequestService {
	return &RequestService{store: store, clock: clock}
}

func requestFailure(code, message string, status int) *core.RequestFailure {
	return &core.RequestFailure{Code: code, Message: message, Status: status}
}

func requestState() *core.RequestFailure {
	return requestFailure("REQUEST_STATE_ERROR", "Request attempt cannot make this transition.", 1)
}

func (s *RequestService) transact(ctx context.Context, readOnly bool, fn func(records, uint64) error) error {
	return s.store.transact(ctx, readOnly, func(r records) error {
		now, err := requestNow(s.clock)
		if err != nil {
			return err
		}
		return fn(r, now)
	})
}

func requestNow(clock ports.Clock) (uint64, error) {
	now := clock.NowMs()
	if now <= 0 || !core.ValidJSSafeInteger(uint64(now)) {
		return 0, core.ErrAttemptTime
	}
	return uint64(now), nil
}

func (s *RequestService) Prepare(ctx context.Context, in core.PrepareRequest) (core.PreparedRequest, error) {
	return s.prepare(ctx, in, false, nil)
}

func (s *RequestService) Enqueue(ctx context.Context, in core.PrepareRequest) (core.PreparedRequest, error) {
	return s.prepare(ctx, in, true, nil)
}

func (s *RequestService) EnqueueWithNotifications(ctx context.Context, in core.PrepareRequest, policy core.NotificationPolicy) (core.PreparedRequest, error) {
	return s.prepare(ctx, in, true, &policy)
}

func (s *RequestService) prepare(ctx context.Context, in core.PrepareRequest, enqueue bool, notifications *core.NotificationPolicy) (core.PreparedRequest, error) {
	if err := validatePrepared(in, enqueue); err != nil {
		return core.PreparedRequest{}, err
	}
	checkRoute := in.Kind == core.RequestKindRequest && in.Origin != core.RequestOriginAutomation &&
		in.Originator.IdentityID != nil && in.Recipient != nil && !isPassthroughInput(in)
	var calendar digestCalendar
	if checkRoute || in.DeliveryPolicy != nil && in.DeliveryPolicy.Automatic && in.Route.Kind == core.RequestRouteInbox {
		var err error
		calendar, err = s.store.loadDigestCalendar(ctx)
		if err != nil {
			return core.PreparedRequest{}, err
		}
	}
	var prepared core.PreparedRequest
	var unavailable bool
	var retainedAt uint64
	var restricted *roomSendingPolicy
	err := s.transact(ctx, false, func(r records, now uint64) error {
		if isPassthroughInput(in) {
			if err := admitPassthroughInput(r, in); err != nil {
				return err
			}
			in.Wait = false
			notifications = nil
		}
		if in.RoomID != nil {
			room, err := (roomRows{r}).FindActive(*in.RoomID)
			if err != nil {
				return err
			}
			if room == nil || !slices.Contains(room.MemberIDs, *in.Recipient) {
				return requestFailure("ROOM_RECIPIENT_NOT_MEMBER", "The target is no longer a member of the selected room.", 1)
			}
		}
		var policy *roomSendingPolicy
		var decision roomSendingDecision
		if checkRoute {
			var err error
			policy, err = readAgentSending(r, *in.Originator.IdentityID, []core.IdentityID{*in.Recipient}, calendar, now)
			if err != nil {
				return err
			}
			decision, err = policy.admit(r, *in.Recipient, calendar, now)
			if err != nil {
				return err
			}
			if decision.acceptance == core.DispatchRestricted {
				restricted = policy
				failure := requestFailure("ORCH_ROUTE_RESTRICTED", "The sender may not message this recipient.", 5)
				failure.Sending = &policy.sender.Sending
				return failure
			}
		}
		attempt, err := prepareAttempt(in, now)
		if err != nil {
			return err
		}
		if err := pruneRequests(r, now); err != nil {
			return err
		}
		retainedAt = now
		if p := in.DeliveryPolicy; p != nil && p.Priority != "" {
			copyPolicy := *p
			in.DeliveryPolicy = &copyPolicy
			if err := admitPriority(r, &copyPolicy, in.Originator.IdentityID, now); err != nil {
				return err
			}
		}
		var hold *digestHoldAdmission
		held := decision.acceptance == core.DispatchHeld
		if held {
			// A person must release the prepared attempt. No observer,
			// notification, cadence reservation or digest delivery starts yet.
			attempt.WaitActive, in.PreambleEvery = false, 0
			enqueue, notifications = false, nil
			// Rust talk_admission returns NeedsPerson instead of Granted.
			decision.granted = false
		} else {
			hold, err = incomingDigestHold(r, in, calendar, now)
			if err != nil {
				return err
			}
		}
		prepared, unavailable, err = prepareRequestRows(r, in, attempt, hold, enqueue, notifications)
		if err == nil && !unavailable && (held || decision.granted) {
			prepared.HeldForPerson = held
			return policy.record(r, decision, core.DispatchItem{RequestID: in.RequestID, RecipientID: *in.Recipient}, now)
		}
		return err
	})
	// Journal only after preparation rolls back. A journal failure must
	// never turn a refused send into a retryable storage error.
	if restricted != nil {
		journalErr := s.transact(ctx, false, func(r records, now uint64) error {
			return restricted.record(r, roomSendingDecision{acceptance: core.DispatchRestricted}, core.DispatchItem{RecipientID: *in.Recipient}, now)
		})
		var refusal *core.RequestFailure
		if journalErr != nil && errors.As(err, &refusal) {
			refusal.Suggestion = "The refusal could not be recorded in the decision log; nothing was sent."
		}
	}
	if err != nil {
		return core.PreparedRequest{}, err
	}
	// Native runs queue maintenance only after the request commits and keeps it
	// advisory so a busy Core or queue cannot fail the committed request.
	_ = s.store.pruneHookReceipts(ctx, retainedAt)
	if unavailable {
		return core.PreparedRequest{}, requestFailure("REQUEST_STATE_ERROR", "Request attempt was not found.", 1)
	}
	return prepared, nil
}

// prepareRequestRows is the single attempt, policy and attention writer after
// the caller validates its input and determines the applicable hold.
func prepareRequestRows(r records, in core.PrepareRequest, attempt core.RequestAttempt, hold *digestHoldAdmission, enqueue bool, notifications *core.NotificationPolicy) (core.PreparedRequest, bool, error) {
	now := attempt.PreparedAtMs
	if hold != nil {
		attempt.WaitActive = false
		in.PreambleEvery = 0
	}
	existing, err := r.Responses().FindByRequest(in.RequestID)
	if err != nil {
		return core.PreparedRequest{}, false, err
	}
	if existing != nil {
		return core.PreparedRequest{}, false, requestFailure("REQUEST_STATE_ERROR", "Request ID already has a retained final.", 1)
	}
	previous, err := findActiveRequest(r, in.Route)
	if err != nil {
		return core.PreparedRequest{}, false, err
	}
	requests := requestRows{r}
	var originatorRevision uint64
	if in.Originator.IdentityID != nil {
		originatorRevision, err = reserveAttentionRevision(r, *in.Originator.IdentityID)
		if err != nil {
			return core.PreparedRequest{}, false, err
		}
	}
	injectPreamble := false
	if in.PreambleEvery > 0 {
		injectPreamble, err = requests.reservePreamble(*in.Recipient, in.PreambleEvery, now)
		if err != nil {
			return core.PreparedRequest{}, false, err
		}
		attempt.CadenceReserved = true
	}
	if err := requests.insert(attempt, in.Message, in.PreambleEvery, injectPreamble, originatorRevision); err != nil {
		return core.PreparedRequest{}, false, err
	}
	if err := recordSentMessage(r, attempt); err != nil {
		return core.PreparedRequest{}, false, err
	}
	if notifications != nil {
		policy := *notifications
		if hold != nil {
			// Native request/service.rs:380-393: a Digest-held request stores
			// its notification inside this transaction with no waiter. Nothing
			// waits on a held request (WaitActive is cleared above); the row is
			// what a later reply or timeout notice for the sender updates.
			policy.Waiter = nil
		}
		if err := enableNotifications(r, attempt, policy, now); err != nil {
			return core.PreparedRequest{}, false, err
		}
	}
	if err := recordExchangeFlow(r, attempt.Originator.IdentityID, attempt.Recipient, core.ExchangeFlowTalk, uint64(len(in.Message)), now); err != nil {
		return core.PreparedRequest{}, false, err
	}
	if in.DeliveryPolicy != nil {
		if err := recordPriority(r, in, now); err != nil {
			return core.PreparedRequest{}, false, err
		}
		if err := insertRequestDeliveryPolicy(r, in.RequestID, *in.DeliveryPolicy); err != nil {
			return core.PreparedRequest{}, false, err
		}
	}
	if enqueue || hold != nil {
		status, err := queueAttempt(r, attempt, now, !isPassthroughInput(in))
		if err != nil || status == core.AttemptDefinitelyFailed {
			return core.PreparedRequest{}, status == core.AttemptDefinitelyFailed, err
		}
	}
	prepared := core.PreparedRequest{
		RequestID: in.RequestID, AttemptID: in.AttemptID, PreviousRequestID: previous, InjectPreamble: injectPreamble,
	}
	if p := in.DeliveryPolicy; p != nil && p.Priority != "" {
		prepared.Priority = effectivePriority(*p)
	}
	if hold != nil {
		if err := recordIncomingDigestHold(r, in, *hold, now); err != nil {
			return core.PreparedRequest{}, false, err
		}
		prepared.MemberQuestion = hold.question
		prepared.DigestUntilMs = &hold.until
	}
	if in.Kind == core.RequestKindRequest &&
		(in.DeliveryPolicy == nil || in.DeliveryPolicy.Mode == core.RequestDeliveryRequest) {
		prepared.Receipt = core.EncodeReceipt(in.RequestID, in.AttemptID, in.Route)
	}
	return prepared, false, nil
}

// findActiveRequest mirrors native requests.rs::find_active_request. Only an
// active observer of this exact route qualifies, and ties use attempt order.
func findActiveRequest(r records, route core.RequestRoute) (*core.RequestID, error) {
	var id core.RequestID
	switch route.Kind {
	case core.RequestRoutePane:
		pane := route.Pane
		err := r.one(`SELECT request_id FROM request_attempts WHERE route_kind = 'pane'
			AND server_id = ? AND socket_path = ? AND server_pid = ?
			AND server_start_time = ? AND pane_id = ? AND pane_pid = ?
			AND COALESCE(host, 'tmux') = ? AND wait_active = 1
			ORDER BY prepared_at_ms, attempt_id LIMIT 1`, pane.Server.ID, pane.Server.Socket,
			pane.Server.PID, pane.Server.StartTime, pane.PaneID, pane.PanePID, pane.Server.Host).Scan(&id)
		return optional(&id, err)
	case core.RequestRouteInbox:
		err := r.one(`SELECT request_id FROM request_attempts WHERE route_kind = 'inbox'
			AND recipient_identity_id = ? AND wait_active = 1
			ORDER BY prepared_at_ms, attempt_id LIMIT 1`, *route.Recipient).Scan(&id)
		return optional(&id, err)
	default:
		// Remote requests do not have a local observer.
		return nil, nil
	}
}

func validatePrepared(in core.PrepareRequest, enqueue bool) error {
	if in.RoomID != nil && (in.Recipient == nil || !core.ValidUUID(string(*in.RoomID)) ||
		*in.RoomID == "00000000-0000-0000-0000-000000000000") {
		return requestFailure("REQUEST_INPUT_INVALID", "A room-scoped request requires a valid room and identified recipient.", 1)
	}
	if !core.ValidExchangeText(in.Message) {
		return requestFailure("REQUEST_INPUT_TOO_LARGE", "Original request exceeds the UTF-8 byte limit.", 1)
	}
	if in.RequestID == "" || in.AttemptID == "" || !safeTime(in.ExpiresAtMs) || !core.ValidRetentionDays(in.RetentionDays) {
		return requestState()
	}
	if p := in.DeliveryPolicy; p != nil && (!p.Mode.Valid() || !p.Kind.Valid() || p.Kind == core.DigestKindResult) {
		return requestFailure("REQUEST_INPUT_INVALID", "Invalid request delivery policy.", 1)
	}
	if p := in.DeliveryPolicy; p != nil {
		if p.Priority != "" && (p.Mode != core.RequestDeliveryRequest || !slices.Contains([]string{"urgent", "normal", "low"}, p.Priority)) {
			return requestState()
		}
		if p.Priority == "low" {
			if in.Route.Kind != core.RequestRouteInbox || !core.ValidLowMaxWaitMs(p.LowMaxWaitMs) {
				return requestState()
			}
		} else if p.LowMaxWaitMs != 0 {
			return requestState()
		}
	}
	switch in.Kind {
	case core.RequestKindRequest:
	case core.RequestKindAnnouncement:
		if in.Wait || in.Route.Kind != core.RequestRouteInbox {
			return requestState()
		}
	default:
		return requestState()
	}
	switch in.Originator.Kind {
	case core.OriginatorUnknown:
		if in.Originator.IdentityID != nil {
			return requestState()
		}
	case core.OriginatorExplicit, core.OriginatorVerified:
		if in.Originator.IdentityID == nil || *in.Originator.IdentityID == "" {
			return requestState()
		}
	default:
		return requestState()
	}
	if in.PreambleEvery > 0 && (in.PreambleEvery > core.MaxJSSafeInteger ||
		in.Kind != core.RequestKindRequest || in.Route.Kind != core.RequestRouteInbox ||
		in.Recipient == nil || isPassthroughInput(in)) {
		return requestState()
	}
	if in.Recipient != nil && *in.Recipient == "" {
		return requestState()
	}
	if _, err := routeValues(in.Route); err != nil {
		return requestState()
	}
	if in.Route.Kind == core.RequestRouteRemote {
		// Native core validate_prepare and route_valid: a confirmed sender, a
		// request, and a canonical target UUID when the target is pinned.
		peer := in.Route.Remote
		if peer.Remote == "" || peer.TargetName == "" || peer.SenderName == "" {
			return requestState()
		}
		if peer.TargetID != nil && !canonicalRemoteTarget(string(*peer.TargetID)) {
			return requestFailure("REQUEST_INPUT_INVALID", "A remote target id must be a canonical lowercase UUID.", 1)
		}
		if in.Kind != core.RequestKindRequest || in.Originator.Kind == core.OriginatorUnknown {
			return requestFailure("REQUEST_INPUT_INVALID", "A remote request needs a confirmed sender and is never an announcement.", 1)
		}
		if in.Recipient != nil || in.RoomID != nil || enqueue {
			return requestState()
		}
		return nil
	}
	if in.Route.Kind == core.RequestRouteInbox {
		if in.Recipient == nil || *in.Recipient != *in.Route.Recipient {
			return requestState()
		}
		return nil
	}
	if enqueue {
		return requestState()
	}
	pane := in.Route.Pane
	if pane.Server.Host == "" || pane.Server.ID == "" || pane.Server.Socket == "" || pane.Server.StartTime == "" ||
		pane.PaneID == "" || !safeTime(pane.Server.PID) || !safeTime(pane.PanePID) {
		return requestState()
	}
	return nil
}

// canonicalRemoteTarget matches native dispatch::canonical_id: a lowercase,
// hyphenated, non-nil UUID of any version.
func canonicalRemoteTarget(id string) bool {
	return core.ValidUUID(id) && id != "00000000-0000-0000-0000-000000000000"
}

func prepareAttempt(in core.PrepareRequest, now uint64) (core.RequestAttempt, error) {
	minExpiry, minOK := core.CheckedDeadline(now, core.RequestMinExpiryMs)
	expires := max(in.ExpiresAtMs, minExpiry)
	prompt, promptOK := core.RetentionDeadline(now, in.RetentionDays)
	acceptance, acceptOK := core.CheckedDeadline(now, core.ResponseAcceptanceWindowMs)
	settlement, settleOK := core.CheckedDeadline(expires, core.MetadataSettlementFloorMs)
	if !minOK || !promptOK || !acceptOK || !settleOK {
		return core.RequestAttempt{}, core.ErrAttemptDeadline
	}
	return core.RequestAttempt{
		RequestID: in.RequestID, AttemptID: in.AttemptID, Kind: in.Kind, Origin: in.Origin, RoomID: in.RoomID,
		Route: in.Route, Originator: in.Originator, Recipient: in.Recipient, WaitActive: in.Wait,
		Status: core.AttemptPrepared, PreparedAtMs: now, ExpiresAtMs: expires,
		RetentionDays: in.RetentionDays, RetentionExpiresAtMs: max(prompt, acceptance, settlement),
	}, nil
}

func queueAttempt(r records, attempt core.RequestAttempt, now uint64, publishRecipientAttention bool) (core.AttemptStatus, error) {
	recipient := *attempt.Route.Recipient
	active, err := (identityRows{r}).FindByID(recipient)
	if err != nil {
		return "", err
	}
	transition := core.AttemptTransition{
		AttemptID: attempt.AttemptID, From: core.AttemptPrepared, To: core.AttemptQueued, AtMs: now,
		CadenceReserved: attempt.CadenceReserved,
	}
	if active == nil {
		transition.To = core.AttemptDefinitelyFailed
		transition.CadenceReserved = false
		transition.ReleaseWait = attempt.WaitActive
	} else {
		deadline, ok := core.CheckedDeadline(now, core.MetadataSettlementFloorMs)
		if !ok {
			return "", core.ErrAttemptDeadline
		}
		transition.RetentionExpiresAtMs = &deadline
		if publishRecipientAttention {
			if err := raiseAttention(r, attempt.RequestID, recipient, true); err != nil {
				return "", err
			}
		}
	}
	return transition.To, changeAttempt(r, &transition)
}

// BeginSend and Settle are the only transitions a remote attempt takes; Remote
// owns its delivery after the hand-off.
func (s *RequestService) BeginSend(ctx context.Context, id core.AttemptID) error {
	return s.transition(ctx, id, core.PlanBeginSend)
}

func (s *RequestService) Settle(ctx context.Context, id core.AttemptID, outcome core.Settlement) error {
	return s.transition(ctx, id, func(attempt core.RequestAttempt, now uint64) (*core.AttemptTransition, error) {
		return core.PlanSettlement(attempt, outcome, now)
	})
}

func (s *RequestService) transition(ctx context.Context, id core.AttemptID, plan func(core.RequestAttempt, uint64) (*core.AttemptTransition, error)) error {
	if id == "" {
		return requestState()
	}
	var rejected error
	err := s.transact(ctx, false, func(r records, now uint64) error {
		attempt, err := (requestRows{r}).FindByAttemptID(id)
		if err != nil {
			return err
		}
		if attempt == nil {
			return requestFailure("REQUEST_STATE_ERROR", "Request attempt was not found.", 1)
		}
		change, err := plan(*attempt, now)
		if change == nil {
			return err
		}
		rejected = err
		return changeAttempt(r, change)
	})
	if err != nil {
		return err
	}
	return rejected
}

func changeAttempt(r records, transition *core.AttemptTransition) error {
	changed, err := (requestRows{r}).UpdateState(*transition)
	if err != nil {
		return err
	}
	if !changed {
		return requestState()
	}
	return nil
}

func (s *RequestService) ReleaseWait(ctx context.Context, id core.AttemptID) error {
	if id == "" {
		return requestState()
	}
	return s.transact(ctx, false, func(r records, now uint64) error {
		return (requestRows{r}).ReleaseWait(id, now)
	})
}

// The recipient stream shares the identity's revision allocator with reply
// notices so a combined incoming list has no duplicate cursor positions.
func reserveAttentionRevision(r records, identity core.IdentityID) (uint64, error) {
	var revision uint64
	err := r.one(`INSERT INTO request_attention_identities (identity_id, latest_revision, acknowledged_through)
		VALUES (?, 1, 0) ON CONFLICT(identity_id) DO UPDATE SET latest_revision = latest_revision + 1
		WHERE latest_revision < ? RETURNING latest_revision`, identity, core.MaxJSSafeInteger).Scan(&revision)
	if isNoRows(err) {
		return 0, requestFailure("X_REVISION_EXHAUSTED", "Exchange attention revision counter is exhausted.", 1)
	}
	return revision, err
}

func raiseAttention(r records, id core.RequestID, identity core.IdentityID, incoming bool) error {
	revision, err := reserveAttentionRevision(r, identity)
	if err != nil {
		return err
	}
	if incoming {
		if _, err := r.exec(`INSERT INTO request_recipient_attention_identities (identity_id, latest_revision, acknowledged_through)
			VALUES (?, ?, 0) ON CONFLICT(identity_id) DO UPDATE SET latest_revision = excluded.latest_revision`, identity, revision); err != nil {
			return err
		}
		_, err = r.exec("UPDATE request_attempts SET recipient_attention_revision = ? WHERE request_id = ?", revision, id)
	} else {
		_, err = r.exec("UPDATE request_attempts SET attention_revision = ? WHERE request_id = ?", revision, id)
	}
	return err
}

func isNoRows(err error) bool {
	return errors.Is(err, sql.ErrNoRows)
}
