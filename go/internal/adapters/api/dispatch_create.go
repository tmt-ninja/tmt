package api

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const dispatchCreate = "dispatch.create"

type DispatchSettings struct {
	RetentionDays uint64
	PasteDelay    time.Duration
	// PasteEnterDelay is the configured delay with no cap: native api.rs
	// hands it to Digest flush as paste_enter_delay_ms / 1000 (:947-955).
	PasteEnterDelay time.Duration
	UserName        string
}

type DispatchDelivery struct {
	Settings func() (DispatchSettings, error)
	Wake     func(context.Context, *storage.Storage, *storage.RequestService, core.DispatchItem, core.DirectDispatchWake, core.RequestDeliveryMode, time.Duration) core.WakeState
}

type dispatchWallClock struct{}

func (dispatchWallClock) NowMs() int64 { return time.Now().UnixMilli() }

func decodeDispatchCreate(raw jsontext.Value) (core.DispatchInput, bool) {
	var wire struct {
		OperationID  core.DispatchOperationID `json:"operationId"`
		RecipientIDs []core.IdentityID        `json:"recipientIds"`
		Message      string                   `json:"message"`
		RemoteDevice jsontext.Value           `json:"remoteDevice"`
		Room         *struct {
			Kind     string         `json:"kind"`
			ID       core.RoomID    `json:"roomId"`
			Revision jsontext.Value `json:"revision"`
		} `json:"room"`
		Kind   jsontext.Value  `json:"kind"`
		Origin *string         `json:"origin"`
		Mode   jsontext.Value  `json:"mode"`
		Parent *core.RequestID `json:"parentRequestId"`
		Keep   jsontext.Value  `json:"keepReply"`
	}
	if !decodeObject(raw, &wire) {
		return core.DispatchInput{}, false
	}
	in := core.DispatchInput{
		OperationID: wire.OperationID, RecipientIDs: wire.RecipientIDs, Message: wire.Message,
		Origin: core.RequestOriginPerson, Originator: core.Originator{Kind: core.OriginatorUnknown},
		Kind: core.RequestKindRequest, Mode: core.RequestDeliveryRequest, ParentRequestID: wire.Parent,
	}
	if len(wire.RemoteDevice) != 0 && (wire.RemoteDevice.Kind() != '"' || json.Unmarshal(wire.RemoteDevice, &in.RemoteDevice) != nil || in.RemoteDevice == "") {
		return core.DispatchInput{}, false
	}
	if wire.Origin != nil {
		if *wire.Origin != "automation" {
			return core.DispatchInput{}, false
		}
		in.Origin = core.RequestOriginAutomation
	}
	if len(wire.Kind) != 0 && (wire.Kind.Kind() != '"' || json.Unmarshal(wire.Kind, &in.Kind) != nil) ||
		len(wire.Mode) != 0 && (wire.Mode.Kind() != '"' || json.Unmarshal(wire.Mode, &in.Mode) != nil) ||
		len(wire.Keep) != 0 && (wire.Keep.Kind() != 't' && wire.Keep.Kind() != 'f' || json.Unmarshal(wire.Keep, &in.KeepReply) != nil) {
		return core.DispatchInput{}, false
	}
	if wire.Parent != nil {
		id, prefixed := strings.CutPrefix(string(*wire.Parent), "req_")
		if !prefixed || !validOpsReferenceID(id) {
			return core.DispatchInput{}, false
		}
	}
	if wire.Room != nil {
		in.Room = &core.DispatchRoom{RoomID: wire.Room.ID}
		switch wire.Room.Kind {
		case "direct":
			if len(wire.Room.Revision) != 0 {
				return core.DispatchInput{}, false
			}
		case "roster":
			var revision uint64
			if wire.Room.Revision.Kind() != '0' || json.Unmarshal(wire.Room.Revision, &revision) != nil {
				return core.DispatchInput{}, false
			}
			in.Room.Revision = &revision
		default:
			return core.DispatchInput{}, false
		}
	}
	return in.Normalize()
}

// Bind the full input and originator to the live door's frozen operation.
func matchesDoorDispatch(request Request, frozen []byte) bool {
	door, fault := Decode(frozen)
	if fault != nil || door.Operation != dispatchCreate || !bytes.Equal(door.Input, request.Input) {
		return false
	}
	if door.Identity != nil {
		return request.Identity != nil && *request.Identity == *door.Identity
	}
	return request.Anonymous && request.Identity == nil
}

func (s *requestSession) createDispatch(ctx context.Context, request Request) (orchestration.DispatchView, *Fault) {
	var view orchestration.DispatchView
	in, ok := decodeDispatchCreate(request.Input)
	if !ok {
		return view, invalid()
	}
	if in.RemoteDevice != "" && !matchesDoorDispatch(request, remotestore.ServingDispatch(ctx, s.root.Dir, string(in.OperationID))) {
		return view, invalid()
	}
	if s.dispatchDelivery.Settings == nil {
		return view, unavailable()
	}
	settings, err := s.dispatchDelivery.Settings()
	if err != nil {
		return view, &Fault{Code: "CONFIG_ERROR", Message: "Could not load delivery settings."}
	}
	if fault := s.open(ctx); fault != nil {
		return view, fault
	}

	sender := "anonymous"
	if request.Identity != nil {
		identity, fault := s.resolveExplicitOriginator(ctx, *request.Identity)
		if fault != nil {
			return view, fault
		}
		if in.RemoteDevice != "" {
			person, err := ReadConfiguredPerson(ctx, s.store, settings.UserName)
			if err != nil {
				return view, unavailable()
			}
			if person == nil || person.ID != identity.ID {
				return view, invalid()
			}
		}
		in.Originator = core.Originator{Kind: core.OriginatorExplicit, IdentityID: &identity.ID}
		sender = string(identity.Name)
	}
	service := storage.NewRequestService(s.store, dispatchWallClock{})
	if in.KeepReply || in.Mode == core.RequestDeliveryPassthrough {
		existing, err := service.ReadDispatchReceipt(ctx, in.OperationID)
		if err != nil {
			return view, unavailable()
		}
		if existing == nil {
			if fault := s.checkDispatchDelivery(ctx, in, settings); fault != nil {
				return view, fault
			}
		}
	}
	receipt, created, err := service.DispatchCreate(ctx, in, settings.RetentionDays)
	if err != nil {
		return view, dispatchCreateFault(err)
	}
	view.DispatchReceipt = receipt
	if !created || in.Kind != core.RequestKindRequest || s.dispatchDelivery.Wake == nil {
		return view, nil
	}
	roster := in.Room != nil && in.Room.Revision != nil
	if !roster && len(receipt.Items) != 1 {
		return view, nil
	}
	woken := 0
	for _, item := range receipt.Items {
		if item.Acceptance != core.DispatchQueued {
			continue
		}
		state := s.dispatchDelivery.Wake(ctx, s.store, service, item,
			core.DirectDispatchWake{SenderName: sender, Message: in.Message, RemoteDevice: in.RemoteDevice}, in.Mode, settings.PasteDelay)
		if !roster {
			view.SetWake(state)
		}
		woken++
		if woken == 8 {
			break
		}
	}
	return view, nil
}

func (s *requestSession) checkDispatchDelivery(ctx context.Context, in core.DispatchInput, settings DispatchSettings) *Fault {
	if in.KeepReply {
		person, err := ReadConfiguredPerson(ctx, s.store, settings.UserName)
		if err != nil {
			return unavailable()
		}
		if person == nil || in.Originator.IdentityID == nil || person.ID != *in.Originator.IdentityID {
			return &Fault{Code: "KEEP_REPLY_NOT_ALLOWED", Message: "Only the configured person can mark a reply to keep."}
		}
	}
	if in.Mode != core.RequestDeliveryPassthrough {
		return nil
	}

	if s.isPerson == nil || !s.isPerson(ctx) {
		return &Fault{Code: "PASSTHROUGH_NOT_ALLOWED", Message: "Only a person can type a message directly. Nothing was sent."}
	}
	var fault *Fault
	err := s.store.Read(ctx, func(tx ports.StoreTx) error {
		if id := in.Originator.IdentityID; id != nil {
			meta, err := tx.Identities().ReadMetadata(*id)
			if errors.Is(err, core.ErrIdentityInactive) {
				meta = nil
			} else if err != nil {
				return err
			}
			if meta["user"] == "true" {
				fault, err = dispatchPassthroughTarget(tx, in.RecipientIDs[0])
				return err
			}
		}
		fault = &Fault{Code: "PASSTHROUGH_NOT_ALLOWED", Message: "Passthrough types a person's own message into a pane, and the sender is not marked as a person. Nothing was sent."}
		return nil
	})
	if err != nil {
		return unavailable()
	}
	return fault
}

func dispatchPassthroughTarget(tx ports.StoreTx, id core.IdentityID) (*Fault, error) {
	identity, retired, err := tx.Identities().FindHistoricalIdentity(id)
	if err != nil {
		return nil, err
	}
	name := string(id)
	if identity != nil {
		name = string(identity.Name)
	}
	var binding *core.Binding
	var display *core.RuntimeDisplay
	if identity != nil && !retired {
		binding, err = tx.Bindings().FindByIdentity(id)
		if err != nil {
			return nil, err
		}
		if binding != nil && binding.Session.RuntimeState != "ended" {
			display, err = tx.Bindings().ReadRuntimeDisplay(id)
			if err != nil {
				return nil, err
			}
		}
	}
	var reason string
	switch passthroughReason(binding, display) {
	case "no_pane":
		reason = "has no live pane to type into"
	case "not_running":
		reason = "has no running agent in its pane"
	case "awaiting_approval":
		reason = "is waiting on its user"
	default:
		return nil, nil
	}

	return &Fault{Code: "PASSTHROUGH_UNAVAILABLE", Message: fmt.Sprintf("%s %s. Nothing was sent.", name, reason)}, nil
}

func dispatchCreateFault(err error) *Fault {
	fault := &Fault{Code: "STORAGE_UNAVAILABLE", Message: "Dispatch could not be confirmed; retain the operation ID and recover its receipt."}
	var failure *core.RequestFailure
	if errors.As(err, &failure) {
		switch failure.Code {
		case "DISPATCH_INVALID", "DISPATCH_IDEMPOTENCY_CONFLICT", "ROOM_ROSTER_CHANGED", "ROOM_RECIPIENT_NOT_MEMBER", "DISPATCH_PARENT_INVALID":
			fault.Code = failure.Code
		case "KEEP_REPLY_NOT_ALLOWED", "KEEP_REPLY_LIMIT":
			fault.Code, fault.Message = failure.Code, failure.Message
		}
	}
	return fault
}
