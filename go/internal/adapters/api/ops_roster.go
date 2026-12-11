package api

import (
	"context"
	"errors"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const opsRoomsRoster = "rooms.roster"

type opsRosterInput struct {
	Room           string  `json:"room"`
	MetadataPrefix *string `json:"metadataPrefix"`
}

type opsRoomDocument struct {
	ID        core.RoomID       `json:"id"`
	Name      string            `json:"name"`
	Revision  uint64            `json:"revision"`
	Retired   bool              `json:"retired"`
	MemberIDs []core.IdentityID `json:"memberIds"`
}

func projectOpsRoom(room core.MeetingRoom) opsRoomDocument {
	return opsRoomDocument{ID: room.ID, Name: room.Name, Revision: room.Revision,
		Retired: room.Retired, MemberIDs: append([]core.IdentityID{}, room.MemberIDs...)}
}

type opsRosterDocument struct {
	Room    opsRoomDocument   `json:"room"`
	Members []opsRosterMember `json:"members"`
}

type opsRosterMember struct {
	ID            core.IdentityID   `json:"id"`
	Name          core.Name         `json:"name"`
	CanonicalName string            `json:"canonicalName"`
	Lifetime      core.Lifetime     `json:"lifetime"`
	Metadata      map[string]string `json:"metadata"`
	Status        *opsRosterStatus  `json:"status"`
}

type opsRosterStatus struct {
	Activity    string  `json:"activity"`
	Mood        *string `json:"mood"`
	UpdatedAtMs uint64  `json:"updatedAtMs"`
	ExpiresAtMs uint64  `json:"expiresAtMs"`
	Stale       bool    `json:"stale"`
}

func (s *requestSession) respondOpsStartup(ctx context.Context, request Request, now uint64) (any, *Fault) {
	switch request.Operation {
	case opsTerminalSavedList, opsTerminalSavedGet:
		return s.respondOpsSavedTerminals(ctx, request)
	case opsTerminalCommandTarget:
		return s.respondOpsCommandTarget(ctx, request)
	case opsTerminalStream, opsTerminalResume:
		return s.respondOpsTerminalMember(ctx, request)
	case opsPaneScreen:
		return s.respondOpsPaneScreen(ctx, request)
	case opsReferencesResolve:
		return s.respondOpsReferences(ctx, request)
	case opsChangesCursor:
		return s.respondOpsChanges(ctx, request)
	case opsUserIdentity, opsUserPerson:
		return s.respondOpsPerson(ctx, request, now)
	}
	var input opsRosterInput
	if !decodeObject(request.Input, &input) || input.Room == "" || len(input.Room) > 256 ||
		input.MetadataPrefix != nil && core.ValidateMetadataKey(*input.MetadataPrefix) != nil {
		return nil, invalid()
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	return readOpsRoster(ctx, s.store, input, now)
}

func selectOpsRoom(repo ports.RoomRepo, selector string) (*core.MeetingRoom, error) {
	if core.ValidUUID(selector) && selector != "00000000-0000-0000-0000-000000000000" {
		return repo.FindActive(core.RoomID(selector))
	}
	rooms, err := repo.ListActive()
	if err != nil {
		return nil, err
	}
	var selected *core.MeetingRoom
	for index := range rooms {
		room := &rooms[index]
		if room.Name != selector {
			continue
		}
		if selected != nil {
			return nil, &Fault{Code: "ROOM_AMBIGUOUS", Message: "Room name is not unique; select the room by UUID."}
		}
		selected = room
	}
	return selected, nil
}

// readOpsRoster uses one storage snapshot for room selection and its effective
// member projection. It never observes hosts or reconciles bindings.
func readOpsRoster(ctx context.Context, store ports.Store, input opsRosterInput, now uint64) (opsRosterDocument, *Fault) {
	var result opsRosterDocument
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		room, err := selectOpsRoom(tx.Rooms(), input.Room)
		if err != nil {
			return err
		}
		if room == nil {
			return &Fault{Code: "ROOM_NOT_FOUND", Message: "Active room was not found."}
		}
		result.Room = projectOpsRoom(*room)
		result.Members = make([]opsRosterMember, 0, len(room.MemberIDs))
		for _, id := range room.MemberIDs {
			member, err := readOpsRosterMember(tx.Identities(), id, input.MetadataPrefix, now)
			if err != nil {
				return err
			}
			result.Members = append(result.Members, member)
		}
		return nil
	})
	var fault *Fault
	if errors.As(err, &fault) {
		return opsRosterDocument{}, fault
	}
	if err != nil {
		return opsRosterDocument{}, unavailable()
	}
	return result, nil
}

func readOpsRosterMember(repo ports.IdentityRepo, id core.IdentityID, prefix *string, now uint64) (opsRosterMember, error) {
	identity, err := repo.FindByID(id)
	if err != nil {
		return opsRosterMember{}, err
	}
	if identity == nil {
		return opsRosterMember{}, errors.New("room membership references a missing identity")
	}
	metadata, err := repo.ReadMetadata(id)
	if err != nil {
		return opsRosterMember{}, err
	}
	status, err := repo.ReadStatus(id)
	if err != nil {
		return opsRosterMember{}, err
	}
	member := opsRosterMember{ID: identity.ID, Name: identity.Name, CanonicalName: identity.CanonicalName,
		Lifetime: identity.Lifetime, Metadata: make(map[string]string, len(metadata))}
	for key, value := range metadata {
		if prefix == nil || strings.HasPrefix(key, *prefix) {
			member.Metadata[key] = value
		}
	}
	member.Status = projectOpsStatus(status, now)
	return member, nil
}

func projectOpsStatus(status *core.IdentityStatus, now uint64) *opsRosterStatus {
	if status == nil {
		return nil
	}
	return &opsRosterStatus{Activity: status.Activity, Mood: status.Mood,
		UpdatedAtMs: status.UpdatedAtMs, ExpiresAtMs: status.ExpiresAtMs, Stale: status.Stale(now)}
}
