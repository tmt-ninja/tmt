package storage

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var _ ports.RoomDispatcher = (*RequestService)(nil)
var _ ports.DirectDispatcher = (*RequestService)(nil)
var _ ports.DispatchCreator = (*RequestService)(nil)

const maxDispatchReceiptBytes = 16_384

var errInvalidDispatchReceipt = errors.New("invalid stored dispatch receipt")

func (s *RequestService) ReadDispatchReceipt(ctx context.Context, id core.DispatchOperationID) (*core.DispatchReceipt, error) {
	if !id.Valid() {
		return nil, invalidDirectDispatch()
	}
	var receipt *core.DispatchReceipt
	err := s.store.transact(ctx, true, func(r records) error {
		var err error
		receipt, _, err = readDispatchOperation(r, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return receipt, nil
}

func (s *RequestService) DispatchDirect(ctx context.Context, in core.DirectDispatchInput) (core.DirectDispatchResult, error) {
	if !in.Valid() {
		return core.DirectDispatchResult{}, invalidDirectDispatch()
	}
	intent := dispatchIntent{
		operationID: in.OperationID, recipients: []core.IdentityID{in.RecipientID},
		originator: core.Originator{Kind: core.OriginatorExplicit, IdentityID: &in.OriginatorID},
		origin:     core.RequestOriginPerson, kind: core.RequestKindRequest,
		message: in.Message, retentionDays: in.RetentionDays,
	}
	digest, err := dispatchDigest(intent)
	if err != nil {
		return core.DirectDispatchResult{}, err
	}
	cal, err := s.store.loadDigestCalendar(ctx)
	if err != nil {
		return core.DirectDispatchResult{}, err
	}

	var result core.DirectDispatchResult
	err = s.store.transact(ctx, false, func(r records) error {
		sender, err := (identityRows{r}).FindByID(in.OriginatorID)
		if err != nil {
			return err
		}
		if sender == nil {
			return requestFailure("NAME_NOT_FOUND", "Saved originator identity was not found.", 3)
		}
		if sender.Lifetime != core.LifetimeSaved {
			return requestFailure("MCP_SAVED_IDENTITY_REQUIRED", "MCP requires an existing saved identity.", 1)
		}
		receipt, created, err := dispatchInTransaction(r, intent, digest, cal, func() (uint64, *roomSendingPolicy, error) {
			now, err := requestNow(s.clock)
			if err != nil {
				return 0, nil, invalidDirectDispatch()
			}
			sending, err := readDispatchSending(r, intent, cal, now)
			return now, sending, err
		})
		if err != nil {
			return err
		}
		result = core.DirectDispatchResult{Receipt: receipt, Created: created}
		if created && receipt.Items[0].Acceptance == core.DispatchQueued {
			result.Wake = &core.DirectDispatchWake{SenderName: string(sender.Name), Message: in.Message}
		}
		return nil
	})
	if err != nil {
		return core.DirectDispatchResult{}, err
	}
	return result, nil
}

// DispatchCreate matches the native general writer. The canonical ledger
// recognizes a replay before evaluating current roster or first-create policy.
func (s *RequestService) DispatchCreate(ctx context.Context, input core.DispatchInput, retentionDays uint64) (core.DispatchReceipt, bool, error) {
	intent, valid := normalizeDispatchIntent(input, retentionDays)
	if !valid {
		return core.DispatchReceipt{}, false, invalidDirectDispatch()
	}
	digest, err := dispatchDigest(intent)
	if err != nil {
		return core.DispatchReceipt{}, false, err
	}
	cal, err := s.store.loadDigestCalendar(ctx)
	if err != nil {
		return core.DispatchReceipt{}, false, err
	}
	var receipt core.DispatchReceipt
	var created bool
	err = s.store.transact(ctx, false, func(r records) error {
		var err error
		receipt, created, err = dispatchInTransaction(r, intent, digest, cal, func() (uint64, *roomSendingPolicy, error) {
			now, err := requestNow(s.clock)
			if err != nil {
				return 0, nil, invalidDirectDispatch()
			}
			sending, err := readDispatchSending(r, intent, cal, now)
			return now, sending, err
		})
		return err
	})
	if err != nil {
		return core.DispatchReceipt{}, false, err
	}
	return receipt, created, nil
}

func invalidDirectDispatch() error {
	return requestFailure("DISPATCH_INVALID", "Invalid message, operation ID or dispatch identity.", 1)
}

func (s *RequestService) DispatchRoom(ctx context.Context, input core.RoomDispatchInput) (core.DispatchReceipt, error) {
	in, valid := input.Normalize()
	if !valid {
		return core.DispatchReceipt{}, invalidRoomDispatch()
	}
	digest, err := roomDispatchDigest(in)
	if err != nil {
		return core.DispatchReceipt{}, err
	}
	calendar, err := s.store.loadDigestCalendar(ctx)
	if err != nil {
		return core.DispatchReceipt{}, err
	}

	var receipt core.DispatchReceipt
	err = s.store.transact(ctx, false, func(r records) error {
		var err error
		receipt, err = s.dispatchRoom(r, in, digest, calendar)
		return err
	})
	if err != nil {
		return core.DispatchReceipt{}, err
	}
	return receipt, nil
}

func invalidRoomDispatch() error {
	return requestFailure("DISPATCH_INVALID", "Invalid message, operation ID or room audience.", 1)
}

func normalizeDispatchIntent(input core.DispatchInput, retentionDays uint64) (dispatchIntent, bool) {
	in, valid := input.Normalize()
	if !valid || !core.ValidRetentionDays(retentionDays) {
		return dispatchIntent{}, false
	}
	intent := dispatchIntent{
		operationID: in.OperationID, recipients: in.RecipientIDs, message: in.Message, remoteDevice: in.RemoteDevice,
		originator: in.Originator, origin: in.Origin, kind: in.Kind,
		mode: in.Mode, parent: in.ParentRequestID, keepReply: in.KeepReply, retentionDays: retentionDays,
	}
	if in.Room != nil {
		intent.roomID, intent.roomRevision = &in.Room.RoomID, in.Room.Revision
	}
	return intent, true
}

type dispatchIntent struct {
	priority      string
	lowMaxWaitMs  *uint64
	remoteDevice  string
	operationID   core.DispatchOperationID
	recipients    []core.IdentityID
	roomID        *core.RoomID
	roomRevision  *uint64
	originator    core.Originator
	origin        core.RequestOrigin
	kind          core.RequestKind
	message       string
	retentionDays uint64
	mode          core.RequestDeliveryMode
	parent        *core.RequestID
	threadRoot    *core.RequestID
	keepReply     bool
}

func roomDispatchIntent(in core.RoomDispatchInput) dispatchIntent {
	return dispatchIntent{operationID: in.OperationID, recipients: in.RecipientIDs, roomID: &in.RoomID,
		roomRevision: &in.Revision, originator: in.Originator, origin: core.RequestOriginPerson,
		kind: in.Kind, message: in.Message, retentionDays: in.RetentionDays}
}

func (s *RequestService) dispatchRoom(r records, in core.RoomDispatchInput, digest string, cal digestCalendar) (core.DispatchReceipt, error) {
	intent := roomDispatchIntent(in)
	receipt, _, err := dispatchInTransaction(r, intent, digest, cal, func() (uint64, *roomSendingPolicy, error) {
		now, err := requestNow(s.clock)
		if err != nil {
			return 0, nil, invalidRoomDispatch()
		}
		sending, err := readDispatchSending(r, intent, cal, now)
		return now, sending, err
	})
	return receipt, err
}

func dispatchInTransaction(r records, in dispatchIntent, digest string, cal digestCalendar, prepare func() (uint64, *roomSendingPolicy, error)) (core.DispatchReceipt, bool, error) {
	replayed, err := replayDispatch(r, in, digest)
	if err != nil {
		return core.DispatchReceipt{}, false, err
	}
	if replayed != nil {
		return *replayed, false, nil
	}
	if in.roomRevision != nil {
		room, err := (roomRows{r}).FindActive(*in.roomID)
		if err != nil {
			return core.DispatchReceipt{}, false, err
		}
		if room == nil || room.Revision != *in.roomRevision || !roomContainsAudience(room.MemberIDs, in.recipients) {
			return core.DispatchReceipt{}, false, requestFailure("ROOM_ROSTER_CHANGED", "Room membership changed before enqueue. Refresh the room before retrying.", 1)
		}
	}
	now, sending, err := prepare()
	if err != nil {
		return core.DispatchReceipt{}, false, err
	}
	expires, ok := core.CheckedDeadline(now, core.RequestMinExpiryMs)
	if !ok {
		return core.DispatchReceipt{}, false, invalidRoomDispatch()
	}
	if in.parent != nil {
		in.threadRoot, err = resolveDispatchThreadRoot(r, in, now)
		if err != nil {
			return core.DispatchReceipt{}, false, err
		}
	}
	if in.keepReply {
		if err := admitDispatchKeep(r, in.originator.IdentityID, now); err != nil {
			return core.DispatchReceipt{}, false, err
		}
	}
	if in.roomID != nil && in.roomRevision == nil {
		room, err := (roomRows{r}).FindActive(*in.roomID)
		if err != nil {
			return core.DispatchReceipt{}, false, err
		}
		if room == nil || !roomContainsAudience(room.MemberIDs, in.recipients) {
			return core.DispatchReceipt{}, false, requestFailure("ROOM_RECIPIENT_NOT_MEMBER", "The target is no longer a member of the selected room.", 1)
		}
	}
	receipt := core.DispatchReceipt{OperationID: in.operationID, CreatedAtMs: now, Items: make([]core.DispatchItem, 0, len(in.recipients))}
	for _, recipient := range in.recipients {
		item, err := composeDispatchRecipient(r, in, recipient, sending, cal, now, expires)
		if err != nil {
			return core.DispatchReceipt{}, false, err
		}
		receipt.Items = append(receipt.Items, item)
	}
	encoded, err := json.Marshal(receipt)
	if err != nil {
		return core.DispatchReceipt{}, false, err
	}
	_, err = r.exec("INSERT INTO office_dispatch_operations(operation_id,intent_digest,receipt) VALUES (?,?,?)",
		receipt.OperationID, digest, string(encoded))
	return receipt, err == nil, err
}

func roomContainsAudience(members, recipients []core.IdentityID) bool {
	for _, id := range recipients {
		if !slices.Contains(members, id) {
			return false
		}
	}
	return true
}

func replayDispatch(r records, in dispatchIntent, digest string) (*core.DispatchReceipt, error) {
	receipt, storedDigest, err := readDispatchOperation(r, in.operationID)
	if err != nil || receipt == nil {
		return nil, err
	}
	if storedDigest != digest {
		return nil, requestFailure("DISPATCH_IDEMPOTENCY_CONFLICT", "This operation ID already belongs to a different sender, message or room audience.", 1)
	}
	if len(receipt.Items) != len(in.recipients) {
		return nil, errInvalidDispatchReceipt
	}
	for i, item := range receipt.Items {
		if item.RecipientID != in.recipients[i] {
			return nil, errInvalidDispatchReceipt
		}
	}
	return receipt, nil
}

func readDispatchOperation(r records, id core.DispatchOperationID) (*core.DispatchReceipt, string, error) {
	var digest string
	var encoded []byte
	err := r.one("SELECT intent_digest,receipt FROM office_dispatch_operations WHERE operation_id=?", id).Scan(&digest, &encoded)
	if isNoRows(err) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	receipt, err := decodeDispatchReceipt(encoded, id)
	if err != nil {
		return nil, "", err
	}
	return &receipt, digest, nil
}

func decodeDispatchReceipt(data []byte, operation core.DispatchOperationID) (core.DispatchReceipt, error) {
	var receipt core.DispatchReceipt
	if len(data) > maxDispatchReceiptBytes ||
		json.Unmarshal(data, &receipt, json.RejectUnknownMembers(true)) != nil ||
		receipt.OperationID != operation || !receipt.Valid() {
		return core.DispatchReceipt{}, errInvalidDispatchReceipt
	}
	return receipt, nil
}

func roomDispatchDigest(in core.RoomDispatchInput) (string, error) {
	return dispatchDigest(roomDispatchIntent(in))
}

func dispatchDigest(in dispatchIntent) (string, error) {
	type room struct {
		Kind     string      `json:"kind"`
		RoomID   core.RoomID `json:"roomId"`
		Revision *uint64     `json:"revision,omitzero"`
	}
	type originator struct {
		Kind       core.OriginatorKind `json:"kind"`
		IdentityID core.IdentityID     `json:"identityId"`
	}
	// Keep native field order and omit defaults to preserve the existing ledger.
	wire := struct {
		OperationID  core.DispatchOperationID `json:"operationId"`
		RecipientIDs []core.IdentityID        `json:"recipientIds"`
		Message      string                   `json:"message"`
		Room         *room                    `json:"room,omitzero"`
		Kind         core.RequestKind         `json:"kind,omitempty"`
		Origin       core.RequestOrigin       `json:"origin,omitempty"`
		Mode         core.RequestDeliveryMode `json:"mode,omitempty"`
		Parent       *core.RequestID          `json:"parentRequestId,omitempty"`
		KeepReply    bool                     `json:"keepReply,omitzero"`
		RemoteDevice string                   `json:"remoteDevice,omitempty"`
		Originator   *originator              `json:"originator,omitempty"`
		Priority     string                   `json:"priority,omitempty"`
		LowMaxWaitMs *uint64                  `json:"lowMaxWaitMs,omitzero"`
	}{OperationID: in.operationID, RemoteDevice: in.remoteDevice, RecipientIDs: in.recipients, Message: in.message, Parent: in.parent, KeepReply: in.keepReply}
	if in.priority != "normal" {
		wire.Priority = in.priority
	}
	wire.LowMaxWaitMs = in.lowMaxWaitMs
	if in.mode == core.RequestDeliveryPassthrough {
		wire.Mode = in.mode
	}
	if in.roomID != nil {
		kind := "direct"
		if in.roomRevision != nil {
			kind = "roster"
		}
		wire.Room = &room{kind, *in.roomID, in.roomRevision}
	}
	if in.kind == core.RequestKindAnnouncement {
		wire.Kind = in.kind
	}
	if in.origin == core.RequestOriginAutomation {
		wire.Origin = in.origin
	}
	if in.originator.IdentityID != nil {
		wire.Originator = &originator{Kind: in.originator.Kind, IdentityID: *in.originator.IdentityID}
	}
	encoded, err := json.Marshal(wire)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	hash.Write([]byte("tmt:office:dispatch:v1\x00"))
	hash.Write(binary.BigEndian.AppendUint64(nil, uint64(len(encoded))))
	hash.Write(encoded)
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func composeDispatchRecipient(r records, intent dispatchIntent, recipient core.IdentityID, sending *roomSendingPolicy, cal digestCalendar, now, expires uint64) (core.DispatchItem, error) {
	requestUUID, err := newStorageUUID()
	if err != nil {
		return core.DispatchItem{}, err
	}
	item := core.DispatchItem{RecipientID: recipient, RequestID: core.RequestID("req_" + requestUUID), Acceptance: core.DispatchQueued}
	decision, err := sending.admit(r, recipient, cal, now)
	if err != nil {
		return core.DispatchItem{}, err
	}
	if decision.acceptance == core.DispatchRestricted {
		item.Acceptance = core.DispatchRestricted
		return item, sending.record(r, decision, item, now)
	}
	attemptUUID, err := newStorageUUID()
	if err != nil {
		return core.DispatchItem{}, err
	}
	mode := intent.mode
	if mode == "" {
		mode = core.RequestDeliveryRequest
	}
	in := core.PrepareRequest{
		RequestID: item.RequestID, AttemptID: core.AttemptID(attemptUUID), Kind: intent.kind,
		Origin: intent.origin, Originator: intent.originator, RoomID: intent.roomID,
		Route: core.RequestRoute{Kind: core.RequestRouteInbox, Recipient: &recipient}, Recipient: &recipient,
		Message: intent.message, ExpiresAtMs: expires, RetentionDays: intent.retentionDays,
		DeliveryPolicy: &core.RequestDeliveryPolicy{RemoteDevice: intent.remoteDevice, Automatic: true, Kind: core.DigestKindFyi, Mode: mode},
	}
	if intent.priority != "" {
		in.DeliveryPolicy.Priority = intent.priority
		if intent.lowMaxWaitMs != nil {
			in.DeliveryPolicy.LowMaxWaitMs = *intent.lowMaxWaitMs
		}
		if err := validatePrepared(in, true); err != nil {
			return core.DispatchItem{}, err
		}
		if err := admitPriority(r, in.DeliveryPolicy, in.Originator.IdentityID, now); err != nil {
			return core.DispatchItem{}, err
		}
	}
	if isPassthroughInput(in) {
		if err := admitPassthroughInput(r, in); err != nil {
			return core.DispatchItem{}, err
		}
	}
	attempt, err := prepareAttempt(in, now)
	if err != nil {
		return core.DispatchItem{}, err
	}
	var hold *digestHoldAdmission
	if decision.acceptance != core.DispatchHeld {
		hold, err = incomingDigestHold(r, in, cal, now)
		if err != nil {
			return core.DispatchItem{}, err
		}
	}
	_, unavailable, err := prepareRequestRows(r, in, attempt, hold, decision.acceptance != core.DispatchHeld, nil)
	if err != nil {
		return core.DispatchItem{}, err
	}
	if unavailable {
		item.Acceptance = core.DispatchUnavailable
		return item, nil
	}
	if intent.threadRoot != nil || intent.keepReply {
		if _, err := r.exec(`UPDATE request_attempts SET thread_root_request_id=?,keep_reply=? WHERE request_id=?`,
			intent.threadRoot, intent.keepReply, item.RequestID); err != nil {
			return core.DispatchItem{}, err
		}
	}
	if decision.acceptance == core.DispatchHeld {
		item.Acceptance = core.DispatchHeld
	}
	return item, sending.record(r, decision, item, now)
}
