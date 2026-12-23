package api

import (
	"context"
	"encoding/json/jsontext"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const (
	opsRoomsWrite  = "rooms.write"
	opsRoomsRetire = "rooms.retire"
	roomWriteLimit = 8192
)

func decodeOpsRoomWrite(raw jsontext.Value) (core.RoomID, core.RoomWrite, bool) {
	var envelope struct {
		RoomID core.RoomID    `json:"roomId"`
		Room   jsontext.Value `json:"room"`
	}
	if !decodeObject(raw, &envelope) || !validOpsReferenceID(string(envelope.RoomID)) || len(envelope.Room) > roomWriteLimit {
		return "", core.RoomWrite{}, false
	}
	var wire struct {
		ExpectedRevision *uint64            `json:"expectedRevision"`
		Name             string             `json:"name"`
		MemberIDs        *[]core.IdentityID `json:"memberIds"`
	}
	if !decodeObject(envelope.Room, &wire) || wire.ExpectedRevision == nil || wire.MemberIDs == nil {
		return "", core.RoomWrite{}, false
	}
	for _, id := range *wire.MemberIDs {
		if !validOpsReferenceID(string(id)) {
			return "", core.RoomWrite{}, false
		}
	}
	input, ok := (core.RoomWrite{ExpectedRevision: *wire.ExpectedRevision, Name: wire.Name, MemberIDs: *wire.MemberIDs}).Normalize()
	return envelope.RoomID, input, ok
}

func decodeOpsRoomRetire(raw jsontext.Value) (core.RoomID, uint64, bool) {
	var wire struct {
		RoomID           core.RoomID `json:"roomId"`
		ExpectedRevision uint64      `json:"expectedRevision"`
	}
	ok := decodeObject(raw, &wire) && validOpsReferenceID(string(wire.RoomID)) &&
		wire.ExpectedRevision > 0 && core.ValidJSSafeInteger(wire.ExpectedRevision)
	return wire.RoomID, wire.ExpectedRevision, ok
}

func (s *requestSession) respondOpsRoomWrite(ctx context.Context, request Request) (any, *Fault) {
	id, input, ok := decodeOpsRoomWrite(request.Input)
	if !ok {
		return nil, invalid()
	}
	return s.mutateOpsRoom(ctx, request, "Room write failed; refresh its revision and membership before retrying.",
		func(rooms ports.RoomRepo) (core.MeetingRoom, error) { return rooms.Put(id, input) })
}

func (s *requestSession) respondOpsRoomRetire(ctx context.Context, request Request) (any, *Fault) {
	id, revision, ok := decodeOpsRoomRetire(request.Input)
	if !ok {
		return nil, invalid()
	}
	return s.mutateOpsRoom(ctx, request, "Room retirement failed; refresh its revision before retrying.",
		func(rooms ports.RoomRepo) (core.MeetingRoom, error) { return rooms.Retire(id, revision) })
}

func (s *requestSession) mutateOpsRoom(ctx context.Context, request Request, message string,
	mutate func(ports.RoomRepo) (core.MeetingRoom, error),
) (any, *Fault) {
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	if request.Identity != nil {
		if _, fault := s.resolveExplicitOriginator(ctx, *request.Identity); fault != nil {
			return nil, fault
		}
	}
	var result core.MeetingRoom
	err := s.store.Write(ctx, func(tx ports.StoreTx) error {
		var err error
		result, err = mutate(tx.Rooms())
		return err
	})
	if err != nil {
		code := "STORAGE_UNAVAILABLE"
		var roomError *core.RoomFailure
		if errors.As(err, &roomError) {
			code = roomError.Code
			if code == "ROOM_NAME_TAKEN" {
				message = "Not saved: a squad with this name already exists. Choose another name."
			}
		}
		return nil, &Fault{Code: code, Message: message}
	}
	return projectOpsRoom(result), nil
}
