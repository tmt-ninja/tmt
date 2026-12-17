package core

import (
	"slices"
	"strings"
	"unicode"
)

const MaxDispatchRecipients = 64

type DispatchOperationID string

func (id DispatchOperationID) Valid() bool { return validDispatchUUID(string(id)) }

func validDispatchUUID(id string) bool {
	return ValidUUID(id) && id != "00000000-0000-0000-0000-000000000000"
}

// DispatchInput is the native operation intent after the adapter selects an originator.
type DispatchInput struct {
	RemoteDevice    string // Display only. Never selects an identity or grants authority.
	OperationID     DispatchOperationID
	RecipientIDs    []IdentityID
	Message         string
	Room            *DispatchRoom
	Kind            RequestKind
	Origin          RequestOrigin
	Originator      Originator
	Mode            RequestDeliveryMode
	ParentRequestID *RequestID
	KeepReply       bool
}

type DispatchRoom struct {
	RoomID   RoomID
	Revision *uint64 // nil is one direct member; a revision fences a roster post.
}

func (in DispatchInput) Normalize() (DispatchInput, bool) {
	if !in.OperationID.Valid() || len(in.RecipientIDs) == 0 || len(in.RecipientIDs) > MaxDispatchRecipients ||
		!ValidExchangeText(in.Message) || strings.TrimSpace(in.Message) == "" || !in.Mode.Valid() ||
		(in.Kind != RequestKindRequest && in.Kind != RequestKindAnnouncement) ||
		(in.Origin != RequestOriginPerson && in.Origin != RequestOriginAutomation) {
		return DispatchInput{}, false
	}
	switch in.Originator.Kind {
	case OriginatorUnknown:
		if in.Originator.IdentityID != nil {
			return DispatchInput{}, false
		}
	case OriginatorExplicit, OriginatorVerified:
		if in.Originator.IdentityID == nil || !validDispatchUUID(string(*in.Originator.IdentityID)) {
			return DispatchInput{}, false
		}
	default:
		return DispatchInput{}, false
	}
	for _, id := range in.RecipientIDs {
		if !validDispatchUUID(string(id)) {
			return DispatchInput{}, false
		}
	}
	in.RecipientIDs = slices.Clone(in.RecipientIDs)
	slices.Sort(in.RecipientIDs)
	in.RecipientIDs = slices.Compact(in.RecipientIDs)
	roster := in.Room != nil && in.Room.Revision != nil
	if in.Room != nil && (!validDispatchUUID(string(in.Room.RoomID)) ||
		(roster && (*in.Room.Revision == 0 || !ValidJSSafeInteger(*in.Room.Revision))) ||
		(!roster && len(in.RecipientIDs) != 1)) {
		return DispatchInput{}, false
	}
	personToOne := in.Kind == RequestKindRequest && in.Origin == RequestOriginPerson && len(in.RecipientIDs) == 1
	if name := in.RemoteDevice; name != "" && (len(name) > 64 || strings.TrimSpace(name) == "" ||
		strings.IndexFunc(name, unicode.IsControl) >= 0 || in.Origin != RequestOriginPerson ||
		len(in.RecipientIDs) != 1 || in.Mode != RequestDeliveryRequest || in.Room != nil || in.ParentRequestID != nil || in.KeepReply) {
		return DispatchInput{}, false
	}
	if (in.KeepReply && (!personToOne || roster)) ||
		(in.Mode == RequestDeliveryPassthrough && (!personToOne || in.Room != nil)) {
		return DispatchInput{}, false
	}
	return in, true
}

// DirectDispatchInput composes one ordinary request from an exact saved identity.
type DirectDispatchInput struct {
	OperationID   DispatchOperationID
	RecipientID   IdentityID
	OriginatorID  IdentityID
	Message       string
	RetentionDays uint64
}

func (in DirectDispatchInput) Valid() bool {
	return in.OperationID.Valid() && validDispatchUUID(string(in.RecipientID)) &&
		validDispatchUUID(string(in.OriginatorID)) && ValidExchangeText(in.Message) &&
		strings.TrimSpace(in.Message) != "" && ValidRetentionDays(in.RetentionDays)
}

type DirectDispatchResult struct {
	Receipt DispatchReceipt
	Created bool
	// Wake is populated only for a newly queued receipt.
	Wake *DirectDispatchWake
}

type DirectDispatchWake struct {
	RemoteDevice string
	SenderName   string
	Message      string
}

// RoomDispatchInput is a roster revision and its caller-selected audience.
type RoomDispatchInput struct {
	OperationID   DispatchOperationID
	RoomID        RoomID
	Revision      uint64
	RecipientIDs  []IdentityID
	Originator    Originator
	Kind          RequestKind
	Message       string
	RetentionDays uint64
}

func (in RoomDispatchInput) Normalize() (RoomDispatchInput, bool) {
	if !in.OperationID.Valid() || !validDispatchUUID(string(in.RoomID)) ||
		in.Revision == 0 || !ValidJSSafeInteger(in.Revision) ||
		len(in.RecipientIDs) == 0 || len(in.RecipientIDs) > MaxDispatchRecipients ||
		!ValidExchangeText(in.Message) || strings.TrimSpace(in.Message) == "" ||
		!ValidRetentionDays(in.RetentionDays) ||
		in.Kind != RequestKindRequest && in.Kind != RequestKindAnnouncement {
		return RoomDispatchInput{}, false
	}
	switch in.Originator.Kind {
	case OriginatorUnknown:
		if in.Originator.IdentityID != nil {
			return RoomDispatchInput{}, false
		}
	case OriginatorExplicit, OriginatorVerified:
		if in.Originator.IdentityID == nil || !validDispatchUUID(string(*in.Originator.IdentityID)) {
			return RoomDispatchInput{}, false
		}
	default:
		return RoomDispatchInput{}, false
	}
	for _, id := range in.RecipientIDs {
		if !validDispatchUUID(string(id)) {
			return RoomDispatchInput{}, false
		}
	}
	in.RecipientIDs = slices.Clone(in.RecipientIDs)
	slices.Sort(in.RecipientIDs)
	in.RecipientIDs = slices.Compact(in.RecipientIDs)
	return in, true
}

// DispatchReceipt describes immutable acceptance, independent of delivery.
type DispatchReceipt struct {
	OperationID DispatchOperationID `json:"operationId"`
	CreatedAtMs uint64              `json:"createdAtMs"`
	Items       []DispatchItem      `json:"items"`
}

type DispatchItem struct {
	RecipientID IdentityID         `json:"recipientId"`
	RequestID   RequestID          `json:"requestId"`
	Acceptance  DispatchAcceptance `json:"acceptance"`
}

type DispatchAcceptance string

const (
	DispatchQueued      DispatchAcceptance = "queued"
	DispatchUnavailable DispatchAcceptance = "recipientUnavailable"
	DispatchRestricted  DispatchAcceptance = "routeRestricted"
	DispatchHeld        DispatchAcceptance = "heldForPerson"
)

func (a DispatchAcceptance) Valid() bool {
	switch a {
	case DispatchQueued, DispatchUnavailable, DispatchRestricted, DispatchHeld:
		return true
	default:
		return false
	}
}

func (r DispatchReceipt) Valid() bool {
	if !r.OperationID.Valid() || r.CreatedAtMs == 0 || !ValidJSSafeInteger(r.CreatedAtMs) ||
		len(r.Items) == 0 || len(r.Items) > MaxDispatchRecipients {
		return false
	}
	for i, item := range r.Items {
		uuid, prefixed := strings.CutPrefix(string(item.RequestID), "req_")
		if !validDispatchUUID(string(item.RecipientID)) || !prefixed || !validDispatchUUID(uuid) ||
			!item.Acceptance.Valid() || i > 0 && r.Items[i-1].RecipientID >= item.RecipientID {
			return false
		}
	}
	return true
}
